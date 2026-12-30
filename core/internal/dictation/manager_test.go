package dictation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ainote/ainote/core/internal/audio"
	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/providerconfig"
	"github.com/ainote/ainote/core/internal/recording"
	"github.com/ainote/ainote/core/internal/store"
	"github.com/ainote/ainote/core/internal/stt"
)

// fakeEngine implements recording.Engine for tests.
type fakeEngine struct {
	mu       sync.Mutex
	active   string
	startErr error
	stopErr  error
	wavBytes int64
	started  int
	stopped  int
	lastPath string
}

func (f *fakeEngine) StartWithOptions(opts audio.StartOptions) (audio.StartResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started++
	f.lastPath = opts.Path
	if f.startErr != nil {
		return audio.StartResult{}, f.startErr
	}
	if f.active != "" {
		return audio.StartResult{}, audio.ErrAlreadyRecording
	}
	f.active = opts.ID
	return audio.StartResult{
		SessionID:  opts.ID,
		Path:       opts.Path,
		Device:     "Fake Mic",
		SampleRate: audio.SampleRate,
		Channels:   audio.Channels,
	}, nil
}

func (f *fakeEngine) Stop() (audio.Summary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.active == "" {
		return audio.Summary{}, audio.ErrNotRecording
	}
	f.stopped++
	summary := audio.Summary{
		SessionID:     f.active,
		Path:          f.lastPath,
		Device:        "Fake Mic",
		SampleRate:    audio.SampleRate,
		Channels:      audio.Channels,
		BitsPerSample: audio.BitsPerSample,
		DataBytes:     f.wavBytes,
		DurationMs:    f.wavBytes * 1000 / audio.BytesPerSec,
		WAVValid:      true,
		EndedAt:       time.Date(2026, 12, 30, 10, 0, 5, 0, time.UTC).Format(time.RFC3339Nano),
	}
	if f.lastPath != "" {
		if err := os.MkdirAll(filepath.Dir(f.lastPath), 0o700); err == nil {
			_ = os.WriteFile(f.lastPath, audio.BuildCanonicalWAV(make([]byte, f.wavBytes)), 0o600)
		}
	}
	f.active = ""
	return summary, f.stopErr
}

func (f *fakeEngine) ActiveSessionID() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active
}

func newProviderCfg(t *testing.T) *providerconfig.Service {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "ainote.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`
		INSERT INTO provider_configs (id, provider_id, base_url, chat_model, stt_model, tts_model, tts_voice,
			is_enabled, has_key, key_hint, created_at, updated_at)
		VALUES ('groq', 'groq', 'https://api.groq.com', NULL, 'whisper-large-v3', NULL, NULL, 1, 1, 'v3', datetime('now'), datetime('now'))
	`); err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	return providerconfig.New(db)
}

type fakeTranscriber struct {
	mu      sync.Mutex
	calls   []stt.Request
	results map[int]stt.Result
	errs    map[int]error
}

func (f *fakeTranscriber) Transcribe(ctx context.Context, req stt.Request) (stt.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	idx := len(f.calls) - 1
	res, hasRes := f.results[idx]
	err, hasErr := f.errs[idx]
	f.mu.Unlock()
	if hasErr {
		return stt.Result{}, err
	}
	if !hasRes {
		res = stt.Result{Text: "transcribed " + string(rune('0'+idx))}
	}
	return res, nil
}

type dictationHarness struct {
	db          *store.DB
	mgr         *Manager
	recSvc      *recording.Service
	engine      *fakeEngine
	trRepo      *store.TranscriptRepository
	recRepo     *store.RecordingRepository
	notes       *store.NoteRepository
	transcriber *fakeTranscriber
	emu         sync.Mutex
	events      []struct {
		name    string
		payload any
	}
}

func newDictationHarness(t *testing.T) *dictationHarness {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "ainote.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	recDir := t.TempDir()
	engine := &fakeEngine{wavBytes: 640}
	recSvc := recording.NewServiceWithEngine(
		store.NewRecordingRepository(db),
		nil,
		engine,
		func(string, any) {},
	)
	recSvc.SetRecordingsDir(recDir)

	pc := newProviderCfg(t)
	tr := &fakeTranscriber{results: map[int]stt.Result{}, errs: map[int]error{}}

	mgr, err := NewManager(ManagerConfig{
		Recordings:     store.NewRecordingRepository(db),
		Transcripts:    store.NewTranscriptRepository(db),
		Notes:          store.NewNoteRepository(db),
		Recording:      recSvc,
		ProviderCfg:    pc,
		AdapterFactory: func(string) (Transcriber, error) { return tr, nil },
		Emit:           func(string, any) {},
		Chunker:        DefaultChunkerConfig(),
		Scheduler: SchedulerConfig{
			Concurrency: 1,
			MaxRetries:  0,
			PromptChars: 0,
		},
		FinalizeTimeout: 10 * time.Second,
		Now:             func() time.Time { return time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	h := &dictationHarness{
		db:          db,
		mgr:         mgr,
		recSvc:      recSvc,
		engine:      engine,
		trRepo:      store.NewTranscriptRepository(db),
		recRepo:     store.NewRecordingRepository(db),
		notes:       store.NewNoteRepository(db),
		transcriber: tr,
	}
	mgr.emit = h.recordEvent
	return h
}

func (h *dictationHarness) recordEvent(event string, payload any) {
	h.emu.Lock()
	defer h.emu.Unlock()
	h.events = append(h.events, struct {
		name    string
		payload any
	}{event, payload})
}

func (h *dictationHarness) eventsNamed(name string) []any {
	h.emu.Lock()
	defer h.emu.Unlock()
	var out []any
	for _, e := range h.events {
		if e.name == name {
			out = append(out, e.payload)
		}
	}
	return out
}

func (h *dictationHarness) startSession(t *testing.T, noteID string) string {
	t.Helper()
	out, err := h.mgr.Start(StartInput{NoteID: noteID})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return out.SessionID
}

func TestStartCreatesSessionAndTransitions(t *testing.T) {
	h := newDictationHarness(t)
	sessionID := h.startSession(t, "")

	trs, err := h.trRepo.ListByRecording(sessionID)
	if err != nil {
		t.Fatalf("list transcripts: %v", err)
	}
	if len(trs) != 1 || trs[0].Status != store.TranscriptStatusRunning {
		t.Fatalf("expected running transcript, got %+v", trs)
	}

	rec, err := h.recRepo.Get(sessionID)
	if err != nil {
		t.Fatalf("get recording: %v", err)
	}
	if rec.Status != store.RecordingStatusTranscribing {
		t.Fatalf("recording status = %q, want transcribing", rec.Status)
	}

	states := h.eventsNamed(EventState)
	if len(states) < 2 {
		t.Fatalf("expected starting+listening events, got %+v", states)
	}
	if states[0].(StateEvent).State != string(StateStarting) ||
		states[1].(StateEvent).State != string(StateListening) {
		t.Fatalf("unexpected state sequence: %+v", states)
	}
}

func TestStartLinksNote(t *testing.T) {
	h := newDictationHarness(t)
	noteID := "note-1"
	if err := h.notes.Create(&store.Note{ID: noteID, Title: "Existing", ContentJSON: "{}", PlainText: ""}); err != nil {
		t.Fatalf("create note: %v", err)
	}
	sessionID := h.startSession(t, noteID)

	trs, err := h.trRepo.ListByRecording(sessionID)
	if err != nil || len(trs) != 1 || trs[0].NoteID == nil || *trs[0].NoteID != noteID {
		t.Fatalf("transcript note link missing: %+v %v", trs, err)
	}
	rec, err := h.recRepo.Get(sessionID)
	if err != nil || rec.NoteID == nil || *rec.NoteID != noteID {
		t.Fatalf("recording note link missing: %+v %v", rec.NoteID, err)
	}
}

func TestStartConflictWhenAlreadyActive(t *testing.T) {
	h := newDictationHarness(t)
	h.startSession(t, "")
	if _, err := h.mgr.Start(StartInput{}); err == nil || ipcCode(t, err) != ipc.CodeConflict {
		t.Fatalf("expected E_CONFLICT, got %v", err)
	}
}

func TestStartNoProvider(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ainote.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer db.Close()
	recDir := t.TempDir()
	engine := &fakeEngine{}
	recSvc := recording.NewServiceWithEngine(
		store.NewRecordingRepository(db), nil, engine, func(string, any) {},
	)
	recSvc.SetRecordingsDir(recDir)
	pc := providerconfig.New(db)
	mgr, err := NewManager(ManagerConfig{
		Recordings:     store.NewRecordingRepository(db),
		Transcripts:    store.NewTranscriptRepository(db),
		Recording:      recSvc,
		ProviderCfg:    pc,
		AdapterFactory: func(string) (Transcriber, error) { return nil, nil },
		Emit:           func(string, any) {},
		Scheduler:      SchedulerConfig{Concurrency: 1},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if _, err := mgr.Start(StartInput{}); err == nil || ipcCode(t, err) != ipc.CodeNoProvider {
		t.Fatalf("expected E_NO_PROVIDER with no configured provider, got %v", err)
	}
}

func TestStopWhenIdleNotFound(t *testing.T) {
	h := newDictationHarness(t)
	if _, err := h.mgr.Stop(context.Background(), ""); err == nil || ipcCode(t, err) != ipc.CodeNotFound {
		t.Fatalf("expected E_NOT_FOUND, got %v", err)
	}
}

func TestStopWithMismatchedSessionNotFound(t *testing.T) {
	h := newDictationHarness(t)
	h.startSession(t, "")
	if _, err := h.mgr.Stop(context.Background(), "nope-session"); err == nil || ipcCode(t, err) != ipc.CodeNotFound {
		t.Fatalf("expected E_NOT_FOUND for mismatch, got %v", err)
	}
}

func TestStopFinalizesReady(t *testing.T) {
	h := newDictationHarness(t)
	sessionID := h.startSession(t, "")

	out, err := h.mgr.Stop(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if out.State != string(StateIdle) {
		t.Fatalf("expected idle final state, got %q", out.State)
	}
	rec, err := h.recRepo.Get(sessionID)
	if err != nil {
		t.Fatalf("get recording: %v", err)
	}
	if rec.Status != store.RecordingStatusReady {
		t.Fatalf("recording status = %q, want ready", rec.Status)
	}
	trs, err := h.trRepo.ListByRecording(sessionID)
	if err != nil || len(trs) != 1 || trs[0].Status != store.TranscriptStatusDone {
		t.Fatalf("expected done transcript, got %+v %v", trs, err)
	}
}

func TestCancelDiscardsAndPreservesAudio(t *testing.T) {
	h := newDictationHarness(t)
	sessionID := h.startSession(t, "")

	out, err := h.mgr.Cancel(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if !out.Cancelled || out.State != string(StateIdle) {
		t.Fatalf("expected cancelled idle, got %+v", out)
	}
	if _, err := os.Stat(recPath(t, h, sessionID)); err != nil {
		t.Fatalf("audio not preserved: %v", err)
	}
	trs, err := h.trRepo.ListByRecording(sessionID)
	if err != nil || len(trs) != 1 || trs[0].Status != store.TranscriptStatusCancelled {
		t.Fatalf("expected cancelled transcript, got %+v %v", trs, err)
	}
	rec, err := h.recRepo.Get(sessionID)
	if err != nil || rec.Status != store.RecordingStatusFailed {
		t.Fatalf("expected failed recording, got %+v %v", rec, err)
	}
	if rec.Error == nil || !strings.Contains(*rec.Error, "cancelled") {
		t.Fatalf("expected cancelled error, got %v", rec.Error)
	}
}

func TestCaptureErrorEmitsErrorAndPreservesAudio(t *testing.T) {
	h := newDictationHarness(t)
	h.engine.stopErr = errors.New("microphone read failed: device unplugged")
	sessionID := h.startSession(t, "")

	out, err := h.mgr.Stop(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if out.Error == "" {
		t.Fatalf("expected dictation error after capture failure")
	}
	if !out.AudioPreserved {
		t.Fatalf("expected audio preserved")
	}
	trs, _ := h.trRepo.ListByRecording(sessionID)
	if len(trs) != 1 || trs[0].Status != store.TranscriptStatusFailed {
		t.Fatalf("expected failed transcript, got %+v", trs)
	}
	rec, _ := h.recRepo.Get(sessionID)
	if rec.Status != store.RecordingStatusFailed {
		t.Fatalf("expected failed recording, got %q", rec.Status)
	}
}

func recPath(t *testing.T, h *dictationHarness, sessionID string) string {
	t.Helper()
	rec, err := h.recRepo.Get(sessionID)
	if err != nil {
		t.Fatalf("get recording: %v", err)
	}
	return rec.FilePath
}

func ipcCode(t *testing.T, err error) string {
	t.Helper()
	var ie *ipc.Error
	if !errors.As(err, &ie) {
		t.Fatalf("expected *ipc.Error, got %T: %v", err, err)
	}
	return ie.Code
}
