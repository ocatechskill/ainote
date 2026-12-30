package recording

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ainote/ainote/core/internal/audio"
	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/settings"
	"github.com/ainote/ainote/core/internal/store"
)

type fakeEngine struct {
	mu        sync.Mutex
	startErr  error
	stopErr   error
	active    string
	lastOpts  audio.StartOptions
	starts    int
	stops     int
	dataBytes int64
	writeFile bool
	stoppedAt time.Time
}

func newFakeEngine() *fakeEngine {
	return &fakeEngine{dataBytes: 640, writeFile: true}
}

func (f *fakeEngine) StartWithOptions(opts audio.StartOptions) (audio.StartResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	f.lastOpts = opts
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

// buildSummaryLocked creates the summary for the current session and (when
// writeFile is set) writes a valid canonical WAV to the session path.
func (f *fakeEngine) buildSummaryLocked() (audio.Summary, error) {
	opts := f.lastOpts
	summary := audio.Summary{
		SessionID:     f.active,
		Path:          opts.Path,
		Device:        "Fake Mic",
		SampleRate:    audio.SampleRate,
		Channels:      audio.Channels,
		BitsPerSample: audio.BitsPerSample,
		DataBytes:     f.dataBytes,
		DurationMs:    f.dataBytes * 1000 / audio.BytesPerSec,
		WAVValid:      f.writeFile,
		StartedAt:     time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC).Format(time.RFC3339Nano),
		EndedAt:       time.Date(2026, 12, 30, 10, 0, 1, 0, time.UTC).Format(time.RFC3339Nano),
	}
	if f.writeFile {
		if err := os.MkdirAll(filepath.Dir(opts.Path), 0o700); err != nil {
			return audio.Summary{}, err
		}
		if err := os.WriteFile(opts.Path, audio.BuildCanonicalWAV(make([]byte, f.dataBytes)), 0o600); err != nil {
			return audio.Summary{}, err
		}
	}
	return summary, nil
}

func (f *fakeEngine) Stop() (audio.Summary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.active == "" {
		return audio.Summary{}, audio.ErrNotRecording
	}
	f.stops++
	summary, err := f.buildSummaryLocked()
	if err != nil {
		return audio.Summary{}, err
	}
	f.active = ""
	return summary, f.stopErr
}

// finishAutoStop simulates the recorder finishing on its own (auto-stop or
// device removal) and returns the summary the OnDone callback would receive.
func (f *fakeEngine) finishAutoStop(t *testing.T) audio.Summary {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.active == "" {
		t.Fatal("fakeEngine.finishAutoStop: no active session")
	}
	summary, err := f.buildSummaryLocked()
	if err != nil {
		t.Fatalf("build summary: %v", err)
	}
	f.active = ""
	return summary
}

func (f *fakeEngine) ActiveSessionID() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active
}

func (f *fakeEngine) lastOptions() audio.StartOptions {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastOpts
}

type capturedEvent struct {
	name    string
	payload any
}

type harness struct {
	svc    *Service
	repo   *store.RecordingRepository
	db     *store.DB
	engine *fakeEngine
	dir    string

	mu     sync.Mutex
	events []capturedEvent
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "ainote.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	h := &harness{
		repo:   store.NewRecordingRepository(db),
		db:     db,
		engine: newFakeEngine(),
		dir:    t.TempDir(),
	}
	h.svc = NewServiceWithEngine(h.repo, settings.New(db), h.engine, func(event string, payload any) {
		h.mu.Lock()
		h.events = append(h.events, capturedEvent{name: event, payload: payload})
		h.mu.Unlock()
	})
	h.svc.dir = h.dir
	h.svc.now = func() time.Time { return time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC) }
	return h
}

func (h *harness) eventsNamed(name string) []any {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []any
	for _, e := range h.events {
		if e.name == name {
			out = append(out, e.payload)
		}
	}
	return out
}

func (h *harness) allEvents() []capturedEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]capturedEvent, len(h.events))
	copy(out, h.events)
	return out
}

func (h *harness) recordings(t *testing.T) []*store.Recording {
	t.Helper()
	rows, err := h.repo.List(100)
	if err != nil {
		t.Fatalf("list recordings: %v", err)
	}
	return rows
}

func wantIPCCode(t *testing.T, err error, code string) *ipc.Error {
	t.Helper()
	var ie *ipc.Error
	if !errors.As(err, &ie) {
		t.Fatalf("expected *ipc.Error, got %T: %v", err, err)
	}
	if ie.Code != code {
		t.Fatalf("ipc code = %q, want %q (%v)", ie.Code, code, err)
	}
	return ie
}

func TestStartStopCreatesAndFinalizesRecording(t *testing.T) {
	h := newHarness(t)

	out, err := h.svc.Start(StartInput{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if out.SessionID == "" || out.RecordingID != out.SessionID {
		t.Fatalf("unexpected ids: %+v", out)
	}
	wantPath := filepath.Join(h.dir, "2026", "12", out.RecordingID+".wav")
	if out.Path != wantPath {
		t.Fatalf("path = %q, want %q", out.Path, wantPath)
	}
	if out.Device != "Fake Mic" || out.SampleRate != audio.SampleRate || out.Channels != audio.Channels || out.MaxDurationMs != 0 {
		t.Fatalf("unexpected start output: %+v", out)
	}

	opts := h.engine.lastOptions()
	if opts.ID != out.RecordingID || opts.Path != wantPath || opts.DeviceID != "" || opts.MaxDuration != 0 {
		t.Fatalf("engine options = %+v", opts)
	}

	// Metadata row exists in "recording" state while capture is in progress.
	rec, err := h.repo.Get(out.RecordingID)
	if err != nil {
		t.Fatalf("get recording: %v", err)
	}
	if rec.Status != store.RecordingStatusRecording || rec.Kind != store.RecordingKindMic || rec.FilePath != wantPath ||
		rec.Mime != "audio/wav" || rec.Bytes != 0 || rec.DurationMs != 0 || rec.SampleRate != audio.SampleRate ||
		rec.Channels != audio.Channels || rec.CreatedAt == "" || rec.EndedAt != nil {
		t.Fatalf("recording row while active: %+v", rec)
	}
	if _, ok := h.svc.Active(); !ok {
		t.Fatal("Active() should report the in-progress recording")
	}

	// A second start while recording is rejected without touching the engine.
	if _, err := h.svc.Start(StartInput{}); err == nil {
		t.Fatal("second Start should fail")
	} else {
		wantIPCCode(t, err, ipc.CodeConflict)
	}
	if h.engine.starts != 1 {
		t.Fatalf("engine starts = %d, want 1", h.engine.starts)
	}

	// Level events are forwarded.
	h.svc.HandleLevel(audio.Level{SessionID: out.SessionID, RMS: 0.5, DurationMs: 100})
	levels := h.eventsNamed("audio.level")
	if len(levels) != 1 || levels[0].(audio.Level).RMS != 0.5 {
		t.Fatalf("level events = %+v", levels)
	}

	// Manual stop finalizes the WAV, updates the row, and emits done once.
	summary, err := h.svc.Stop()
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if summary.SessionID != out.RecordingID || summary.Path != wantPath || !summary.WAVValid || summary.DataBytes != 640 {
		t.Fatalf("summary = %+v", summary)
	}
	rec, err = h.repo.Get(out.RecordingID)
	if err != nil {
		t.Fatalf("get finalized recording: %v", err)
	}
	if rec.Status != store.RecordingStatusReady {
		t.Fatalf("status = %q, want ready", rec.Status)
	}
	if rec.Bytes != 44+640 {
		t.Fatalf("bytes = %d, want %d (file size)", rec.Bytes, 44+640)
	}
	if rec.DurationMs != 20 {
		t.Fatalf("durationMs = %d, want 20", rec.DurationMs)
	}
	if rec.EndedAt == nil || *rec.EndedAt != summary.EndedAt {
		t.Fatalf("endedAt = %v, want %q", rec.EndedAt, summary.EndedAt)
	}
	if rec.Error != nil {
		t.Fatalf("unexpected error on finalized row: %q", *rec.Error)
	}
	done := h.eventsNamed("audio.record.done")
	if len(done) != 1 || done[0].(audio.Summary).SessionID != out.RecordingID {
		t.Fatalf("done events = %+v", done)
	}
	if _, ok := h.svc.Active(); ok {
		t.Fatal("Active() should be empty after Stop")
	}

	// Stopping again reports "not recording" and does not emit extra events.
	if _, err := h.svc.Stop(); err == nil {
		t.Fatal("second Stop should fail")
	} else {
		wantIPCCode(t, err, ipc.CodeNotFound)
	}
	if got := len(h.eventsNamed("audio.record.done")); got != 1 {
		t.Fatalf("done events after second Stop = %d, want 1", got)
	}
	if got := h.recordings(t); len(got) != 1 {
		t.Fatalf("recordings = %d, want 1", len(got))
	}
}

func TestHandleDoneFinalizesOnceAndEmitsOnce(t *testing.T) {
	h := newHarness(t)
	out, err := h.svc.Start(StartInput{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	summary := h.engine.finishAutoStop(t)

	// Simulates the recorder OnDone callback for an auto-stopped session.
	h.svc.HandleDone(summary)
	h.svc.HandleDone(summary)

	if _, ok := h.svc.Active(); ok {
		t.Fatal("Active() should be cleared by HandleDone")
	}
	rec, err := h.repo.Get(out.RecordingID)
	if err != nil {
		t.Fatalf("get recording: %v", err)
	}
	if rec.Status != store.RecordingStatusReady || rec.Bytes != 44+640 || rec.DurationMs != 20 || rec.EndedAt == nil {
		t.Fatalf("finalized row = %+v", rec)
	}
	if got := len(h.eventsNamed("audio.record.done")); got != 1 {
		t.Fatalf("done events = %d, want 1", got)
	}

	// Stop after an auto-stop must not touch the row or emit extra events. The
	// fake engine reports "not recording" here (the real recorder returns the
	// cached summary instead); either way the service stays consistent.
	if _, err := h.svc.Stop(); err != nil {
		wantIPCCode(t, err, ipc.CodeNotFound)
	}
	if got := len(h.eventsNamed("audio.record.done")); got != 1 {
		t.Fatalf("done events after Stop = %d, want 1", got)
	}
	rec, _ = h.repo.Get(out.RecordingID)
	if rec.Status != store.RecordingStatusReady || rec.Bytes != 44+640 {
		t.Fatalf("row changed by Stop after callback finalize: %+v", rec)
	}
}

func TestStartFailureRemovesRowAndMapsErrors(t *testing.T) {
	h := newHarness(t)
	secret := "sk-testsecret1234567890"

	cases := []struct {
		name     string
		startErr error
		wantCode string
	}{
		{name: "permission", startErr: errors.New("open microphone: Access is denied. (0x80070005)"), wantCode: ipc.CodeMicPermission},
		{name: "already recording", startErr: audio.ErrAlreadyRecording, wantCode: ipc.CodeConflict},
		{name: "device missing", startErr: errors.New("open microphone: device not found " + secret), wantCode: ipc.CodeMicUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h.engine.startErr = tc.startErr
			_, err := h.svc.Start(StartInput{})
			if err == nil {
				t.Fatal("expected Start error")
			}
			ie := wantIPCCode(t, err, tc.wantCode)
			if strings.Contains(ie.Message, secret) {
				t.Fatalf("secret leaked into error message: %q", ie.Message)
			}
			if got := h.recordings(t); len(got) != 0 {
				t.Fatalf("failed start left %d metadata row(s)", len(got))
			}
			if _, ok := h.svc.Active(); ok {
				t.Fatal("failed start left an active recording")
			}
			if got := len(h.eventsNamed("audio.record.done")); got != 0 {
				t.Fatalf("failed start emitted %d done events", got)
			}
		})
	}

	// The busy flag is released, so a later start succeeds.
	h.engine.startErr = nil
	out, err := h.svc.Start(StartInput{})
	if err != nil {
		t.Fatalf("Start after failures: %v", err)
	}
	if _, err := h.svc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got := h.recordings(t); len(got) != 1 || got[0].ID != out.RecordingID {
		t.Fatalf("recordings after successful start = %+v", got)
	}
}

func TestStartValidationAndDevicePreference(t *testing.T) {
	h := newHarness(t)

	neg, small, big := int64(-1), int64(100), int64(3_600_001)
	for _, in := range []StartInput{{MaxDurationMs: &neg}, {MaxDurationMs: &small}, {MaxDurationMs: &big}} {
		ms := *in.MaxDurationMs
		_, err := h.svc.Start(in)
		if err == nil {
			t.Fatalf("maxDurationMs=%d should be rejected", ms)
		}
		wantIPCCode(t, err, ipc.CodeBadRequest)
	}
	if h.engine.starts != 0 {
		t.Fatalf("engine starts = %d, want 0 for invalid input", h.engine.starts)
	}

	// Preferred device from settings is used when the request omits deviceId.
	if err := settings.New(h.db).Set(SettingDeviceID, "dev-pref"); err != nil {
		t.Fatalf("set preference: %v", err)
	}
	ms := int64(60_000)
	out, err := h.svc.Start(StartInput{MaxDurationMs: &ms})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if opts := h.engine.lastOptions(); opts.DeviceID != "dev-pref" || opts.MaxDuration != time.Minute {
		t.Fatalf("engine options = %+v", opts)
	}
	if out.MaxDurationMs != 60_000 {
		t.Fatalf("MaxDurationMs = %d", out.MaxDurationMs)
	}
	if _, err := h.svc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// An explicit deviceId overrides the preference.
	out, err = h.svc.Start(StartInput{DeviceID: "dev-explicit"})
	if err != nil {
		t.Fatalf("Start explicit device: %v", err)
	}
	if opts := h.engine.lastOptions(); opts.DeviceID != "dev-explicit" || opts.MaxDuration != 0 {
		t.Fatalf("engine options = %+v", opts)
	}
	if _, err := h.svc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestStopErrorMarksFailedAndPreservesAudio(t *testing.T) {
	h := newHarness(t)
	out, err := h.svc.Start(StartInput{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	secret := "sk-testsecret1234567890"
	h.engine.stopErr = errors.New("microphone read failed: device lost " + secret)

	_, err = h.svc.Stop()
	if err == nil {
		t.Fatal("expected Stop error")
	}
	ie := wantIPCCode(t, err, ipc.CodeMicUnavailable)
	details, ok := ie.Details.(map[string]any)
	if !ok {
		t.Fatalf("details type = %T", ie.Details)
	}
	summary, ok := details["summary"].(audio.Summary)
	if !ok || !summary.WAVValid || summary.DataBytes != 640 {
		t.Fatalf("details summary = %+v", details["summary"])
	}
	reason, _ := details["reason"].(string)
	if strings.Contains(reason, secret) || strings.Contains(ie.Message, secret) {
		t.Fatalf("secret leaked in stop error: %q / %q", ie.Message, reason)
	}

	rec, err := h.repo.Get(out.RecordingID)
	if err != nil {
		t.Fatalf("get recording: %v", err)
	}
	if rec.Status != store.RecordingStatusFailed {
		t.Fatalf("status = %q, want failed", rec.Status)
	}
	if rec.Error == nil || !strings.Contains(*rec.Error, "device lost") || strings.Contains(*rec.Error, secret) {
		t.Fatalf("error column = %v", rec.Error)
	}
	if rec.Bytes != 44+640 || rec.EndedAt == nil {
		t.Fatalf("partial audio was not recorded on the row: %+v", rec)
	}
	if _, statErr := os.Stat(rec.FilePath); statErr != nil {
		t.Fatalf("partial WAV was not preserved: %v", statErr)
	}

	// The recorder also invokes OnError after OnDone for the same session.
	h.svc.HandleError(summary, "microphone read failed: device lost "+secret)
	errs := h.eventsNamed("audio.record.error")
	if len(errs) != 1 {
		t.Fatalf("error events = %d, want 1", len(errs))
	}
	payload := errs[0].(map[string]any)
	if msg, _ := payload["message"].(string); strings.Contains(msg, secret) || !strings.Contains(msg, "device lost") {
		t.Fatalf("error event message = %q", payload["message"])
	}
	if _, ok := payload["summary"].(audio.Summary); !ok {
		t.Fatalf("error event summary missing: %+v", payload)
	}
	if got := len(h.eventsNamed("audio.record.done")); got != 1 {
		t.Fatalf("done events = %d, want 1", got)
	}
}

func TestHandleDoneInvalidWAVMarksFailed(t *testing.T) {
	h := newHarness(t)
	out, err := h.svc.Start(StartInput{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	summary := audio.Summary{
		SessionID: out.RecordingID,
		Path:      out.Path,
		DataBytes: 0,
		WAVValid:  false,
		WAVError:  "unexpected WAV header",
		EndedAt:   "2026-12-30T10:00:05Z",
	}
	h.svc.HandleDone(summary)

	rec, err := h.repo.Get(out.RecordingID)
	if err != nil {
		t.Fatalf("get recording: %v", err)
	}
	if rec.Status != store.RecordingStatusFailed {
		t.Fatalf("status = %q, want failed", rec.Status)
	}
	if rec.Error == nil || !strings.Contains(*rec.Error, "unexpected WAV header") {
		t.Fatalf("error = %v", rec.Error)
	}
	if rec.EndedAt == nil || *rec.EndedAt != summary.EndedAt {
		t.Fatalf("endedAt = %v", rec.EndedAt)
	}
	if _, ok := h.svc.Active(); ok {
		t.Fatal("Active() should be cleared")
	}
}

func TestFinalizeDoesNotOverwriteTranscriptionStatus(t *testing.T) {
	h := newHarness(t)
	out, err := h.svc.Start(StartInput{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// The dictation pipeline moves the row to transcribing as soon as audio stops,
	// before capture finalization completes.
	if err := h.repo.SetTranscriptionInfo(out.RecordingID, "groq", "whisper-large-v3-turbo", "en"); err != nil {
		t.Fatalf("SetTranscriptionInfo: %v", err)
	}
	summary := h.engine.finishAutoStop(t)
	h.svc.HandleDone(summary)

	rec, err := h.repo.Get(out.RecordingID)
	if err != nil {
		t.Fatalf("get recording: %v", err)
	}
	if rec.Status != store.RecordingStatusTranscribing {
		t.Fatalf("status = %q, want transcribing (capture finalize must not clobber it)", rec.Status)
	}
	if rec.Bytes != 44+640 || rec.DurationMs != 20 || rec.EndedAt == nil {
		t.Fatalf("capture fields were not finalized: %+v", rec)
	}
	if rec.ProviderID == nil || *rec.ProviderID != "groq" || rec.ModelID == nil || *rec.ModelID != "whisper-large-v3-turbo" || rec.Language == nil || *rec.Language != "en" {
		t.Fatalf("transcription info lost: %+v", rec)
	}

	// Unfinished list includes it until the pipeline marks it ready.
	unfinished, err := h.repo.ListUnfinished()
	if err != nil || len(unfinished) != 1 || unfinished[0].ID != out.RecordingID {
		t.Fatalf("ListUnfinished = %+v, %v", unfinished, err)
	}
	if err := h.repo.SetStatus(out.RecordingID, store.RecordingStatusReady); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}
	unfinished, _ = h.repo.ListUnfinished()
	if len(unfinished) != 0 {
		t.Fatalf("ListUnfinished after ready = %+v", unfinished)
	}
}

func TestRecordingRepositoryLifecycle(t *testing.T) {
	h := newHarness(t)

	rec := &store.Recording{ID: "rec-1", FilePath: filepath.Join(h.dir, "rec-1.wav")}
	if err := h.repo.Create(rec); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if rec.Kind != store.RecordingKindMic || rec.Status != store.RecordingStatusRecording || rec.Mime != "audio/wav" || rec.CreatedAt == "" {
		t.Fatalf("Create defaults: %+v", rec)
	}
	if _, err := h.repo.Get("missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get missing = %v", err)
	}

	// Finalize only changes the status while it is still "recording".
	if err := h.repo.Finalize("rec-1", 1000, 500, "", store.RecordingStatusFailed, "capture glitch"); err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	got, _ := h.repo.Get("rec-1")
	if got.Status != store.RecordingStatusFailed || got.Bytes != 1000 || got.DurationMs != 500 || got.EndedAt == nil || got.Error == nil || *got.Error != "capture glitch" {
		t.Fatalf("after Finalize: %+v", got)
	}
	// A second finalize (e.g. from Stop after the callback) leaves status/error
	// alone but can fill fields that were still zero.
	if err := h.repo.Finalize("rec-1", 0, 0, "", store.RecordingStatusReady, ""); err != nil {
		t.Fatalf("Finalize 2: %v", err)
	}
	got, _ = h.repo.Get("rec-1")
	if got.Status != store.RecordingStatusFailed || got.Bytes != 1000 || got.DurationMs != 500 || got.Error == nil {
		t.Fatalf("second Finalize clobbered fields: %+v", got)
	}
	if err := h.repo.Finalize("rec-1", 0, 0, "", "bogus", ""); err == nil {
		t.Fatal("Finalize with invalid status should fail")
	}

	if err := h.repo.SetStatus("rec-1", "bogus"); err == nil {
		t.Fatal("SetStatus with invalid status should fail")
	}
	if err := h.repo.SetStatus("rec-1", store.RecordingStatusReady); err != nil {
		t.Fatalf("SetStatus ready: %v", err)
	}
	got, _ = h.repo.Get("rec-1")
	if got.Status != store.RecordingStatusReady || got.Error != nil {
		t.Fatalf("SetStatus ready did not clear error: %+v", got)
	}

	noteID := "note-1"
	if err := h.repo.SetNoteID("rec-1", &noteID); err != nil {
		t.Fatalf("SetNoteID: %v", err)
	}
	if err := h.repo.SetNoteID("rec-1", nil); err != nil {
		t.Fatalf("SetNoteID nil: %v", err)
	}
	got, _ = h.repo.Get("rec-1")
	if got.NoteID != nil {
		t.Fatalf("NoteID = %v, want nil", got.NoteID)
	}

	// MarkFailed keeps existing ended_at and records the error.
	if err := h.repo.MarkFailed("rec-1", "", "late failure"); err != nil {
		t.Fatalf("MarkFailed: %v", err)
	}
	got, _ = h.repo.Get("rec-1")
	if got.Status != store.RecordingStatusFailed || got.Error == nil || *got.Error != "late failure" || got.EndedAt == nil {
		t.Fatalf("after MarkFailed: %+v", got)
	}

	// List orders newest first and honours the limit.
	second := &store.Recording{ID: "rec-2", FilePath: filepath.Join(h.dir, "rec-2.wav"), CreatedAt: "2999-01-01T00:00:00Z"}
	if err := h.repo.Create(second); err != nil {
		t.Fatalf("Create second: %v", err)
	}
	list, err := h.repo.List(1)
	if err != nil || len(list) != 1 || list[0].ID != "rec-2" {
		t.Fatalf("List limit 1 = %+v, %v", list, err)
	}
	list, _ = h.repo.List(0)
	if len(list) != 2 {
		t.Fatalf("List default = %d items", len(list))
	}

	if err := h.repo.Delete("rec-2"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := h.repo.Delete("rec-2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second Delete = %v", err)
	}
	if !store.ValidRecordingStatus(store.RecordingStatusReady) || store.ValidRecordingStatus("nope") {
		t.Fatal("ValidRecordingStatus misbehaves")
	}
}

func TestHandlers(t *testing.T) {
	h := newHarness(t)
	router := ipc.NewRouter()
	h.svc.RegisterHandlers(router)

	dispatch := func(method, params string) ipc.Response {
		return router.Dispatch(context.Background(), ipc.Request{V: ipc.Version, ID: "1", Method: method, Params: json.RawMessage(params)})
	}
	decode := func(t *testing.T, resp ipc.Response, dst any) {
		t.Helper()
		raw, err := json.Marshal(resp.Result)
		if err != nil {
			t.Fatalf("marshal result: %v", err)
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatalf("decode result %s: %v", raw, err)
		}
	}

	// audio.record.start with explicit device and auto-stop.
	resp := dispatch("audio.record.start", `{"maxDurationMs":60000,"deviceId":"dev-2"}`)
	if !resp.OK {
		t.Fatalf("audio.record.start failed: %+v", resp.Error)
	}
	var started StartOutput
	decode(t, resp, &started)
	if started.RecordingID == "" || started.SessionID != started.RecordingID || started.MaxDurationMs != 60000 || started.Device != "Fake Mic" {
		t.Fatalf("start output = %+v", started)
	}
	if opts := h.engine.lastOptions(); opts.DeviceID != "dev-2" || opts.MaxDuration != 60*time.Second {
		t.Fatalf("engine options = %+v", opts)
	}

	// audio.record.status reports the active recording.
	resp = dispatch("audio.record.status", `{}`)
	if !resp.OK {
		t.Fatalf("audio.record.status failed: %+v", resp.Error)
	}
	var statusOut struct {
		Recording *ActiveRecording `json:"recording"`
	}
	decode(t, resp, &statusOut)
	if statusOut.Recording == nil || statusOut.Recording.ID != started.RecordingID || statusOut.Recording.MaxDurationMs != 60000 {
		t.Fatalf("status output = %+v", statusOut.Recording)
	}

	// Double start -> E_CONFLICT.
	if r := dispatch("audio.record.start", `{}`); r.OK || r.Error == nil || r.Error.Code != ipc.CodeConflict {
		t.Fatalf("second start = %+v", r)
	}

	// recordings.get returns the metadata row.
	resp = dispatch("recordings.get", `{"recordingId":"`+started.RecordingID+`"}`)
	if !resp.OK {
		t.Fatalf("recordings.get failed: %+v", resp.Error)
	}
	var getOut struct {
		Recording *store.Recording `json:"recording"`
	}
	decode(t, resp, &getOut)
	if getOut.Recording == nil || getOut.Recording.ID != started.RecordingID || getOut.Recording.Status != store.RecordingStatusRecording {
		t.Fatalf("recordings.get output = %+v", getOut.Recording)
	}

	// audio.record.stop returns the summary and clears active state.
	resp = dispatch("audio.record.stop", ``)
	if !resp.OK {
		t.Fatalf("audio.record.stop failed: %+v", resp.Error)
	}
	var summary audio.Summary
	decode(t, resp, &summary)
	if summary.SessionID != started.RecordingID || !summary.WAVValid || summary.DataBytes != 640 {
		t.Fatalf("stop summary = %+v", summary)
	}
	resp = dispatch("audio.record.status", ``)
	decode(t, resp, &statusOut)
	if statusOut.Recording != nil {
		t.Fatalf("status after stop = %+v, want nil", statusOut.Recording)
	}

	// recordings.list returns the finalized row; GET reflects ready status.
	resp = dispatch("recordings.list", `{"limit":10}`)
	if !resp.OK {
		t.Fatalf("recordings.list failed: %+v", resp.Error)
	}
	var listOut struct {
		Recordings []*store.Recording `json:"recordings"`
	}
	decode(t, resp, &listOut)
	if len(listOut.Recordings) != 1 || listOut.Recordings[0].ID != started.RecordingID || listOut.Recordings[0].Status != store.RecordingStatusReady || listOut.Recordings[0].Bytes != 44+640 {
		t.Fatalf("recordings.list output = %+v", listOut.Recordings)
	}

	// Error paths.
	if r := dispatch("audio.record.stop", ``); r.OK || r.Error == nil || r.Error.Code != ipc.CodeNotFound {
		t.Fatalf("stop with no recording = %+v", r)
	}
	if r := dispatch("recordings.get", `{"recordingId":"missing"}`); r.OK || r.Error == nil || r.Error.Code != ipc.CodeNotFound {
		t.Fatalf("get missing = %+v", r)
	}
	if r := dispatch("recordings.get", `{"recordingId":""}`); r.OK || r.Error == nil || r.Error.Code != ipc.CodeBadRequest {
		t.Fatalf("get empty id = %+v", r)
	}
	for _, method := range []string{"audio.record.start", "recordings.get", "recordings.list"} {
		if r := dispatch(method, `{bad`); r.OK || r.Error == nil || r.Error.Code != ipc.CodeBadRequest {
			t.Fatalf("%s bad json = %+v", method, r)
		}
	}
}

func TestPCMTapAndEndHook(t *testing.T) {
	h := newHarness(t)

	var pcmCalls []struct {
		sessionID string
		bytes     int
	}
	var endCalls []struct {
		sessionID string
		duration  int64
		err       string
	}

	h.svc.SetPCMTap(func(sessionID string, pcm []byte) {
		pcmCalls = append(pcmCalls, struct {
			sessionID string
			bytes     int
		}{sessionID, len(pcm)})
	})
	h.svc.SetEndHook(func(info EndInfo) {
		endCalls = append(endCalls, struct {
			sessionID string
			duration  int64
			err       string
		}{info.Summary.SessionID, info.Summary.DurationMs, info.Error})
	})

	out, err := h.svc.Start(StartInput{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// PCM for the active session is forwarded; PCM for a different session is dropped.
	h.svc.HandlePCM(out.SessionID, make([]byte, 640))
	h.svc.HandlePCM("other-session", make([]byte, 640))
	if len(pcmCalls) != 1 || pcmCalls[0].sessionID != out.SessionID || pcmCalls[0].bytes != 640 {
		t.Fatalf("pcm calls = %+v", pcmCalls)
	}

	// Manual stop: end hook fires exactly once after the row is finalized.
	if _, err := h.svc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if len(endCalls) != 1 || endCalls[0].sessionID != out.SessionID || endCalls[0].duration != 20 {
		t.Fatalf("end calls = %+v", endCalls)
	}
	if len(endCalls[0].err) > 0 {
		t.Fatalf("unexpected end error: %q", endCalls[0].err)
	}

	// Re-stops are ignored: end hook fires only once.
	if _, err := h.svc.Stop(); err == nil {
		t.Fatal("expected Stop to fail after finalize")
	}
	if len(endCalls) != 1 {
		t.Fatalf("end calls after second stop = %d, want 1", len(endCalls))
	}
}

func TestStartInputIDAndNoteID(t *testing.T) {
	h := newHarness(t)

	noteID := "note-dictation"
	out, err := h.svc.Start(StartInput{
		ID:     "dict-rec-1",
		NoteID: &noteID,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if out.RecordingID != "dict-rec-1" || out.SessionID != "dict-rec-1" {
		t.Fatalf("expected chosen id, got %+v", out)
	}
	rec, err := h.repo.Get(out.RecordingID)
	if err != nil {
		t.Fatalf("get recording: %v", err)
	}
	if rec.NoteID == nil || *rec.NoteID != noteID {
		t.Fatalf("note id not persisted: %+v", rec.NoteID)
	}
	if _, err := h.svc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	rec, _ = h.repo.Get(out.RecordingID)
	if rec.NoteID == nil || *rec.NoteID != noteID {
		t.Fatalf("note id lost on finalize: %+v", rec.NoteID)
	}
}
