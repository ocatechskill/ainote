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
	"github.com/ainote/ainote/core/internal/recording"
	"github.com/ainote/ainote/core/internal/store"
	"github.com/ainote/ainote/core/internal/stt"
)

type recoveryHarness struct {
	db          *store.DB
	mgr         *Manager
	rec         *Recovery
	recRepo     *store.RecordingRepository
	trRepo      *store.TranscriptRepository
	notes       *store.NoteRepository
	transcriber *fakeTranscriber
	dir         string
	emu         sync.Mutex
	found       int
}

func newRecoveryHarness(t *testing.T) *recoveryHarness {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "ainote.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	dir := t.TempDir()
	engine := &fakeEngine{wavBytes: 640}
	recSvc := recording.NewServiceWithEngine(
		store.NewRecordingRepository(db), nil, engine, func(string, any) {},
	)
	recSvc.SetRecordingsDir(dir)

	pc := newProviderCfg(t)
	tr := &fakeTranscriber{results: map[int]stt.Result{}, errs: map[int]error{}}

	mgr, err := NewManager(ManagerConfig{
		Recordings:      store.NewRecordingRepository(db),
		Transcripts:     store.NewTranscriptRepository(db),
		Notes:           store.NewNoteRepository(db),
		Recording:       recSvc,
		ProviderCfg:     pc,
		AdapterFactory:  func(string) (Transcriber, error) { return tr, nil },
		Emit:            func(string, any) {},
		Scheduler:       SchedulerConfig{Concurrency: 1},
		FinalizeTimeout: 10 * time.Second,
		Now:             func() time.Time { return time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	rec := NewRecovery(mgr)

	h := &recoveryHarness{
		db:          db,
		mgr:         mgr,
		rec:         rec,
		recRepo:     store.NewRecordingRepository(db),
		trRepo:      store.NewTranscriptRepository(db),
		notes:       store.NewNoteRepository(db),
		transcriber: tr,
		dir:         dir,
	}
	mgr.emit = h.recordFound
	return h
}

func (h *recoveryHarness) recordFound(event string, payload any) {
	if event == EventRecoveryFound {
		h.emu.Lock()
		h.found++
		h.emu.Unlock()
	}
}

func (h *recoveryHarness) makeWAV(t *testing.T, name string, dataBytes int64) string {
	t.Helper()
	path := filepath.Join(h.dir, name)
	data := make([]byte, dataBytes)
	wav := audio.BuildCanonicalWAV(data)
	if err := os.WriteFile(path, wav, 0o600); err != nil {
		t.Fatalf("write wav: %v", err)
	}
	return path
}

func (h *recoveryHarness) insertRecording(t *testing.T, id, status, path string, noteID *string) *store.Recording {
	t.Helper()
	rec := &store.Recording{ID: id, NoteID: noteID, Kind: store.RecordingKindMic, FilePath: path,
		Mime: "audio/wav", Status: status, CreatedAt: time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)}
	if err := h.recRepo.Create(rec); err != nil {
		t.Fatalf("create recording: %v", err)
	}
	return rec
}

func TestRecoveryScanListsUnfinished(t *testing.T) {
	h := newRecoveryHarness(t)
	path := h.makeWAV(t, "unfinished.wav", 640)
	h.insertRecording(t, "rec-1", store.RecordingStatusRecording, path, nil)
	path2 := h.makeWAV(t, "transcribing.wav", 1280)
	h.insertRecording(t, "rec-2", store.RecordingStatusTranscribing, path2, nil)
	// A finished recording should not appear.
	h.insertRecording(t, "rec-3", store.RecordingStatusReady, h.makeWAV(t, "ready.wav", 100), nil)

	items, err := h.rec.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 unfinished items, got %d: %+v", len(items), items)
	}
	ids := map[string]bool{}
	for _, it := range items {
		ids[it.RecordingID] = true
		if !it.Valid || !it.CanRecover {
			t.Fatalf("expected item valid and recoverable, got %+v", it)
		}
	}
	if !ids["rec-1"] || !ids["rec-2"] {
		t.Fatalf("unexpected items: %+v", items)
	}
}

func TestRecoveryScanSkipsMissingWAV(t *testing.T) {
	h := newRecoveryHarness(t)
	h.insertRecording(t, "rec-missing", store.RecordingStatusRecording, filepath.Join(h.dir, "missing.wav"), nil)

	items, err := h.rec.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 item even with missing WAV, got %d", len(items))
	}
	if items[0].Valid || items[0].CanRecover {
		t.Fatalf("expected invalid item for missing WAV, got %+v", items[0])
	}
}

func TestRecoveryRecoverCreatesNewNote(t *testing.T) {
	h := newRecoveryHarness(t)
	path := h.makeWAV(t, "recover.wav", 2200) // ~275 ms
	h.insertRecording(t, "rec-rec", store.RecordingStatusRecording, path, nil)

	out, err := h.rec.Resolve(context.Background(), RecoveryResolveInput{
		RecordingID: "rec-rec",
		Action:      RecoveryActionRecover,
	})
	if err != nil {
		t.Fatalf("Resolve recover: %v", err)
	}
	if !out.Recovered || out.NoteID == "" || !out.CreatedNote {
		t.Fatalf("unexpected recover output: %+v", out)
	}
	if out.Text == "" {
		t.Fatalf("expected transcribed text")
	}
	// Transcript + segment persisted.
	trs, err := h.trRepo.ListByRecording("rec-rec")
	if err != nil || len(trs) != 1 || trs[0].Status != store.TranscriptStatusDone {
		t.Fatalf("expected done transcript, got %+v %v", trs, err)
	}
	segs, err := h.trRepo.ListSegments(trs[0].ID)
	if err != nil || len(segs) == 0 {
		t.Fatalf("expected segments, got %d %v", len(segs), err)
	}
	// Recording ready.
	rec, err := h.recRepo.Get("rec-rec")
	if err != nil || rec.Status != store.RecordingStatusReady {
		t.Fatalf("expected ready recording, got %+v %v", rec, err)
	}
	// Note created with recovered text.
	note, err := h.notes.Get(out.NoteID)
	if err != nil || note.Title == "" || !strings.Contains(note.PlainText, "Recovered recording") {
		t.Fatalf("expected recovered note, got %+v %v", note, err)
	}
}

func TestRecoveryRecoverAppendsToExistingNote(t *testing.T) {
	h := newRecoveryHarness(t)
	path := h.makeWAV(t, "append.wav", 2200)
	existing := &store.Note{Title: "Existing", PlainText: "prior content"}
	if err := h.notes.Create(existing); err != nil {
		t.Fatalf("create note: %v", err)
	}
	h.insertRecording(t, "rec-append", store.RecordingStatusRecording, path, &existing.ID)

	out, err := h.rec.Resolve(context.Background(), RecoveryResolveInput{
		RecordingID: "rec-append",
		Action:      RecoveryActionRecover,
		NoteID:      &existing.ID,
	})
	if err != nil {
		t.Fatalf("Resolve recover: %v", err)
	}
	if out.NoteID != existing.ID || out.CreatedNote {
		t.Fatalf("expected append to existing note, got %+v", out)
	}
	note, err := h.notes.Get(existing.ID)
	if err != nil {
		t.Fatalf("get note: %v", err)
	}
	if !strings.Contains(note.PlainText, "prior content") || !strings.Contains(note.PlainText, "Recovered recording") {
		t.Fatalf("note should contain both prior and recovered text: %q", note.PlainText)
	}
	// Transcript linked to the existing note.
	trs, err := h.trRepo.ListByRecording("rec-append")
	if err != nil || len(trs) != 1 || trs[0].NoteID == nil || *trs[0].NoteID != existing.ID {
		t.Fatalf("transcript note link: %+v %v", trs, err)
	}
}

func TestRecoveryDiscardDeletesEverything(t *testing.T) {
	h := newRecoveryHarness(t)
	path := h.makeWAV(t, "discard.wav", 640)
	h.insertRecording(t, "rec-discard", store.RecordingStatusTranscribing, path, nil)

	out, err := h.rec.Resolve(context.Background(), RecoveryResolveInput{
		RecordingID: "rec-discard",
		Action:      RecoveryActionDiscard,
	})
	if err != nil {
		t.Fatalf("Resolve discard: %v", err)
	}
	if !out.Discarded {
		t.Fatalf("expected discarded=true, got %+v", out)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("audio file should be deleted, stat=%v", err)
	}
	if _, err := h.recRepo.Get("rec-discard"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("recording row should be deleted")
	}
	if _, err := h.trRepo.ListByRecording("rec-discard"); err != nil {
		t.Fatalf("list transcripts: %v", err)
	}
}

func TestRecoveryProviderFailureKeepsRecordingRecoverable(t *testing.T) {
	h := newRecoveryHarness(t)
	path := h.makeWAV(t, "fail.wav", 640)
	h.insertRecording(t, "rec-fail", store.RecordingStatusRecording, path, nil)
	// Make the transcriber fail permanently.
	h.transcriber.errs[0] = errors.New("provider auth failed")

	_, err := h.rec.Resolve(context.Background(), RecoveryResolveInput{
		RecordingID: "rec-fail",
		Action:      RecoveryActionRecover,
	})
	if err == nil {
		t.Fatal("expected provider failure error")
	}
	// Recording must still be unfinished/recoverable, not marked ready/failed permanently.
	rec, err := h.recRepo.Get("rec-fail")
	if err != nil || rec.Status != store.RecordingStatusRecording {
		t.Fatalf("recording should remain recording status, got %+v %v", rec, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("audio should be preserved after failed recovery: %v", err)
	}
}

func TestRecoveryResolveInvalidInput(t *testing.T) {
	h := newRecoveryHarness(t)
	if _, err := h.rec.Resolve(context.Background(), RecoveryResolveInput{Action: RecoveryActionRecover}); err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
		t.Fatalf("expected E_BAD_REQUEST for missing recordingId, got %v", err)
	}
	if _, err := h.rec.Resolve(context.Background(), RecoveryResolveInput{RecordingID: "x", Action: "bogus"}); err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
		t.Fatalf("expected E_BAD_REQUEST for bad action, got %v", err)
	}
	if _, err := h.rec.Resolve(context.Background(), RecoveryResolveInput{RecordingID: "missing", Action: RecoveryActionRecover}); err == nil || ipcCode(t, err) != ipc.CodeNotFound {
		t.Fatalf("expected E_NOT_FOUND for unknown recording, got %v", err)
	}
}
