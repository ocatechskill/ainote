package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func newStoreDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "ainote.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func makeRecording(t *testing.T, db *DB, status string) *Recording {
	t.Helper()
	r := &Recording{ID: "rec-" + t.Name(), Kind: RecordingKindMic, Status: status}
	if err := NewRecordingRepository(db).Create(r); err != nil {
		t.Fatalf("create recording: %v", err)
	}
	return r
}

func TestTranscriptCRUD(t *testing.T) {
	db := newStoreDB(t)
	repo := NewTranscriptRepository(db)
	rec := makeRecording(t, db, RecordingStatusRecording)

	tr := &Transcript{
		ID:          "tr-1",
		RecordingID: rec.ID,
		NoteID:      strPtr("note-1"),
		ProviderID:  strPtr("groq"),
		ModelID:     strPtr("whisper-large-v3"),
		Language:    strPtr("en"),
		Status:      TranscriptStatusRunning,
	}
	if err := repo.Create(tr); err != nil {
		t.Fatalf("create: %v", err)
	}
	if tr.CreatedAt == "" {
		t.Fatal("expected created_at to be filled")
	}

	got, err := repo.Get(tr.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ProviderID == nil || *got.ProviderID != "groq" {
		t.Fatalf("provider id mismatch: %+v", got)
	}
	if got.NoteID == nil || *got.NoteID != "note-1" {
		t.Fatalf("note id mismatch: %+v", got)
	}

	transcripts, err := repo.ListByRecording(rec.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(transcripts) != 1 {
		t.Fatalf("expected 1 transcript, got %d", len(transcripts))
	}

	if err := repo.SetStatus(tr.ID, TranscriptStatusDone); err != nil {
		t.Fatalf("set status: %v", err)
	}
	got, err = repo.Get(tr.ID)
	if err != nil || got.Status != TranscriptStatusDone {
		t.Fatalf("status not updated: %+v err=%v", got, err)
	}

	if err := repo.SetStatus("nope", TranscriptStatusDone); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestTranscriptAppendSegmentsOrdering(t *testing.T) {
	db := newStoreDB(t)
	repo := NewTranscriptRepository(db)
	rec := makeRecording(t, db, RecordingStatusRecording)

	tr := &Transcript{ID: "tr-seq", RecordingID: rec.ID, Status: TranscriptStatusRunning}
	if err := repo.Create(tr); err != nil {
		t.Fatalf("create: %v", err)
	}

	segA := &TranscriptSegment{TranscriptID: tr.ID, StartMs: 0, EndMs: 1000, Text: "hello", IsFinal: true, Source: SegmentSourceChunked}
	segB := &TranscriptSegment{TranscriptID: tr.ID, StartMs: 1000, EndMs: 2000, Text: "world", IsFinal: true, Source: SegmentSourceChunked}
	if err := repo.AppendSegment(segA); err != nil {
		t.Fatalf("append A: %v", err)
	}
	if err := repo.AppendSegment(segB); err != nil {
		t.Fatalf("append B: %v", err)
	}

	segs, err := repo.ListSegments(tr.ID)
	if err != nil {
		t.Fatalf("list segments: %v", err)
	}
	if len(segs) != 2 {
		t.Fatalf("expected 2 segments, got %d", len(segs))
	}
	if segs[0].Seq != 0 || segs[1].Seq != 1 {
		t.Fatalf("unexpected seqs: %+v", segs)
	}
	if segs[0].Text != "hello" || segs[1].Text != "world" {
		t.Fatalf("unexpected texts: %+v", segs)
	}

	// Source defaults to batch when empty.
	segC := &TranscriptSegment{TranscriptID: tr.ID, StartMs: 2000, EndMs: 3000, Text: "!"}
	if err := repo.AppendSegment(segC); err != nil {
		t.Fatalf("append C: %v", err)
	}
	if segC.Source != SegmentSourceBatch {
		t.Fatalf("default source = %q, want %q", segC.Source, SegmentSourceBatch)
	}

	if err := repo.AppendSegment(&TranscriptSegment{TranscriptID: tr.ID, Source: "bogus"}); err == nil {
		t.Fatal("expected error for invalid source")
	}
}

func TestTranscriptDeleteByRecording(t *testing.T) {
	db := newStoreDB(t)
	repo := NewTranscriptRepository(db)
	rec := makeRecording(t, db, RecordingStatusRecording)

	tr := &Transcript{ID: "tr-del", RecordingID: rec.ID, Status: TranscriptStatusRunning}
	if err := repo.Create(tr); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := repo.AppendSegment(&TranscriptSegment{TranscriptID: tr.ID, StartMs: 0, EndMs: 100, Text: "hi"}); err != nil {
		t.Fatalf("append: %v", err)
	}

	if err := repo.DeleteByRecording(rec.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := repo.Get(tr.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
	segs, err := repo.ListSegments(tr.ID)
	if err != nil {
		t.Fatalf("list segments: %v", err)
	}
	if len(segs) != 0 {
		t.Fatalf("expected no segments after delete, got %d", len(segs))
	}
}

func strPtr(s string) *string { return &s }

var _ = os.Remove
