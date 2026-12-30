package dictation

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/logging"
	"github.com/ainote/ainote/core/internal/providercatalog"
	"github.com/ainote/ainote/core/internal/providerconfig"
	"github.com/ainote/ainote/core/internal/recording"
	"github.com/ainote/ainote/core/internal/store"
	"github.com/ainote/ainote/core/internal/stt"
)

// Dictation event names (Section 3.2 of the implementation plan).
const (
	EventState   = "dictation.state"
	EventFinal   = "dictation.final"
	EventError   = "dictation.error"
	EventPartial = "dictation.partial" // reserved for streaming mode (1B)
)

// State is the dictation session state machine value.
type State string

const (
	StateIdle       State = "idle"
	StateStarting   State = "starting"
	StateListening  State = "listening"
	StateStopping   State = "stopping"
	StateFinalizing State = "finalizing"
	StateError      State = "error"
)

// ModeChunked is the 1A dictation mode: VAD chunks transcribed by batch STT.
const ModeChunked = "chunked"
// ModeStreaming is the dictation mode: live streaming STT via WebSocket.
const ModeStreaming = "streaming"

// ErrStreamClosed is returned when WritePCM is called after Close.
var ErrStreamClosed = errors.New("stream session closed")

// ErrSessionFinalized is returned when WritePCM is called after Finalize.
var ErrSessionFinalized = errors.New("stream session finalized")

// Default streaming chunk size: ~100ms of 16kHz mono PCM16 = 3200 bytes.
const streamChunkBytes = 3200

// maxFinalWait is how long to wait for final results after Finalize.
const maxFinalWait = 10 * time.Second

const defaultFinalizeTimeout = 3 * time.Minute

// EmitFunc sends an async event to the renderer.
type EmitFunc func(event string, payload any)

// ManagerConfig wires the dictation manager. Recordings, Recording and
// Transcripts are required; Notes is required to validate noteId on start.
type ManagerConfig struct {
	Recordings   *store.RecordingRepository
	Transcripts  *store.TranscriptRepository
	Notes        *store.NoteRepository
	Recording    *recording.Service
	STT          *stt.Service
	ProviderCfg  *providerconfig.Service
	Emit         EmitFunc
	Chunker      ChunkerConfig      // zero uses DefaultChunkerConfig
	Scheduler    SchedulerConfig    // Transcriber/callbacks are supplied per session
	AdapterFactory TranscriberFactory // test/embedding override for stt.Service.Adapter
	Streamer     streamer           // streaming STT provider (nil = chunked mode only)
	FinalizeTimeout time.Duration
	Now             func() time.Time
}

// streamer is the interface for streaming STT providers.
type streamer interface {
	NewSession(cfg StreamConfig) (StreamSession, error)
}

// StreamConfig configures a streaming STT session.
type StreamConfig struct {
	ProviderID string
	ModelID    string
	Language   string
	APIKey     string
	BaseURL    string

	// OnFinal is called when a final transcript segment is received.
	OnFinal func(text string, startMs, endMs int64)
	// OnPartial is called when interim transcript text is received.
	OnPartial func(text string)
	// OnError is called when a non-fatal error occurs.
	OnError func(err error)
}

// StreamSession is a live speech-to-text session.
type StreamSession interface {
	// WritePCM sends PCM16 audio frames to the provider.
	WritePCM(pcm []byte) error
	// Finalize signals that no more audio will be sent and waits for any
	// remaining final results (bounded timeout).
	Finalize() error
	// Close aborts the session and releases all resources.
	Close() error
}

// Manager owns the live dictation session: capture -> chunker -> scheduler ->
// persisted transcript segments + renderer events.
type Manager struct {
	recordings      *store.RecordingRepository
	transcripts     *store.TranscriptRepository
	notes           *store.NoteRepository
	recording       *recording.Service
	stt             *stt.Service
	providerCfg     *providerconfig.Service
	emit            EmitFunc
	chunkerCfg      ChunkerConfig
	schedulerCfg    SchedulerConfig
	adapterFactory  TranscriberFactory
	finalizeTimeout time.Duration
	now             func() time.Time

	mu      sync.Mutex
	current *session
	streamer streamer
}

// StartInput is the input for dictation.start.
type StartInput struct {
	NoteID     string `json:"noteId,omitempty"`
	AnchorID   string `json:"anchorId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
	Language   string `json:"language,omitempty"`
	DeviceID   string `json:"deviceId,omitempty"`
}

// StartOutput is returned by dictation.start. SessionID equals RecordingID.
type StartOutput struct {
	SessionID    string `json:"sessionId"`
	RecordingID  string `json:"recordingId"`
	NoteID       string `json:"noteId,omitempty"`
	AnchorID     string `json:"anchorId,omitempty"`
	ProviderID   string `json:"providerId"`
	ModelID      string `json:"modelId"`
	Language     string `json:"language,omitempty"`
	Mode         string `json:"mode"`
	TranscriptID string `json:"transcriptId"`
	State        string `json:"state"`
	StartedAt    string `json:"startedAt"`
}

// StateEvent is the payload of dictation.state.
type StateEvent struct {
	SessionID  string `json:"sessionId"`
	State      string `json:"state"`
	Mode       string `json:"mode"`
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
}

// FinalEvent is the payload of dictation.final, emitted in chunk order as each
// chunk is committed.
type FinalEvent struct {
	SessionID  string `json:"sessionId"`
	NoteID     string `json:"noteId,omitempty"`
	AnchorID   string `json:"anchorId,omitempty"`
	ChunkIndex int    `json:"chunkIndex"`
	Text       string `json:"text"`
	StartMs    int64  `json:"startMs"`
	EndMs      int64  `json:"endMs"`
	SegmentID  string `json:"segmentId"`
}

// PartialEvent is the payload of dictation.partial, emitted during streaming
// dictation as interim text is received.
type PartialEvent struct {
	SessionID string `json:"sessionId"`
	Text      string `json:"text"`
}

// ErrorEvent is the payload of dictation.error. AudioPreserved reports that the
// captured WAV is still on disk for retry/recovery.
type ErrorEvent struct {
	SessionID      string `json:"sessionId"`
	RecordingID    string `json:"recordingId"`
	Error          string `json:"error"`
	Code           string `json:"code,omitempty"`
	AudioPreserved bool   `json:"audioPreserved"`
	FailedChunks   int    `json:"failedChunks,omitempty"`
	ProviderID     string `json:"providerId,omitempty"`
	ModelID        string `json:"modelId,omitempty"`
}

// StopOutput is returned by dictation.stop and dictation.cancel.
type StopOutput struct {
	SessionID      string `json:"sessionId"`
	RecordingID    string `json:"recordingId"`
	TranscriptID   string `json:"transcriptId,omitempty"`
	State          string `json:"state"`
	Text           string `json:"text"`
	Segments       int    `json:"segments"`
	FailedChunks   int    `json:"failedChunks"`
	Error          string `json:"error,omitempty"`
	Code           string `json:"code,omitempty"`
	AudioPreserved bool   `json:"audioPreserved"`
	Cancelled      bool   `json:"cancelled,omitempty"`
	DurationMs     int64  `json:"durationMs"`
	WAVPath        string `json:"wavPath,omitempty"`
}

type session struct {
	id           string
	noteID       string
	anchorID     string
	providerID   string
	modelID      string
	language     string
	mode         string
	transcriptID string
	startedAt    string

	// pcmMu serializes PCM ingestion with the end-of-capture flush so no chunk
	// can be enqueued after the scheduler is closed.
	pcmMu   sync.Mutex
	chunker *Chunker

	scheduler *Scheduler
	streamSess StreamSession

	// started is closed once the starting/listening events have been emitted,
	// so a capture that ends immediately can never emit finalizing first.
	started chan struct{}

	mu              sync.Mutex
	state           State
	cancelled       bool
	pcmClosed       bool
	endSeen         bool
	stoppingEmitted bool
	endInfo         recording.EndInfo
	endErr          *ipc.Error
	textParts       []string
	committed       int
	failed          int
	firstFailure    *Failure
	result          StopOutput

	endOnce sync.Once
	done    chan struct{}
}

// NewManager validates cfg, wires the recording service hooks and returns a
// manager ready to handle dictation.* requests.
func NewManager(cfg ManagerConfig) (*Manager, error) {
	if cfg.Recordings == nil {
		return nil, errors.New("dictation: recording repository is required")
	}
	if cfg.Transcripts == nil {
		return nil, errors.New("dictation: transcript repository is required")
	}
	if cfg.Recording == nil {
		return nil, errors.New("dictation: recording service is required")
	}
	if _, err := NewChunker(cfg.Chunker); err != nil {
		return nil, err
	}
	m := &Manager{
		recordings:      cfg.Recordings,
		transcripts:     cfg.Transcripts,
		notes:           cfg.Notes,
		recording:       cfg.Recording,
		stt:             cfg.STT,
		providerCfg:     cfg.ProviderCfg,
		emit:            cfg.Emit,
		chunkerCfg:      cfg.Chunker,
		schedulerCfg:    cfg.Scheduler,
		adapterFactory:  cfg.AdapterFactory,
		finalizeTimeout: cfg.FinalizeTimeout,
		now:             cfg.Now,
	}
	if m.emit == nil {
		m.emit = func(string, any) {}
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.finalizeTimeout <= 0 {
		m.finalizeTimeout = defaultFinalizeTimeout
	}
	// Capture PCM only reaches the session that owns the active recording id;
	// plain audio.record.* sessions are ignored.
	m.recording.SetPCMTap(m.onPCM)
	m.recording.SetEndHook(m.onCaptureEnd)
	return m, nil
}

// RegisterHandlers registers dictation.start/stop/cancel on the IPC router.
func (m *Manager) RegisterHandlers(router *ipc.Router) {
	router.Handle("dictation.start", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var in StartInput
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &in); err != nil {
				return nil, ipc.Err(ipc.CodeBadRequest, "invalid dictation.start parameters")
			}
		}
		out, err := m.Start(in)
		if err != nil {
			return nil, asIPCError(err)
		}
		return out, nil
	})

	router.Handle("dictation.stop", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		in, err := parseSessionInput(params, "dictation.stop")
		if err != nil {
			return nil, err
		}
		out, serr := m.Stop(ctx, in.SessionID)
		if serr != nil {
			return nil, asIPCError(serr)
		}
		return out, nil
	})

	router.Handle("dictation.cancel", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		in, err := parseSessionInput(params, "dictation.cancel")
		if err != nil {
			return nil, err
		}
		out, cerr := m.Cancel(ctx, in.SessionID)
		if cerr != nil {
			return nil, asIPCError(cerr)
		}
		return out, nil
	})
}

// SessionInput is the optional input for dictation.stop / dictation.cancel.
// When sessionId is omitted the active session is used; when it is supplied it
// must match the active session.
type SessionInput struct {
	SessionID string `json:"sessionId,omitempty"`
}

func parseSessionInput(params json.RawMessage, method string) (SessionInput, *ipc.Error) {
	var in SessionInput
	if len(params) == 0 || string(params) == "null" {
		return in, nil
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return in, ipc.Err(ipc.CodeBadRequest, "invalid "+method+" parameters")
	}
	return in, nil
}

// StatusOutput describes the active dictation session (or idle).
type StatusOutput struct {
	Active     bool   `json:"active"`
	SessionID  string `json:"sessionId,omitempty"`
	State      string `json:"state"`
	Mode       string `json:"mode,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
	StartedAt  string `json:"startedAt,omitempty"`
}

// Status returns a snapshot of the dictation manager state.
func (m *Manager) Status() StatusOutput {
	sess := m.currentSession()
	if sess == nil {
		return StatusOutput{Active: false, State: string(StateIdle)}
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return StatusOutput{
		Active:     true,
		SessionID:  sess.id,
		State:      string(sess.state),
		Mode:       sess.mode,
		ProviderID: sess.providerID,
		ModelID:    sess.modelID,
		StartedAt:  sess.startedAt,
	}
}

// Start validates the request, resolves the STT provider/model, starts
// microphone capture, creates the transcript row and emits starting/listening.
//
// State events for the new session may be delivered before the dictation.start
// response; the response carries the authoritative sessionId.
func (m *Manager) Start(in StartInput) (StartOutput, error) {
	noteID := strings.TrimSpace(in.NoteID)
	anchorID := strings.TrimSpace(in.AnchorID)
	deviceID := strings.TrimSpace(in.DeviceID)

	if noteID != "" {
		if m.notes == nil {
			return StartOutput{}, ipc.Err(ipc.CodeInternal, "note store is unavailable")
		}
		if _, err := m.notes.Get(noteID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return StartOutput{}, ipc.Err(ipc.CodeNotFound, "note not found: "+noteID)
			}
			return StartOutput{}, ipc.Err(ipc.CodeInternal, "load note: "+logging.Redact(err.Error()))
		}
	}

	target, err := m.resolveSTT(in.ProviderID, in.ModelID, in.Language, TaskLiveSTT)
	if err != nil {
		return StartOutput{}, err
	}

	sessionID := uuid.NewString()
	startedAt := m.now().UTC().Format(time.RFC3339Nano)

	isStreaming := false
	if pc := providercatalog.ByID(target.ProviderID); pc != nil && pc.HasCapability(providercatalog.CapSTTStreaming) {
		isStreaming = true
	}

	sess := &session{
		id:           sessionID,
		noteID:       noteID,
		anchorID:     anchorID,
		providerID:   target.ProviderID,
		modelID:      target.ModelID,
		language:     target.Language,
		mode:         ModeChunked,
		transcriptID: uuid.NewString(),
		startedAt:    startedAt,
		state:        StateStarting,
		started:      make(chan struct{}),
		done:         make(chan struct{}),
	}

	if isStreaming {
		sess.mode = ModeStreaming
		sessStream, err := m.streamer.NewSession(StreamConfig{
			ProviderID: target.ProviderID,
			ModelID:    target.ModelID,
			Language:   target.Language,
			APIKey:     "",
			OnFinal: func(text string, startMs, endMs int64) {
				sess.mu.Lock()
				if sess.state != StateError && sess.state != StateIdle {
					m.emit(EventFinal, FinalEvent{
						SessionID:  sess.id,
						NoteID:     sess.noteID,
						AnchorID:   sess.anchorID,
						ChunkIndex: sess.committed,
						Text:       text,
						StartMs:    startMs,
						EndMs:      endMs,
					})
				}
				sess.mu.Unlock()
			},
			OnPartial: func(text string) {
				sess.mu.Lock()
				if sess.state != StateError && sess.state != StateIdle {
					m.emit(EventPartial, PartialEvent{
						SessionID: sess.id,
						Text:      text,
					})
				}
				sess.mu.Unlock()
			},
			OnError: func(err error) {
				sess.mu.Lock()
				if sess.state != StateError && sess.state != StateIdle {
					m.emit(EventError, ErrorEvent{
						SessionID: sess.id,
						Error:     err.Error(),
					})
				}
				sess.mu.Unlock()
			},
		})
		if err != nil {
			return StartOutput{}, ipc.Err(ipc.CodeInternal, "create stream session: "+err.Error())
		}
		sess.streamSess = sessStream
	} else {
		chunker, err := NewChunker(m.chunkerCfg)
		if err != nil {
			return StartOutput{}, ipc.Err(ipc.CodeInternal, "create chunker: "+err.Error())
		}
		sess.chunker = chunker

		schedCfg := m.schedulerCfg
		schedCfg.Transcriber = target.Transcriber
		schedCfg.Model = target.ModelID
		schedCfg.Language = target.Language
		schedCfg.OnCommit = func(c Commit) { m.commitChunk(sess, c) }
		schedCfg.OnError = func(f Failure) { m.failChunk(sess, f) }
		sched, err := NewScheduler(schedCfg)
		if err != nil {
			return StartOutput{}, ipc.Err(ipc.CodeInternal, "create scheduler: "+err.Error())
		}
		sess.scheduler = sched
	}

	// Hold the manager lock through setup so the capture goroutine's OnPCM
	// callback cannot enqueue chunks before the transcript row exists.
	m.mu.Lock()
	if m.current != nil {
		m.mu.Unlock()
		return StartOutput{}, ipc.Err(ipc.CodeConflict, "A dictation session is already in progress.")
	}
	m.current = sess

	var notePtr *string
	if noteID != "" {
		n := noteID
		notePtr = &n
	}
	if _, err := m.recording.Start(recording.StartInput{
		ID:       sessionID,
		NoteID:   notePtr,
		DeviceID: deviceID,
	}); err != nil {
		if m.current == sess {
			m.current = nil
		}
		m.mu.Unlock()
		return StartOutput{}, err
	}

	tr := &store.Transcript{
		ID:          sess.transcriptID,
		RecordingID: sessionID,
		ProviderID:  &sess.providerID,
		ModelID:     &sess.modelID,
		Status:      store.TranscriptStatusRunning,
	}
	if notePtr != nil {
		tr.NoteID = notePtr
	}
	if sess.language != "" {
		l := sess.language
		tr.Language = &l
	}
	if err := m.transcripts.Create(tr); err != nil {
		// Roll back capture so we never leave an unmanaged recording running.
		if m.current == sess {
			m.current = nil
		}
		m.mu.Unlock()
		// The end hook ignores this session because m.current is already nil.
		_, _ = m.recording.Stop()
		msg := logging.Redact(err.Error())
		logging.Warn("dictation: create transcript failed sessionId=%s error=%s", sessionID, msg)
		return StartOutput{}, ipc.Err(ipc.CodeInternal, "Could not save transcript metadata: "+msg)
	}
	if err := m.recordings.SetTranscriptionInfo(sessionID, sess.providerID, sess.modelID, sess.language); err != nil {
		logging.Warn("dictation: set recording transcription info failed sessionId=%s error=%v", sessionID, err)
	}
	sess.mu.Lock()
	sess.state = StateListening
	sess.mu.Unlock()

	// State events are emitted in order while the manager lock is still held
	// so a concurrent stop/cancel cannot emit stopping before listening.
	m.emitState(sess, StateStarting)
	m.emitState(sess, StateListening)
	close(sess.started)
	m.mu.Unlock()

	logging.Info("dictation started sessionId=%s provider=%s model=%s noteId=%s", sessionID, sess.providerID, sess.modelID, noteID)
	return StartOutput{
		SessionID:    sessionID,
		RecordingID:  sessionID,
		NoteID:       noteID,
		AnchorID:     anchorID,
		ProviderID:   sess.providerID,
		ModelID:      sess.modelID,
		Language:     sess.language,
		Mode:         sess.mode,
		TranscriptID: sess.transcriptID,
		State:        string(StateListening),
		StartedAt:    startedAt,
	}, nil
}

// sessionFor returns the active session. When sessionID is non-empty it must
// match the active session, so a stale renderer request cannot stop a newer
// recording.
func (m *Manager) sessionFor(sessionID string) (*session, error) {
	sess := m.currentSession()
	if sess == nil {
		return nil, ipc.Err(ipc.CodeNotFound, "No dictation session is active.")
	}
	if sessionID = strings.TrimSpace(sessionID); sessionID != "" && sessionID != sess.id {
		return nil, ipc.Err(ipc.CodeNotFound, "Dictation session is not active: "+sessionID)
	}
	return sess, nil
}

// Stop ends capture, flushes the final chunk, waits for pending transcriptions
// and finalizes the transcript/recording rows. It is safe to call when an
// auto-stop is already finalizing (it then just waits for the result). An
// optional sessionID must match the active session.
func (m *Manager) Stop(ctx context.Context, sessionID string) (StopOutput, error) {
	sess, err := m.sessionFor(sessionID)
	if err != nil {
		return StopOutput{}, err
	}
	sess.mu.Lock()
	st := sess.state
	ended := sess.endSeen
	sess.mu.Unlock()
	if ended || st == StateStopping || st == StateFinalizing {
		return m.waitSession(ctx, sess)
	}
	if st != StateListening && st != StateStarting {
		return StopOutput{}, ipc.Err(ipc.CodeNotFound, "No dictation session is active.")
	}
	sess.mu.Lock()
	sess.state = StateStopping
	sess.mu.Unlock()
	m.emitStoppingOnce(sess)

	if m.recording != nil {
		if _, err := m.recording.Stop(); err != nil {
			var ie *ipc.Error
			if !errors.As(err, &ie) {
				ie = ipc.Err(ipc.CodeInternal, logging.Redact(err.Error()))
			}
			// The capture-end hook normally already finalized the session; if
			// not (for example the engine lost the session), finalize here so
			// Stop can never hang.
			m.endSession(sess, recording.EndInfo{}, ie)
		}
	} else {
		m.endSession(sess, recording.EndInfo{}, ipc.Err(ipc.CodeInternal, "audio capture service is unavailable"))
	}
	return m.waitSession(ctx, sess)
}

// Cancel aborts the active dictation session: capture is stopped, pending and
// in-flight transcriptions are discarded, already committed chunks stay, and
// the audio file is preserved. An optional sessionID must match the active
// session.
func (m *Manager) Cancel(ctx context.Context, sessionID string) (StopOutput, error) {
	sess, err := m.sessionFor(sessionID)
	if err != nil {
		return StopOutput{}, err
	}
	sess.mu.Lock()
	already := sess.cancelled
	sess.cancelled = true
	st := sess.state
	ended := sess.endSeen
	sess.mu.Unlock()

	if !already {
		sess.scheduler.Cancel()
	}
	if !ended && st != StateStopping && st != StateFinalizing {
		sess.mu.Lock()
		sess.state = StateStopping
		sess.mu.Unlock()
		m.emitStoppingOnce(sess)
		if m.recording != nil {
			if _, err := m.recording.Stop(); err != nil {
				var ie *ipc.Error
				if !errors.As(err, &ie) {
					ie = ipc.Err(ipc.CodeInternal, logging.Redact(err.Error()))
				}
				m.endSession(sess, recording.EndInfo{}, ie)
			}
		} else {
			m.endSession(sess, recording.EndInfo{}, nil)
		}
	}
	res, err := m.waitSession(ctx, sess)
	if err != nil {
		return res, err
	}
	res.Cancelled = true
	return res, nil
}

// ActiveSession reports the session id and state of the current session.
func (m *Manager) ActiveSession() (string, State, bool) {
	sess := m.currentSession()
	if sess == nil {
		return "", "", false
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.id, sess.state, true
}

func (m *Manager) currentSession() *session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current
}

func (m *Manager) isActive(recordingID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current != nil && m.current.id == recordingID
}

func (m *Manager) waitSession(ctx context.Context, sess *session) (StopOutput, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-sess.done:
		sess.mu.Lock()
		res := sess.result
		sess.mu.Unlock()
		return res, nil
	case <-ctx.Done():
		partial := StopOutput{SessionID: sess.id, RecordingID: sess.id, State: string(StateFinalizing)}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return partial, ipc.Err(ipc.CodeTimeout, "Dictation is still finalizing in the background.")
		}
		return partial, ipc.Err(ipc.CodeCancelled, "Stopped waiting for dictation finalization; it continues in the background.")
	}
}

// onPCM is the recording service PCM tap. It feeds only the active dictation
// session and never blocks the capture loop for long.
func (m *Manager) onPCM(sessionID string, pcm []byte) {
	sess := m.currentSession()
	if sess == nil || sess.id != sessionID {
		return
	}
	sess.pcmMu.Lock()
	defer sess.pcmMu.Unlock()
	sess.mu.Lock()
	closed := sess.pcmClosed || sess.cancelled
	sess.mu.Unlock()
	if closed {
		return
	}
	if sess.streamSess != nil {
		if err := sess.streamSess.WritePCM(pcm); err != nil {
			sess.mu.Lock()
			m.emit(EventError, ErrorEvent{
				SessionID: sess.id,
				Error:     err.Error(),
			})
			sess.mu.Unlock()
		}
		return
	}
	for _, ch := range sess.chunker.Write(pcm) {
		m.enqueueChunk(sess, ch)
	}
}

func (m *Manager) enqueueChunk(sess *session, ch Chunk) {
	if err := sess.scheduler.Enqueue(ch); err != nil && !errors.Is(err, ErrSchedulerClosed) {
		logging.Warn("dictation: enqueue chunk failed sessionId=%s index=%d error=%v", sess.id, ch.Index, err)
	}
}

// onCaptureEnd is the recording service end hook. It runs for every recording;
// only dictation sessions are handled here.
func (m *Manager) onCaptureEnd(info recording.EndInfo) {
	id := info.Summary.SessionID
	if id == "" {
		return
	}
	sess := m.currentSession()
	if sess == nil || sess.id != id {
		return
	}
	m.endSession(sess, info, nil)
}

// endSession closes PCM ingestion, flushes the chunker (unless cancelled),
// closes/cancels the scheduler and starts the finalization goroutine. It is
// idempotent per session.
func (m *Manager) endSession(sess *session, info recording.EndInfo, stopErr *ipc.Error) {
	sess.endOnce.Do(func() {
		sess.pcmMu.Lock()
		sess.mu.Lock()
		sess.endSeen = true
		sess.pcmClosed = true
		cancelled := sess.cancelled
		sess.mu.Unlock()
		if cancelled {
			if sess.streamSess != nil {
				sess.streamSess.Close()
			}
		} else if sess.streamSess != nil {
			sess.streamSess.Finalize()
		} else {
			for _, ch := range sess.chunker.Flush() {
				m.enqueueChunk(sess, ch)
			}
			sess.scheduler.Close()
		}
		sess.pcmMu.Unlock()

		sess.mu.Lock()
		sess.endInfo = info
		sess.endErr = stopErr
		sess.mu.Unlock()
		go m.runFinalize(sess)
	})
}

func (m *Manager) runFinalize(sess *session) {
	// Never emit stopping/finalizing before starting/listening, even when the
	// capture ends immediately.
	<-sess.started
	m.emitStoppingOnce(sess)
	sess.mu.Lock()
	sess.state = StateFinalizing
	sess.mu.Unlock()
	m.emitState(sess, StateFinalizing)

	if sess.streamSess != nil {
		// Streaming mode: no scheduler to wait on; finalization already
		// happened in endSession via Finalize().
		m.completeSession(sess, nil)
		return
	}
	waitCtx, cancelWait := context.WithTimeout(context.Background(), m.finalizeTimeout)
	waitErr := sess.scheduler.Wait(waitCtx)
	cancelWait()
	if waitErr != nil {
		// Pending chunks timed out: abort them and give workers a short grace
		// period so no callback races with finalization.
		sess.scheduler.Cancel()
		graceCtx, cancelGrace := context.WithTimeout(context.Background(), 5*time.Second)
		_ = sess.scheduler.Wait(graceCtx)
		cancelGrace()
	}
	m.completeSession(sess, waitErr)
}

func (m *Manager) commitChunk(sess *session, c Commit) {
	seg := &store.TranscriptSegment{
		TranscriptID: sess.transcriptID,
		StartMs:      c.StartMs,
		EndMs:        c.EndMs,
		Text:         c.Text,
		IsFinal:      true,
		Source:       store.SegmentSourceChunked,
	}
	if err := m.transcripts.AppendSegment(seg); err != nil {
		logging.Warn("dictation: persist segment failed sessionId=%s index=%d error=%v", sess.id, c.Index, err)
		seg.ID = ""
	}
	sess.mu.Lock()
	sess.textParts = append(sess.textParts, c.Text)
	sess.committed++
	sess.mu.Unlock()
	m.emit(EventFinal, FinalEvent{
		SessionID:  sess.id,
		NoteID:     sess.noteID,
		AnchorID:   sess.anchorID,
		ChunkIndex: c.Index,
		Text:       c.Text,
		StartMs:    c.StartMs,
		EndMs:      c.EndMs,
		SegmentID:  seg.ID,
	})
}

func (m *Manager) failChunk(sess *session, f Failure) {
	sess.mu.Lock()
	sess.failed++
	if sess.firstFailure == nil {
		cp := f
		sess.firstFailure = &cp
	}
	sess.mu.Unlock()
	logging.Warn("dictation chunk failed sessionId=%s index=%d attempts=%d error=%s",
		sess.id, f.Index, f.Attempts, logging.Redact(f.Error))
}

// completeSession decides the terminal state, persists the recording and
// transcript status, clears the active session, emits dictation.error (if any)
// and the terminal dictation.state, then closes sess.done.
func (m *Manager) completeSession(sess *session, waitErr error) {
	sess.mu.Lock()
	cancelled := sess.cancelled
	info := sess.endInfo
	endErr := sess.endErr
	text := strings.Join(sess.textParts, " ")
	committed := sess.committed
	failed := sess.failed
	firstFailure := sess.firstFailure
	endedAt := info.Summary.EndedAt
	wavPath := info.Summary.Path
	durationMs := info.Summary.DurationMs
	sess.mu.Unlock()

	if endedAt == "" {
		endedAt = m.now().UTC().Format(time.RFC3339Nano)
	}
	if wavPath == "" || durationMs == 0 {
		if rec, err := m.recordings.Get(sess.id); err == nil {
			if wavPath == "" {
				wavPath = rec.FilePath
			}
			if durationMs == 0 {
				durationMs = rec.DurationMs
			}
		}
	}
	audioPreserved := false
	if wavPath != "" {
		if _, err := os.Stat(wavPath); err == nil {
			audioPreserved = true
		}
	}

	terminal := StateIdle
	errCode, errMsg := "", ""
	switch {
	case cancelled:
		terminal = StateIdle
	case info.Error != "" || endErr != nil:
		terminal = StateError
		errCode = ipc.CodeInternal
		if endErr != nil && endErr.Code != "" {
			errCode = endErr.Code
		}
		switch {
		case info.Error != "":
			errMsg = logging.Redact(info.Error)
		case endErr != nil && endErr.Message != "":
			errMsg = logging.Redact(endErr.Message)
		default:
			errMsg = "Audio capture stopped with an error. Audio was preserved."
		}
	case waitErr != nil:
		terminal = StateError
		errCode = ipc.CodeTimeout
		errMsg = "Transcription timed out while finalizing dictation. Audio was preserved."
	case failed > 0:
		terminal = StateError
		errCode, errMsg = failureError(firstFailure)
	default:
		terminal = StateIdle
	}

	// Recording row: recording -> transcribing (set at start) -> ready/failed.
	if terminal == StateError {
		if err := m.recordings.MarkFailed(sess.id, endedAt, logging.Redact(errMsg)); err != nil {
			logging.Warn("dictation: mark recording failed id=%s error=%v", sess.id, err)
		}
	} else if cancelled {
		if err := m.recordings.MarkFailed(sess.id, endedAt, "Dictation cancelled"); err != nil {
			logging.Warn("dictation: mark recording cancelled id=%s error=%v", sess.id, err)
		}
	} else {
		if err := m.recordings.SetStatus(sess.id, store.RecordingStatusReady); err != nil {
			logging.Warn("dictation: mark recording ready id=%s error=%v", sess.id, err)
		}
	}

	// Transcript row: running -> done/failed/cancelled.
	trStatus := store.TranscriptStatusDone
	switch {
	case cancelled:
		trStatus = store.TranscriptStatusCancelled
	case terminal == StateError:
		trStatus = store.TranscriptStatusFailed
	}
	if err := m.transcripts.SetStatus(sess.transcriptID, trStatus); err != nil {
		logging.Warn("dictation: set transcript status failed id=%s error=%v", sess.transcriptID, err)
	}

	// Clear the active session before announcing the terminal state so a
	// listener that starts a new dictation immediately is not rejected.
	m.mu.Lock()
	if m.current == sess {
		m.current = nil
	}
	m.mu.Unlock()

	if terminal == StateError {
		m.emit(EventError, ErrorEvent{
			SessionID:      sess.id,
			RecordingID:    sess.id,
			Error:          errMsg,
			Code:           errCode,
			AudioPreserved: audioPreserved,
			FailedChunks:   failed,
			ProviderID:     sess.providerID,
			ModelID:        sess.modelID,
		})
	}
	m.emitState(sess, terminal)

	res := StopOutput{
		SessionID:      sess.id,
		RecordingID:    sess.id,
		TranscriptID:   sess.transcriptID,
		State:          string(terminal),
		Text:           text,
		Segments:       committed,
		FailedChunks:   failed,
		Error:          errMsg,
		Code:           errCode,
		AudioPreserved: audioPreserved,
		Cancelled:      cancelled,
		DurationMs:     durationMs,
		WAVPath:        wavPath,
	}
	sess.mu.Lock()
	sess.state = terminal
	sess.result = res
	sess.mu.Unlock()
	close(sess.done)

	logging.Info("dictation finished sessionId=%s state=%s cancelled=%v segments=%d failedChunks=%d audioPreserved=%v",
		sess.id, terminal, cancelled, committed, failed, audioPreserved)
}

func (m *Manager) emitStoppingOnce(sess *session) {
	sess.mu.Lock()
	if sess.stoppingEmitted {
		sess.mu.Unlock()
		return
	}
	sess.stoppingEmitted = true
	if sess.state == StateStarting || sess.state == StateListening {
		sess.state = StateStopping
	}
	sess.mu.Unlock()
	m.emitState(sess, StateStopping)
}

func (m *Manager) emitState(sess *session, st State) {
	m.emit(EventState, StateEvent{
		SessionID:  sess.id,
		State:      string(st),
		Mode:       sess.mode,
		ProviderID: sess.providerID,
		ModelID:    sess.modelID,
	})
}

// failureError extracts the normalized code and redacted message from the
// first permanently failed chunk.
func failureError(f *Failure) (code, msg string) {
	code, msg = ipc.CodeInternal, "Transcription failed."
	if f == nil {
		return code, msg
	}
	if f.Error != "" {
		msg = logging.Redact(f.Error)
	}
	if f.Err == nil {
		return code, msg
	}
	var ie *ipc.Error
	if !errors.As(f.Err, &ie) {
		if f.Err.Error() != "" {
			msg = logging.Redact(f.Err.Error())
		}
		return code, msg
	}
	if ie.Code != "" {
		code = ie.Code
	}
	if ie.Message != "" {
		msg = logging.Redact(ie.Message)
	}
	switch d := ie.Details.(type) {
	case stt.ErrorInfo:
		if d.Code != "" {
			code = d.Code
		}
		if d.Message != "" {
			msg = logging.Redact(d.Message)
		}
	case *stt.ErrorInfo:
		if d != nil {
			if d.Code != "" {
				code = d.Code
			}
			if d.Message != "" {
				msg = logging.Redact(d.Message)
			}
		}
	}
	return code, msg
}

func asIPCError(err error) *ipc.Error {
	var ie *ipc.Error
	if errors.As(err, &ie) {
		return ie
	}
	return ipc.Err(ipc.CodeInternal, logging.Redact(err.Error()))
}
