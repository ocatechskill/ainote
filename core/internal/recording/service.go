// Package recording owns microphone capture sessions: it persists recording
// metadata rows, chooses output paths under the user's recordings directory,
// wires capture events to the renderer, and exposes audio.record.* and
// recordings.* IPC handlers.
package recording

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ainote/ainote/core/internal/audio"
	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/logging"
	"github.com/ainote/ainote/core/internal/paths"
	"github.com/ainote/ainote/core/internal/settings"
	"github.com/ainote/ainote/core/internal/store"
)

const (
	// SettingDeviceID is the settings key holding the preferred capture device
	// id. An empty value (or absent key) means the system default device.
	SettingDeviceID = "audio.deviceId"

	minRecordMs = 250
	maxRecordMs = 3_600_000
)

// Engine is the capture backend used by Service. In production it is
// *audio.Recorder; tests use a fake.
type Engine interface {
	StartWithOptions(opts audio.StartOptions) (audio.StartResult, error)
	Stop() (audio.Summary, error)
	ActiveSessionID() string
}

// EndInfo reports that a capture session ended (normally, by auto-stop, or
// because of a capture error). Error is empty when the WAV was finalized as
// valid; otherwise it carries the redacted capture/validation failure.
type EndInfo struct {
	Summary audio.Summary
	Error   string
}

// Service manages recording sessions and their metadata rows.
type Service struct {
	repo     *store.RecordingRepository
	settings *settings.Service
	engine   Engine
	emit     func(event string, payload any)
	dir      string // recordings root; empty resolves paths.RecordingsDir()
	now      func() time.Time

	mu        sync.Mutex
	busy      bool
	active    *ActiveRecording
	finalized map[string]bool
	pcmTap    func(sessionID string, pcm []byte)
	endHook   func(EndInfo)
}

// ActiveRecording describes the in-progress capture session.
type ActiveRecording struct {
	ID            string `json:"recordingId"`
	Path          string `json:"path"`
	Device        string `json:"device"`
	StartedAt     string `json:"startedAt"`
	MaxDurationMs int64  `json:"maxDurationMs"`
}

// StartInput is the input for Start and the audio.record.start handler.
//
// MaxDurationMs nil or 0 means "record until stopped"; the UI passes an
// explicit value when it wants an automatic stop.
type StartInput struct {
	DeviceID      string `json:"deviceId"`
	MaxDurationMs *int64 `json:"maxDurationMs"`
	// ID lets an embedded caller (the dictation manager) choose the session /
	// recording id. It cannot be set over audio.record.start (json:"-").
	ID string `json:"-"`
	// NoteID links the new recording row to its note. It is internal-only.
	NoteID *string `json:"-"`
}

// StartOutput is returned by Start and the audio.record.start handler.
// SessionID equals RecordingID and is kept for compatibility with the
// audio.record.* event payloads (audio.Summary.SessionID).
type StartOutput struct {
	SessionID     string `json:"sessionId"`
	RecordingID   string `json:"recordingId"`
	Path          string `json:"path"`
	Device        string `json:"device"`
	SampleRate    int    `json:"sampleRate"`
	Channels      int    `json:"channels"`
	MaxDurationMs int64  `json:"maxDurationMs"`
}

// NewService creates a recording service backed by the real WASAPI recorder.
// The recorder's callbacks are wired to HandleLevel/HandleDone/HandleError.
func NewService(repo *store.RecordingRepository, settingsSvc *settings.Service, recordingsDir string, emit func(string, any)) *Service {
	var svc *Service
	engine := audio.NewRecorder(recordingsDir, audio.Callbacks{
		OnLevel: func(level audio.Level) { svc.HandleLevel(level) },
		OnDone:  func(summary audio.Summary) { svc.HandleDone(summary) },
		OnError: func(summary audio.Summary, message string) { svc.HandleError(summary, message) },
		OnPCM:   func(sessionID string, pcm []byte) { svc.HandlePCM(sessionID, pcm) },
	})
	svc = NewServiceWithEngine(repo, settingsSvc, engine, emit)
	svc.dir = recordingsDir
	return svc
}

// NewServiceWithEngine creates a recording service with an explicit engine.
func NewServiceWithEngine(repo *store.RecordingRepository, settingsSvc *settings.Service, engine Engine, emit func(string, any)) *Service {
	if emit == nil {
		emit = func(string, any) {}
	}
	return &Service{
		repo:      repo,
		settings:  settingsSvc,
		engine:    engine,
		emit:      emit,
		now:       time.Now,
		finalized: make(map[string]bool),
	}
}

func (s *Service) emitEvent(event string, payload any) {
	if s.emit != nil {
		s.emit(event, payload)
	}
}

// Active returns the in-progress recording, if any.
func (s *Service) Active() (ActiveRecording, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return ActiveRecording{}, false
	}
	return *s.active, true
}

// Start begins a capture session, creating its metadata row first so a crash
// mid-recording still leaves a recoverable "recording" row for the saved WAV.
func (s *Service) Start(in StartInput) (StartOutput, error) {
	maxMs := int64(0)
	if in.MaxDurationMs != nil {
		maxMs = *in.MaxDurationMs
	}
	if maxMs < 0 || maxMs > maxRecordMs || (maxMs > 0 && maxMs < minRecordMs) {
		return StartOutput{}, ipc.Err(ipc.CodeBadRequest, "maxDurationMs must be 0 (no auto-stop) or between 250 and 3600000")
	}
	if s.engine == nil {
		return StartOutput{}, ipc.Err(ipc.CodeInternal, "audio capture engine is unavailable")
	}
	if s.repo == nil {
		return StartOutput{}, ipc.Err(ipc.CodeInternal, "recording store is unavailable")
	}

	s.mu.Lock()
	if s.busy || s.active != nil || s.engine.ActiveSessionID() != "" {
		s.mu.Unlock()
		return StartOutput{}, ipc.Err(ipc.CodeConflict, "A recording is already in progress.")
	}
	s.busy = true
	// Bound the finalized-id set so it cannot grow without limit over a long
	// session; entries are only needed to de-duplicate one session's finalize.
	if len(s.finalized) > 64 {
		s.finalized = make(map[string]bool)
	}
	s.mu.Unlock()

	release := func() {
		s.mu.Lock()
		s.busy = false
		s.mu.Unlock()
	}

	deviceID := strings.TrimSpace(in.DeviceID)
	if deviceID == "" && s.settings != nil {
		if v, err := s.settings.Get(SettingDeviceID); err == nil {
			deviceID = strings.TrimSpace(v)
		}
	}

	root := s.dir
	if root == "" {
		resolved, err := paths.RecordingsDir()
		if err != nil {
			release()
			return StartOutput{}, ipc.Err(ipc.CodeInternal, "resolve recordings directory: "+err.Error())
		}
		root = resolved
	}

	now := s.now()
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = uuid.NewString()
	}
	path := filepath.Join(root, now.Format("2006"), now.Format("01"), id+".wav")
	rec := &store.Recording{
		ID:         id,
		NoteID:     in.NoteID,
		Kind:       store.RecordingKindMic,
		FilePath:   path,
		Mime:       "audio/wav",
		SampleRate: audio.SampleRate,
		Channels:   audio.Channels,
		Status:     store.RecordingStatusRecording,
		CreatedAt:  now.UTC().Format(time.RFC3339Nano),
	}
	if err := s.repo.Create(rec); err != nil {
		release()
		msg := logging.Redact(err.Error())
		logging.Warn("recording create failed: %s", msg)
		return StartOutput{}, ipc.Err(ipc.CodeInternal, "Could not save recording metadata: "+msg)
	}

	start, err := s.engine.StartWithOptions(audio.StartOptions{
		ID:          id,
		Path:        path,
		DeviceID:    deviceID,
		MaxDuration: time.Duration(maxMs) * time.Millisecond,
	})
	if err != nil {
		// Failed start: drop the metadata row; the recorder removes its own
		// placeholder file on every pre-run failure path.
		if derr := s.repo.Delete(id); derr != nil && !errors.Is(derr, store.ErrNotFound) {
			logging.Warn("recording rollback failed id=%s error=%v", id, derr)
		}
		release()
		return StartOutput{}, startError(err)
	}

	s.mu.Lock()
	s.active = &ActiveRecording{
		ID:            id,
		Path:          start.Path,
		Device:        start.Device,
		StartedAt:     now.UTC().Format(time.RFC3339Nano),
		MaxDurationMs: maxMs,
	}
	s.busy = false
	s.mu.Unlock()

	logging.Info("recording started sessionId=%s device=%q path=%s", start.SessionID, start.Device, start.Path)
	return StartOutput{
		SessionID:     start.SessionID,
		RecordingID:   start.SessionID,
		Path:          start.Path,
		Device:        start.Device,
		SampleRate:    start.SampleRate,
		Channels:      start.Channels,
		MaxDurationMs: maxMs,
	}, nil
}

// Stop ends the active session, waits for the WAV to be finalized, and
// returns the recorder summary. The metadata row is finalized first when the
// recorder's OnDone callback has not already done so.
func (s *Service) Stop() (audio.Summary, error) {
	if s.engine == nil {
		return audio.Summary{}, ipc.Err(ipc.CodeInternal, "audio capture engine is unavailable")
	}
	summary, runErr := s.engine.Stop()
	if errors.Is(runErr, audio.ErrNotRecording) {
		return audio.Summary{}, ipc.Err(ipc.CodeNotFound, "No recording is in progress.")
	}

	// Idempotent: the OnDone callback normally finalized this session already.
	s.finalize(summary, runErr)

	if runErr != nil {
		msg := logging.Redact(runErr.Error())
		logging.Warn("recording stopped with error sessionId=%s error=%s", summary.SessionID, msg)
		return audio.Summary{}, ipc.ErrDetails(ipc.CodeMicUnavailable, "Recording stopped with an error; partial audio was preserved.", map[string]any{
			"summary": summary,
			"reason":  msg,
		})
	}
	dataBytes, verifyErr := audio.ValidateWAV(summary.Path)
	if verifyErr != nil {
		logging.Warn("recording stopped but WAV validation failed sessionId=%s error=%v", summary.SessionID, verifyErr)
		return audio.Summary{}, ipc.ErrDetails(ipc.CodeInternal, "Recording finished but the WAV file failed validation.", map[string]any{
			"summary": summary,
			"reason":  logging.Redact(verifyErr.Error()),
		})
	}
	logging.Info("recording stopped sessionId=%s durationMs=%d bytes=%d rmsAvg=%.4f rmsPeak=%.4f autoStopped=%v wavValid=true",
		summary.SessionID, summary.DurationMs, dataBytes, summary.RMSAverage, summary.RMSPeak, summary.AutoStopped)
	return summary, nil
}

// SetRecordingsDir overrides the recordings root directory. It is intended for
// tests; production uses paths.RecordingsDir() when dir is empty.
func (s *Service) SetRecordingsDir(dir string) {
	s.mu.Lock()
	s.dir = dir
	s.mu.Unlock()
}

// SetPCMTap installs the live PCM consumer used by the dictation manager.
// The tap is called on the capture goroutine with slices that must be copied
// before they are retained. Passing nil removes the tap.
func (s *Service) SetPCMTap(fn func(sessionID string, pcm []byte)) {
	s.mu.Lock()
	s.pcmTap = fn
	s.mu.Unlock()
}

// SetEndHook installs a callback invoked exactly once per session after the
// recording row and WAV have been finalized (including crash-relevant error
// paths). It runs on the capture (or Stop) goroutine, so it must return fast.
func (s *Service) SetEndHook(fn func(EndInfo)) {
	s.mu.Lock()
	s.endHook = fn
	s.mu.Unlock()
}

// HandleLevel forwards throttled capture level events to the renderer.
func (s *Service) HandleLevel(level audio.Level) {
	s.emitEvent("audio.level", level)
}

// HandlePCM forwards captured PCM frames for the active session to the PCM
// tap (dictation). Frames for ended or unknown sessions are dropped.
func (s *Service) HandlePCM(sessionID string, pcm []byte) {
	if sessionID == "" || len(pcm) == 0 {
		return
	}
	s.mu.Lock()
	if s.active == nil || s.active.ID != sessionID {
		s.mu.Unlock()
		return
	}
	tap := s.pcmTap
	s.mu.Unlock()
	if tap != nil {
		tap(sessionID, pcm)
	}
}

// HandleDone is the recorder OnDone callback. It finalizes the metadata row
// and emits audio.record.done exactly once per session.
func (s *Service) HandleDone(summary audio.Summary) {
	s.finalize(summary, nil)
}

// HandleError is the recorder OnError callback: capture failed mid-session
// but the partial WAV was preserved. The row is marked failed with the reason
// so recovery/retry UI can still find the audio.
func (s *Service) HandleError(summary audio.Summary, message string) {
	msg := logging.Redact(message)
	if s.repo != nil && summary.SessionID != "" {
		if err := s.repo.MarkFailed(summary.SessionID, summary.EndedAt, msg); err != nil {
			logging.Warn("recording mark failed id=%s error=%v", summary.SessionID, err)
		}
	}
	logging.Warn("recording capture error sessionId=%s error=%s", summary.SessionID, msg)
	s.emitEvent("audio.record.error", map[string]any{
		"summary": summary,
		"message": msg,
	})
}

// finalize writes final file stats to the metadata row, emits
// audio.record.done and runs the end hook exactly once per session id.
func (s *Service) finalize(summary audio.Summary, runErr error) {
	id := summary.SessionID
	if id == "" {
		return
	}
	s.mu.Lock()
	if s.finalized[id] {
		s.mu.Unlock()
		return
	}
	s.finalized[id] = true
	if s.active != nil && s.active.ID == id {
		s.active = nil
	}
	hook := s.endHook
	s.mu.Unlock()

	// Capture failures are also carried on the summary (set by the recorder
	// before OnDone), so a failure path that only receives OnDone still marks
	// the row failed.
	if runErr == nil && summary.Error != "" {
		runErr = errors.New(summary.Error)
	}

	fileBytes := int64(44) + summary.DataBytes
	if info, err := os.Stat(summary.Path); err == nil {
		fileBytes = info.Size()
	}

	status := store.RecordingStatusReady
	errText := ""
	if runErr != nil {
		status = store.RecordingStatusFailed
		errText = logging.Redact(runErr.Error())
	} else if !summary.WAVValid {
		status = store.RecordingStatusFailed
		errText = "WAV validation failed: " + logging.Redact(summary.WAVError)
	}
	if s.repo != nil {
		if err := s.repo.Finalize(id, fileBytes, summary.DurationMs, summary.EndedAt, status, errText); err != nil {
			logging.Warn("recording finalize failed id=%s error=%v", id, err)
		}
	}
	s.emitEvent("audio.record.done", summary)
	if hook != nil {
		hook(EndInfo{Summary: summary, Error: errText})
	}
}

// startError maps recorder start failures to normalized IPC errors, redacting
// any credentials from the underlying message.
func startError(err error) *ipc.Error {
	if errors.Is(err, audio.ErrAlreadyRecording) {
		return ipc.Err(ipc.CodeConflict, "A recording is already in progress.")
	}
	msg := logging.Redact(err.Error())
	logging.Warn("recording start failed: %s", msg)
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "access is denied") || strings.Contains(lower, "permission") || strings.Contains(lower, "0x80070005") {
		return ipc.Err(ipc.CodeMicPermission, "Microphone access was denied. Check Windows privacy settings and allow microphone access for desktop apps.")
	}
	return ipc.Err(ipc.CodeMicUnavailable, "Could not start microphone capture: "+msg)
}

// RegisterHandlers registers audio.record.* and recordings.* handlers.
func (s *Service) RegisterHandlers(router *ipc.Router) {
	router.Handle("audio.record.start", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var in StartInput
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &in); err != nil {
				return nil, ipc.Err(ipc.CodeBadRequest, "invalid audio.record.start parameters")
			}
		}
		out, err := s.Start(in)
		if err != nil {
			return nil, asIPCError(err)
		}
		return out, nil
	})

	router.Handle("audio.record.stop", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		summary, err := s.Stop()
		if err != nil {
			return nil, asIPCError(err)
		}
		return summary, nil
	})

	router.Handle("audio.record.status", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		if active, ok := s.Active(); ok {
			return map[string]any{"recording": active}, nil
		}
		return map[string]any{"recording": nil}, nil
	})

	router.Handle("recordings.list", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			Limit int `json:"limit"`
		}
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, ipc.Err(ipc.CodeBadRequest, "invalid recordings.list parameters")
			}
		}
		rows, err := s.repo.List(p.Limit)
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"recordings": rows}, nil
	})

	router.Handle("recordings.get", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			RecordingID string `json:"recordingId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid recordings.get parameters")
		}
		if strings.TrimSpace(p.RecordingID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "recordingId is required")
		}
		rec, err := s.repo.Get(p.RecordingID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, ipc.Err(ipc.CodeNotFound, "recording not found: "+p.RecordingID)
			}
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"recording": rec}, nil
	})
}

func asIPCError(err error) *ipc.Error {
	var ipcErr *ipc.Error
	if errors.As(err, &ipcErr) {
		return ipcErr
	}
	return ipc.Err(ipc.CodeInternal, logging.Redact(err.Error()))
}
