package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestNoteCRUD(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "ainote.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer db.Close()

	repo := NewNoteRepository(db)

	// Create
	n := &Note{
		Title:       "Test Note",
		ContentJSON: `{"type":"doc","content":[]}`,
		PlainText:   "Test Note",
	}
	if err := repo.Create(n); err != nil {
		t.Fatalf("create: %v", err)
	}
	if n.ID == "" {
		t.Fatal("expected ID to be generated")
	}
	if n.BaseRev != 0 {
		t.Fatalf("expected baseRev 0, got %d", n.BaseRev)
	}

	// Get
	got, err := repo.Get(n.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Title != "Test Note" {
		t.Fatalf("title mismatch: %s", got.Title)
	}
	if got.BaseRev != 0 {
		t.Fatalf("expected baseRev 0, got %d", got.BaseRev)
	}

	// Get not found
	if _, err := repo.Get("nonexistent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Update with correct baseRev
	got.Title = "Updated Title"
	got.PlainText = "Updated Title"
	if err := repo.Update(got); err != nil {
		t.Fatalf("update: %v", err)
	}
	if got.BaseRev != 1 {
		t.Fatalf("expected baseRev 1 after update, got %d", got.BaseRev)
	}

	// Update with stale baseRev should conflict
	stale := &Note{
		ID:          n.ID,
		Title:       "Stale",
		PlainText:   "Stale",
		ContentJSON: `{"type":"doc","content":[]}`,
		BaseRev:     0,
	}
	if err := repo.Update(stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}

	// List
	notes, err := repo.List(NoteFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(notes) != 1 {
		t.Fatalf("expected 1 note, got %d", len(notes))
	}
	if notes[0].Title != "Updated Title" {
		t.Fatalf("expected updated title, got %s", notes[0].Title)
	}

	// Soft delete
	if err := repo.SoftDelete(n.ID); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	notes, err = repo.List(NoteFilter{Trashed: true, Limit: 10})
	if err != nil {
		t.Fatalf("list trashed: %v", err)
	}
	if len(notes) != 1 {
		t.Fatalf("expected 1 trashed note, got %d", len(notes))
	}

	// Restore
	if err := repo.Restore(n.ID); err != nil {
		t.Fatalf("restore: %v", err)
	}
	notes, err = repo.List(NoteFilter{Trashed: false, Limit: 10})
	if err != nil {
		t.Fatalf("list active: %v", err)
	}
	if len(notes) != 1 {
		t.Fatalf("expected 1 active note, got %d", len(notes))
	}

	// Permanent delete
	if err := repo.DeletePermanent(n.ID); err != nil {
		t.Fatalf("delete permanent: %v", err)
	}
	notes, err = repo.List(NoteFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list after delete: %v", err)
	}
	if len(notes) != 0 {
		t.Fatalf("expected 0 notes after delete, got %d", len(notes))
	}
}

func TestNoteSearch(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "ainote.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer db.Close()

	repo := NewNoteRepository(db)

	notes := []*Note{
		{Title: "Meeting Notes", PlainText: "Discuss project alpha", ContentJSON: `{"type":"doc","content":[]}`},
		{Title: "Grocery List", PlainText: "Buy milk and eggs", ContentJSON: `{"type":"doc","content":[]}`},
		{Title: "Project Alpha Plan", PlainText: "Detailed plan for alpha", ContentJSON: `{"type":"doc","content":[]}`},
	}
	for _, n := range notes {
		if err := repo.Create(n); err != nil {
			t.Fatalf("create: %v", err)
		}
	}

	// Search by title
	results, err := repo.Search("Meeting", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results) != 1 || results[0].Title != "Meeting Notes" {
		t.Fatalf("expected 1 meeting note, got %d", len(results))
	}

	// Search by content
	results, err = repo.Search("milk", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results) != 1 || results[0].Title != "Grocery List" {
		t.Fatalf("expected 1 grocery note, got %d", len(results))
	}

	// Search by partial match across multiple
	results, err = repo.Search("alpha", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 alpha notes, got %d", len(results))
	}

	// Empty search returns all
	results, err = repo.Search("", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 results, got %d", len(results))
	}
}

func TestNoteTimestamps(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "ainote.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer db.Close()

	repo := NewNoteRepository(db)

	n := &Note{Title: "Timed Note", ContentJSON: `{"type":"doc","content":[]}`, PlainText: "Timed"}
	if err := repo.Create(n); err != nil {
		t.Fatalf("create: %v", err)
	}
	if n.CreatedAt.IsZero() {
		t.Fatal("expected CreatedAt to be set")
	}
	if n.UpdatedAt.IsZero() {
		t.Fatal("expected UpdatedAt to be set")
	}

	// Update
	n.Title = "Updated"
	if err := repo.Update(n); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err := repo.Get(n.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Title != "Updated" {
		t.Fatal("expected updated title")
	}
	if got.BaseRev != 1 {
		t.Fatalf("expected baseRev 1 after update, got %d", got.BaseRev)
	}
}
