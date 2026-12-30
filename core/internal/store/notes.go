package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Note represents a stored note.
type Note struct {
	ID                 string    `json:"id"`
	Title              string    `json:"title"`
	ContentJSON        string    `json:"contentJson"`
	PlainText          string    `json:"plainText"`
	BaseRev            int64     `json:"baseRev"`
	IsPinned           bool      `json:"isPinned"`
	IsArchived         bool      `json:"isArchived"`
	IsTrashed          bool      `json:"isTrashed"`
	DictationSessionID *string   `json:"dictationSessionId,omitempty"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

// NoteFilter specifies filtering and pagination for listing notes.
type NoteFilter struct {
	Archived bool
	Trashed  bool
	Pinned   *bool // nil = both
	Search   string
	Limit    int
	Offset   int
	Sort     string // "updated" (default) or "created"
	SortDesc bool
}

// NoteRepository provides CRUD and search operations for notes.
type NoteRepository struct {
	db *DB
}

// NewNoteRepository creates a repository backed by the given store.DB.
func NewNoteRepository(db *DB) *NoteRepository {
	return &NoteRepository{db: db}
}

// Create inserts a new note. Generates a UUID if ID is empty.
func (r *NoteRepository) Create(n *Note) error {
	if n.ID == "" {
		n.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	n.CreatedAt = now
	n.UpdatedAt = now

	_, err := r.db.Exec(`
		INSERT INTO notes (id, title, content_json, plain_text, base_rev, is_pinned, is_archived, is_trashed, dictation_session_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, n.ID, n.Title, n.ContentJSON, n.PlainText, n.BaseRev, boolToInt(n.IsPinned), boolToInt(n.IsArchived), boolToInt(n.IsTrashed), n.DictationSessionID, n.CreatedAt, n.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create note: %w", err)
	}
	return r.syncFTS(n)
}

// Get returns a note by ID, or ErrNotFound if missing.
func (r *NoteRepository) Get(id string) (*Note, error) {
	n, err := r.scanNote(r.db.QueryRow(`
		SELECT id, title, content_json, plain_text, base_rev, is_pinned, is_archived, is_trashed, dictation_session_id, created_at, updated_at
		FROM notes WHERE id = ?
	`, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get note %q: %w", id, err)
	}
	return n, nil
}

// Update replaces a note with optimistic concurrency via base_rev.
// Returns ErrConflict if the stored base_rev doesn't match.
func (r *NoteRepository) Update(n *Note) error {
	now := time.Now().UTC()
	n.UpdatedAt = now

	result, err := r.db.Exec(`
		UPDATE notes
		SET title = ?, content_json = ?, plain_text = ?, base_rev = base_rev + 1,
		    is_pinned = ?, is_archived = ?, is_trashed = ?, dictation_session_id = ?, updated_at = ?
		WHERE id = ? AND base_rev = ?
	`, n.Title, n.ContentJSON, n.PlainText, boolToInt(n.IsPinned), boolToInt(n.IsArchived), boolToInt(n.IsTrashed), n.DictationSessionID, n.UpdatedAt, n.ID, n.BaseRev)
	if err != nil {
		return fmt.Errorf("update note: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("update note rows affected: %w", err)
	}
	if rows == 0 {
		// Check if the note exists at all.
		existing, err := r.Get(n.ID)
		if err != nil {
			return err
		}
		if existing.BaseRev != n.BaseRev {
			return ErrConflict
		}
		return ErrConflict
	}
	n.BaseRev++
	return r.syncFTS(n)
}

// softDelete marks a note as trashed without removing it.
func (r *NoteRepository) SoftDelete(id string) error {
	_, err := r.db.Exec(`UPDATE notes SET is_trashed = 1, updated_at = datetime('now') WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("soft delete note: %w", err)
	}
	return nil
}

// Restore un-trashes a note.
func (r *NoteRepository) Restore(id string) error {
	_, err := r.db.Exec(`UPDATE notes SET is_trashed = 0, updated_at = datetime('now') WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("restore note: %w", err)
	}
	return nil
}

// DeletePermanent removes a note from the database.
func (r *NoteRepository) DeletePermanent(id string) error {
	_, err := r.db.Exec(`DELETE FROM notes WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete note permanently: %w", err)
	}
	return nil
}

// List returns notes matching the filter.
func (r *NoteRepository) List(filter NoteFilter) ([]*Note, error) {
	query := `
		SELECT id, title, content_json, plain_text, base_rev, is_pinned, is_archived, is_trashed, dictation_session_id, created_at, updated_at
		FROM notes
		WHERE 1=1
	`
	args := []any{}

	if filter.Trashed {
		query += ` AND is_trashed = 1`
	} else {
		query += ` AND is_trashed = 0`
	}

	if filter.Archived {
		query += ` AND is_archived = 1`
	} else {
		query += ` AND is_archived = 0`
	}

	if filter.Pinned != nil {
		query += ` AND is_pinned = ?`
		args = append(args, boolToInt(*filter.Pinned))
	}

	if filter.Search != "" {
		query += ` AND id IN (SELECT id FROM notes WHERE seq IN (SELECT rowid FROM notes_fts WHERE notes_fts MATCH ?))`
		args = append(args, filter.Search)
	}

	sortCol := "updated_at"
	if filter.Sort == "created" {
		sortCol = "created_at"
	}
	if filter.SortDesc {
		query += ` ORDER BY ` + sortCol + ` DESC`
	} else {
		query += ` ORDER BY ` + sortCol + ` ASC`
	}

	if filter.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, filter.Limit)
	}
	if filter.Offset > 0 {
		query += ` OFFSET ?`
		args = append(args, filter.Offset)
	}

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list notes: %w", err)
	}
	defer rows.Close()

	var notes []*Note
	for rows.Next() {
		n, err := r.scanNote(rows)
		if err != nil {
			return nil, err
		}
		notes = append(notes, n)
	}
	return notes, rows.Err()
}

// Search performs FTS search and returns matching notes.
func (r *NoteRepository) Search(query string, limit int) ([]*Note, error) {
	return r.List(NoteFilter{Search: query, Trashed: false, Archived: false, Limit: limit})
}

// scanNote scans a single Note from a row.
func (r *NoteRepository) scanNote(row scannable) (*Note, error) {
	var n Note
	var pinned, archived, trashed int
	var dictationSessionID sql.NullString
	var createdAt, updatedAt string

	err := row.Scan(
		&n.ID, &n.Title, &n.ContentJSON, &n.PlainText, &n.BaseRev,
		&pinned, &archived, &trashed, &dictationSessionID, &createdAt, &updatedAt,
	)
	if err != nil {
		return nil, err
	}
	n.IsPinned = pinned == 1
	n.IsArchived = archived == 1
	n.IsTrashed = trashed == 1
	if dictationSessionID.Valid {
		n.DictationSessionID = &dictationSessionID.String
	}
	n.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		n.CreatedAt = time.Time{}
	}
	n.UpdatedAt, err = time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		n.UpdatedAt = time.Time{}
	}
	return &n, nil
}

// syncFTS ensures the FTS table is in sync after insert/update.
// The triggers handle this automatically, but this is a no-op safety method.
func (r *NoteRepository) syncFTS(n *Note) error {
	// FTS is maintained by triggers on the notes table.
	return nil
}

// scannable is implemented by *sql.Row and *sql.Rows.
type scannable interface {
	Scan(dest ...any) error
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// NoteContentJSON is a helper to encode/decode note content JSON.
type NoteContentJSON struct {
	Title   string `json:"title"`
	Content string `json:"content"`
}

// EncodeContentJSON encodes a note's title and ProseMirror JSON content.
func EncodeContentJSON(title, content string) (string, error) {
	b, err := json.Marshal(NoteContentJSON{Title: title, Content: content})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// DecodeContentJSON decodes a note's content JSON.
func DecodeContentJSON(contentJSON string) (title, content string, err error) {
	var c NoteContentJSON
	if err := json.Unmarshal([]byte(contentJSON), &c); err != nil {
		return "", "", err
	}
	return c.Title, c.Content, nil
}

// Ensure strings package is used.
var _ = strings.TrimSpace
