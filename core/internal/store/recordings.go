package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Recording kinds and statuses (see migration 0006).
const (
	RecordingKindMic    = "mic"
	RecordingKindImport = "import"

	RecordingStatusRecording    = "recording"
	RecordingStatusTranscribing = "transcribing"
	RecordingStatusReady        = "ready"
	RecordingStatusFailed       = "failed"
)

// Recording is a row in the recordings table: one captured or imported audio
// file plus its transcription status.
type Recording struct {
	ID           string  `json:"id"`
	NoteID       *string `json:"noteId,omitempty"`
	Kind         string  `json:"kind"`
	FilePath     string  `json:"filePath"`
	Mime         string  `json:"mime"`
	Bytes        int64   `json:"bytes"`
	DurationMs   int64   `json:"durationMs"`
	SampleRate   int     `json:"sampleRate"`
	Channels     int     `json:"channels"`
	Status       string  `json:"status"`
	ProviderID   *string `json:"providerId,omitempty"`
	ModelID      *string `json:"modelId,omitempty"`
	Language     *string `json:"language,omitempty"`
	Error        *string `json:"error,omitempty"`
	OriginalName *string `json:"originalName,omitempty"`
	CreatedAt    string  `json:"createdAt"`
	EndedAt      *string `json:"endedAt,omitempty"`
}

// RecordingRepository provides CRUD access to recordings.
type RecordingRepository struct {
	db *DB
}

// NewRecordingRepository creates a recording repository.
func NewRecordingRepository(db *DB) *RecordingRepository {
	return &RecordingRepository{db: db}
}

// Create inserts a new recording row.
func (r *RecordingRepository) Create(rec *Recording) error {
	if rec.Kind == "" {
		rec.Kind = RecordingKindMic
	}
	if rec.Status == "" {
		rec.Status = RecordingStatusRecording
	}
	if rec.Mime == "" {
		rec.Mime = "audio/wav"
	}
	if rec.CreatedAt == "" {
		rec.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	_, err := r.db.Exec(`
		INSERT INTO recordings (
			id, note_id, kind, file_path, mime, bytes, duration_ms, sample_rate, channels,
			status, provider_id, model_id, language, error, original_name, created_at, ended_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.NoteID, rec.Kind, rec.FilePath, rec.Mime, rec.Bytes, rec.DurationMs, rec.SampleRate, rec.Channels,
		rec.Status, rec.ProviderID, rec.ModelID, rec.Language, rec.Error, rec.OriginalName, rec.CreatedAt, rec.EndedAt)
	if err != nil {
		return fmt.Errorf("create recording: %w", err)
	}
	return nil
}

// Get returns a recording by ID, or ErrNotFound.
func (r *RecordingRepository) Get(id string) (*Recording, error) {
	row := r.db.QueryRow(`
		SELECT id, note_id, kind, file_path, mime, bytes, duration_ms, sample_rate, channels,
		       status, provider_id, model_id, language, error, original_name, created_at, ended_at
		FROM recordings WHERE id = ?
	`, id)
	rec, err := scanRecording(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get recording %q: %w", id, err)
	}
	return rec, nil
}

// Finalize records the final audio size, duration, end time, and (optionally)
// error after capture finishes. The status only changes when it is still
// "recording": once a caller has moved the recording to transcribing/ready
// (dictation pipeline), finalizing capture must not overwrite that state.
// Passing an empty status or errMsg leaves the stored value untouched.
func (r *RecordingRepository) Finalize(id string, bytes, durationMs int64, endedAt, status, errMsg string) error {
	if endedAt == "" {
		endedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if status != "" && !ValidRecordingStatus(status) {
		return fmt.Errorf("invalid recording status %q", status)
	}
	_, err := r.db.Exec(`
		UPDATE recordings SET
			bytes = CASE WHEN ? > 0 THEN ? ELSE bytes END,
			duration_ms = CASE WHEN ? > 0 THEN ? ELSE duration_ms END,
			ended_at = COALESCE(ended_at, ?),
			status = CASE WHEN status = ? AND ? <> '' THEN ? ELSE status END,
			error = CASE WHEN ? <> '' THEN ? ELSE error END
		WHERE id = ?
	`, bytes, bytes, durationMs, durationMs, endedAt,
		RecordingStatusRecording, status, status,
		errMsg, errMsg, id)
	if err != nil {
		return fmt.Errorf("finalize recording %q: %w", id, err)
	}
	return nil
}

// MarkFailed marks a recording as failed, preserving any audio already written.
func (r *RecordingRepository) MarkFailed(id, endedAt, errMsg string) error {
	if endedAt == "" {
		endedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	_, err := r.db.Exec(`
		UPDATE recordings SET status = ?, error = ?, ended_at = COALESCE(ended_at, ?) WHERE id = ?
	`, RecordingStatusFailed, errMsg, endedAt, id)
	if err != nil {
		return fmt.Errorf("mark recording %q failed: %w", id, err)
	}
	return nil
}

// SetStatus updates a recording's status (and clears the error message when
// status is not failed).
func (r *RecordingRepository) SetStatus(id, status string) error {
	if !ValidRecordingStatus(status) {
		return fmt.Errorf("invalid recording status %q", status)
	}
	var err error
	if status == RecordingStatusFailed {
		_, err = r.db.Exec(`UPDATE recordings SET status = ? WHERE id = ?`, status, id)
	} else {
		_, err = r.db.Exec(`UPDATE recordings SET status = ?, error = NULL WHERE id = ?`, status, id)
	}
	if err != nil {
		return fmt.Errorf("set recording status %q: %w", id, err)
	}
	return nil
}

// SetNoteID links a recording to a note (or clears the link when noteID is nil).
func (r *RecordingRepository) SetNoteID(id string, noteID *string) error {
	_, err := r.db.Exec(`UPDATE recordings SET note_id = ? WHERE id = ?`, noteID, id)
	if err != nil {
		return fmt.Errorf("set recording note %q: %w", id, err)
	}
	return nil
}

// SetTranscriptionInfo records which provider/model/language is transcribing.
func (r *RecordingRepository) SetTranscriptionInfo(id, providerID, modelID, language string) error {
	_, err := r.db.Exec(`
		UPDATE recordings SET status = ?, provider_id = ?, model_id = ?, language = ?, error = NULL WHERE id = ?
	`, RecordingStatusTranscribing, nullIfEmpty(providerID), nullIfEmpty(modelID), nullIfEmpty(language), id)
	if err != nil {
		return fmt.Errorf("set recording transcription info %q: %w", id, err)
	}
	return nil
}

// List returns recordings ordered newest first.
func (r *RecordingRepository) List(limit int) ([]*Recording, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := r.db.Query(`
		SELECT id, note_id, kind, file_path, mime, bytes, duration_ms, sample_rate, channels,
		       status, provider_id, model_id, language, error, original_name, created_at, ended_at
		FROM recordings ORDER BY created_at DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("list recordings: %w", err)
	}
	defer rows.Close()

	out := make([]*Recording, 0)
	for rows.Next() {
		rec, err := scanRecording(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ListUnfinished returns recordings that are still "recording" or
// "transcribing" (used by crash recovery).
func (r *RecordingRepository) ListUnfinished() ([]*Recording, error) {
	rows, err := r.db.Query(`
		SELECT id, note_id, kind, file_path, mime, bytes, duration_ms, sample_rate, channels,
		       status, provider_id, model_id, language, error, original_name, created_at, ended_at
		FROM recordings WHERE status IN (?, ?) ORDER BY created_at ASC
	`, RecordingStatusRecording, RecordingStatusTranscribing)
	if err != nil {
		return nil, fmt.Errorf("list unfinished recordings: %w", err)
	}
	defer rows.Close()

	out := make([]*Recording, 0)
	for rows.Next() {
		rec, err := scanRecording(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// Delete removes a recording row. It does not delete the audio file.
func (r *RecordingRepository) Delete(id string) error {
	res, err := r.db.Exec(`DELETE FROM recordings WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete recording %q: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ValidRecordingStatus reports whether status is one of the known statuses.
func ValidRecordingStatus(status string) bool {
	switch status {
	case RecordingStatusRecording, RecordingStatusTranscribing, RecordingStatusReady, RecordingStatusFailed:
		return true
	}
	return false
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanRecording(row rowScanner) (*Recording, error) {
	var rec Recording
	var noteID, providerID, modelID, language, errMsg, originalName, endedAt sql.NullString
	if err := row.Scan(
		&rec.ID, &noteID, &rec.Kind, &rec.FilePath, &rec.Mime, &rec.Bytes, &rec.DurationMs,
		&rec.SampleRate, &rec.Channels, &rec.Status, &providerID, &modelID, &language,
		&errMsg, &originalName, &rec.CreatedAt, &endedAt,
	); err != nil {
		return nil, err
	}
	if noteID.Valid {
		rec.NoteID = &noteID.String
	}
	if providerID.Valid {
		rec.ProviderID = &providerID.String
	}
	if modelID.Valid {
		rec.ModelID = &modelID.String
	}
	if language.Valid {
		rec.Language = &language.String
	}
	if errMsg.Valid {
		rec.Error = &errMsg.String
	}
	if originalName.Valid {
		rec.OriginalName = &originalName.String
	}
	if endedAt.Valid {
		rec.EndedAt = &endedAt.String
	}
	return &rec, nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
