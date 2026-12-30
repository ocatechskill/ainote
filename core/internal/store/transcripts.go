package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Transcript statuses (see migration 0006).
const (
	TranscriptStatusPending   = "pending"
	TranscriptStatusRunning   = "running"
	TranscriptStatusDone      = "done"
	TranscriptStatusFailed    = "failed"
	TranscriptStatusCancelled = "cancelled"
)

// Transcript segment sources.
const (
	SegmentSourceChunked   = "chunked"
	SegmentSourceStreaming = "streaming"
	SegmentSourceBatch     = "batch"
)

// Transcript is a row in the transcripts table: one transcription run for a
// recording. Raw transcripts are immutable; retries create new rows.
type Transcript struct {
	ID          string  `json:"id"`
	RecordingID string  `json:"recordingId"`
	NoteID      *string `json:"noteId,omitempty"`
	ProviderID  *string `json:"providerId,omitempty"`
	ModelID     *string `json:"modelId,omitempty"`
	Language    *string `json:"language,omitempty"`
	Status      string  `json:"status"`
	CreatedAt   string  `json:"createdAt"`
}

// TranscriptSegment is one finalized (or interim) piece of transcript text
// anchored to a time range in the source recording.
type TranscriptSegment struct {
	ID           string `json:"id"`
	TranscriptID string `json:"transcriptId"`
	Seq          int    `json:"seq"`
	StartMs      int64  `json:"startMs"`
	EndMs        int64  `json:"endMs"`
	Text         string `json:"text"`
	IsFinal      bool   `json:"isFinal"`
	Source       string `json:"source"`
	CreatedAt    string `json:"createdAt"`
}

// TranscriptRepository provides access to transcripts and their segments.
type TranscriptRepository struct {
	db *DB
}

// NewTranscriptRepository creates a transcript repository.
func NewTranscriptRepository(db *DB) *TranscriptRepository {
	return &TranscriptRepository{db: db}
}

// Create inserts a transcript row. Missing ID/status/timestamp fields are
// filled with safe defaults.
func (r *TranscriptRepository) Create(t *Transcript) error {
	if t.ID == "" {
		t.ID = uuid.NewString()
	}
	if t.Status == "" {
		t.Status = TranscriptStatusPending
	}
	if !ValidTranscriptStatus(t.Status) {
		return fmt.Errorf("invalid transcript status %q", t.Status)
	}
	if t.CreatedAt == "" {
		t.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	_, err := r.db.Exec(`
		INSERT INTO transcripts (id, recording_id, note_id, provider_id, model_id, language, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, t.ID, t.RecordingID, t.NoteID, t.ProviderID, t.ModelID, t.Language, t.Status, t.CreatedAt)
	if err != nil {
		return fmt.Errorf("create transcript: %w", err)
	}
	return nil
}

// Get returns a transcript by ID, or ErrNotFound.
func (r *TranscriptRepository) Get(id string) (*Transcript, error) {
	row := r.db.QueryRow(`
		SELECT id, recording_id, note_id, provider_id, model_id, language, status, created_at
		FROM transcripts WHERE id = ?
	`, id)
	t, err := scanTranscript(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get transcript %q: %w", id, err)
	}
	return t, nil
}

// ListByRecording returns every transcript for a recording, oldest first.
func (r *TranscriptRepository) ListByRecording(recordingID string) ([]*Transcript, error) {
	rows, err := r.db.Query(`
		SELECT id, recording_id, note_id, provider_id, model_id, language, status, created_at
		FROM transcripts WHERE recording_id = ? ORDER BY created_at ASC, id ASC
	`, recordingID)
	if err != nil {
		return nil, fmt.Errorf("list transcripts for recording %q: %w", recordingID, err)
	}
	defer rows.Close()
	out := make([]*Transcript, 0)
	for rows.Next() {
		t, err := scanTranscript(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetStatus updates a transcript's status, returning ErrNotFound when the
// transcript does not exist.
func (r *TranscriptRepository) SetStatus(id, status string) error {
	if !ValidTranscriptStatus(status) {
		return fmt.Errorf("invalid transcript status %q", status)
	}
	res, err := r.db.Exec(`UPDATE transcripts SET status = ? WHERE id = ?`, status, id)
	if err != nil {
		return fmt.Errorf("set transcript status %q: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AppendSegment inserts a segment and assigns the next per-transcript sequence
// number atomically. When seg.ID or seg.CreatedAt are empty they are filled.
// When seg.Source is empty it defaults to "batch".
func (r *TranscriptRepository) AppendSegment(seg *TranscriptSegment) error {
	if seg.TranscriptID == "" {
		return errors.New("append segment: transcriptId is required")
	}
	if seg.ID == "" {
		seg.ID = uuid.NewString()
	}
	if seg.Source == "" {
		seg.Source = SegmentSourceBatch
	}
	if !ValidSegmentSource(seg.Source) {
		return fmt.Errorf("invalid segment source %q", seg.Source)
	}
	if seg.CreatedAt == "" {
		seg.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	isFinal := 0
	if seg.IsFinal {
		isFinal = 1
	}
	_, err := r.db.Exec(`
		INSERT INTO transcript_segments (id, transcript_id, seq, start_ms, end_ms, text, is_final, source, created_at)
		VALUES (?, ?, (SELECT COALESCE(MAX(seq) + 1, 0) FROM transcript_segments WHERE transcript_id = ?), ?, ?, ?, ?, ?, ?)
	`, seg.ID, seg.TranscriptID, seg.TranscriptID, seg.StartMs, seg.EndMs, seg.Text, isFinal, seg.Source, seg.CreatedAt)
	if err != nil {
		return fmt.Errorf("append transcript segment: %w", err)
	}
	if err := r.db.QueryRow(`SELECT seq FROM transcript_segments WHERE id = ?`, seg.ID).Scan(&seg.Seq); err != nil {
		return fmt.Errorf("read transcript segment seq: %w", err)
	}
	return nil
}

// ListSegments returns a transcript's segments in sequence order.
func (r *TranscriptRepository) ListSegments(transcriptID string) ([]*TranscriptSegment, error) {
	rows, err := r.db.Query(`
		SELECT id, transcript_id, seq, start_ms, end_ms, text, is_final, source, created_at
		FROM transcript_segments WHERE transcript_id = ? ORDER BY seq ASC
	`, transcriptID)
	if err != nil {
		return nil, fmt.Errorf("list transcript segments: %w", err)
	}
	defer rows.Close()
	out := make([]*TranscriptSegment, 0)
	for rows.Next() {
		var seg TranscriptSegment
		var isFinal int
		if err := rows.Scan(&seg.ID, &seg.TranscriptID, &seg.Seq, &seg.StartMs, &seg.EndMs, &seg.Text, &isFinal, &seg.Source, &seg.CreatedAt); err != nil {
			return nil, err
		}
		seg.IsFinal = isFinal == 1
		out = append(out, &seg)
	}
	return out, rows.Err()
}

// DeleteByRecording removes all transcripts and segments belonging to a
// recording (used when the user discards a crashed session).
func (r *TranscriptRepository) DeleteByRecording(recordingID string) error {
	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("begin delete transcripts: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`
		DELETE FROM transcript_segments WHERE transcript_id IN (SELECT id FROM transcripts WHERE recording_id = ?)
	`, recordingID); err != nil {
		return fmt.Errorf("delete transcript segments: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM transcripts WHERE recording_id = ?`, recordingID); err != nil {
		return fmt.Errorf("delete transcripts: %w", err)
	}
	return tx.Commit()
}

// ValidTranscriptStatus reports whether status is a known transcript status.
func ValidTranscriptStatus(status string) bool {
	switch status {
	case TranscriptStatusPending, TranscriptStatusRunning, TranscriptStatusDone, TranscriptStatusFailed, TranscriptStatusCancelled:
		return true
	}
	return false
}

// ValidSegmentSource reports whether source is a known segment source.
func ValidSegmentSource(source string) bool {
	switch source {
	case SegmentSourceChunked, SegmentSourceStreaming, SegmentSourceBatch:
		return true
	}
	return false
}

func scanTranscript(row rowScanner) (*Transcript, error) {
	var t Transcript
	var noteID, providerID, modelID, language sql.NullString
	if err := row.Scan(&t.ID, &t.RecordingID, &noteID, &providerID, &modelID, &language, &t.Status, &t.CreatedAt); err != nil {
		return nil, err
	}
	if noteID.Valid {
		t.NoteID = &noteID.String
	}
	if providerID.Valid {
		t.ProviderID = &providerID.String
	}
	if modelID.Valid {
		t.ModelID = &modelID.String
	}
	if language.Valid {
		t.Language = &language.String
	}
	return &t, nil
}
