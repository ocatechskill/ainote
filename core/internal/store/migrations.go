package store

// Migration 0001: settings table - key/value store for app and provider settings.
const migration0001Settings = `
CREATE TABLE IF NOT EXISTS settings (
	key      TEXT PRIMARY KEY,
	value    TEXT NOT NULL,
	updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
`

// Migration 0002: notes table - core note storage.
const migration0002Notes = `
CREATE TABLE IF NOT EXISTS notes (
	id              TEXT PRIMARY KEY,
	title           TEXT NOT NULL DEFAULT '',
	content_json    TEXT NOT NULL DEFAULT '{}',
	plain_text      TEXT NOT NULL DEFAULT '',
	base_rev        INTEGER NOT NULL DEFAULT 0,
	is_pinned       INTEGER NOT NULL DEFAULT 0,
	is_archived     INTEGER NOT NULL DEFAULT 0,
	is_trashed      INTEGER NOT NULL DEFAULT 0,
	dictation_session_id TEXT DEFAULT NULL,
	created_at      TEXT NOT NULL DEFAULT (datetime('now')),
	updated_at      TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_notes_updated_at ON notes(updated_at DESC);
CREATE INDEX IF NOT EXISTS notes_trashed_archived ON notes(is_trashed, is_archived);
`

// Migration 0003: full-text search virtual table for notes.
const migration0003FTS = `
CREATE VIRTUAL TABLE IF NOT EXISTS notes_fts USING fts5(
	title,
	plain_text,
	content=notes,
	content_rowid=id
);
CREATE TRIGGER IF NOT EXISTS notes_ai AFTER INSERT ON notes BEGIN
	INSERT INTO notes_fts(rowid, title, plain_text) VALUES (new.id, new.title, new.plain_text);
END;
CREATE TRIGGER IF NOT EXISTS notes_ad AFTER DELETE ON notes BEGIN
	INSERT INTO notes_fts(notes_fts, rowid, title, plain_text) VALUES ('delete', old.id, old.title, old.plain_text);
END;
CREATE TRIGGER IF NOT EXISTS notes_au AFTER UPDATE ON notes BEGIN
	INSERT INTO notes_fts(notes_fts, rowid, title, plain_text) VALUES ('delete', old.id, old.title, old.plain_text);
	INSERT INTO notes_fts(rowid, title, plain_text) VALUES (new.id, new.title, new.plain_text);
END;
`

// Migration 0004: provider configs - user-configured provider accounts.
const migration0004Providers = `
CREATE TABLE IF NOT EXISTS provider_configs (
	id              TEXT PRIMARY KEY,
	provider_id     TEXT NOT NULL,
	base_url        TEXT NOT NULL,
	chat_model      TEXT DEFAULT NULL,
	stt_model       TEXT DEFAULT NULL,
	tts_model       TEXT DEFAULT NULL,
	tts_voice       TEXT DEFAULT NULL,
	is_enabled      INTEGER NOT NULL DEFAULT 1,
	has_key         INTEGER NOT NULL DEFAULT 0,
	key_hint        TEXT DEFAULT NULL,
	created_at      TEXT NOT NULL DEFAULT (datetime('now')),
	updated_at      TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_provider_configs_provider_id ON provider_configs(provider_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_provider_configs_provider_id_unique ON provider_configs(provider_id);
`

// Migration 0005: task routing defaults - which provider handles each task type.
const migration0005TaskRouting = `
CREATE TABLE IF NOT EXISTS task_routing (
	task   TEXT PRIMARY KEY, -- 'chat', 'stt', 'tts', 'live_stt', 'file_stt'
	provider_id TEXT NOT NULL,
	model_id   TEXT DEFAULT NULL,
	voice_id   TEXT DEFAULT NULL,
	updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_task_routing_provider_id ON task_routing(provider_id);
`

func init() {
	Register(Migration{ID: 1, Name: "0001_settings", Up: migration0001Settings})
	Register(Migration{ID: 2, Name: "0002_notes", Up: migration0002Notes})
	Register(Migration{ID: 3, Name: "0003_notes_fts", Up: migration0003FTS})
	Register(Migration{ID: 4, Name: "0004_providers", Up: migration0004Providers})
	Register(Migration{ID: 5, Name: "0005_task_routing", Up: migration0005TaskRouting})
}
