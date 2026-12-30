package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a requested entity does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict is returned when optimistic concurrency fails.
var ErrConflict = errors.New("conflict")

// DB wraps a SQLite connection with migration support.
type DB struct {
	*sql.DB
	path string
}

// Migration is a numbered database migration with an up SQL script.
type Migration struct {
	ID   int
	Name string
	Up   string
}

// migrations is the registered list of migrations, in ID order.
var migrations []Migration

// Register adds a migration to the store. Migrations are applied in ID order.
func Register(m Migration) {
	migrations = append(migrations, m)
	sort.Slice(migrations, func(i, j int) bool {
		return migrations[i].ID < migrations[j].ID
	})
}

// Open opens (creating if necessary) the SQLite database at path, creates the
// schema_migrations table, and applies any pending migrations.
func Open(path string) (*DB, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create store directory %q: %w", dir, err)
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// Enable WAL mode for better concurrent read/write performance and crash
	// safety. Foreign keys are enforced.
	if _, err := db.Exec("PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("configure sqlite: %w", err)
	}

	if err := createMigrationsTable(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create migrations table: %w", err)
	}

	applied, err := appliedMigrations(db)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}

	appliedSet := make(map[int]bool, len(applied))
	for _, id := range applied {
		appliedSet[id] = true
	}

	for _, m := range migrations {
		if appliedSet[m.ID] {
			continue
		}
		tx, err := db.Begin()
		if err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("begin migration %d: %w", m.ID, err)
		}
		if _, err := tx.Exec(m.Up); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			return nil, fmt.Errorf("apply migration %d (%s): %w", m.ID, m.Name, err)
		}
		if _, err := tx.Exec("INSERT INTO schema_migrations (id, name) VALUES (?, ?)", m.ID, m.Name); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			return nil, fmt.Errorf("record migration %d: %w", m.ID, err)
		}
		if err := tx.Commit(); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("commit migration %d: %w", m.ID, err)
		}
	}

	return &DB{DB: db, path: path}, nil
}

// Close closes the database connection.
func (d *DB) Close() error {
	return d.DB.Close()
}

// Path returns the database file path.
func (d *DB) Path() string {
	return d.path
}

func createMigrationsTable(db *sql.DB) error {
	const schema = `
CREATE TABLE IF NOT EXISTS schema_migrations (
	id      INTEGER PRIMARY KEY,
	name    TEXT NOT NULL,
	applied_at TEXT NOT NULL DEFAULT (datetime('now'))
);`
	_, err := db.Exec(schema)
	return err
}

func appliedMigrations(db *sql.DB) ([]int, error) {
	rows, err := db.Query("SELECT id FROM schema_migrations ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
