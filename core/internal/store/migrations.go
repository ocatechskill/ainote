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
//
// `seq` is the INTEGER PRIMARY KEY (rowid alias) used by the FTS5 external
// content table (`content_rowid=seq`). `id` is the public UUID stored as a
// unique text column. FTS5 external content requires an integer rowid, so the
// rowid alias must be separate from the text UUID id.
const migration0002Notes = `
CREATE TABLE IF NOT EXISTS notes (
	seq                 INTEGER PRIMARY KEY AUTOINCREMENT,
	id                  TEXT UNIQUE NOT NULL,
	title               TEXT NOT NULL DEFAULT '',
	content_json        TEXT NOT NULL DEFAULT '{}',
	plain_text          TEXT NOT NULL DEFAULT '',
	base_rev            INTEGER NOT NULL DEFAULT 0,
	is_pinned           INTEGER NOT NULL DEFAULT 0,
	is_archived         INTEGER NOT NULL DEFAULT 0,
	is_trashed          INTEGER NOT NULL DEFAULT 0,
	dictation_session_id TEXT DEFAULT NULL,
	created_at          TEXT NOT NULL DEFAULT (datetime('now')),
	updated_at          TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_notes_updated_at ON notes(updated_at DESC);
CREATE INDEX IF NOT EXISTS notes_trashed_archived ON notes(is_trashed, is_archived);
CREATE UNIQUE INDEX IF NOT EXISTS idx_notes_id_unique ON notes(id);
`

// Migration 0003: full-text search virtual table for notes.
//
// External content FTS5 over the notes table, keyed by the integer rowid alias
// `seq` (not the text UUID `id`).
const migration0003FTS = `
CREATE VIRTUAL TABLE IF NOT EXISTS notes_fts USING fts5(
	title,
	plain_text,
	content=notes,
	content_rowid=seq
);
CREATE TRIGGER IF NOT EXISTS notes_ai AFTER INSERT ON notes BEGIN
	INSERT INTO notes_fts(rowid, title, plain_text) VALUES (new.seq, new.title, new.plain_text);
END;
CREATE TRIGGER IF NOT EXISTS notes_ad AFTER DELETE ON notes BEGIN
	INSERT INTO notes_fts(notes_fts, rowid, title, plain_text) VALUES ('delete', old.seq, old.title, old.plain_text);
END;
CREATE TRIGGER IF NOT EXISTS notes_au AFTER UPDATE ON notes BEGIN
	INSERT INTO notes_fts(notes_fts, rowid, title, plain_text) VALUES ('delete', old.seq, old.title, old.plain_text);
	INSERT INTO notes_fts(rowid, title, plain_text) VALUES (new.seq, new.title, new.plain_text);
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

// Migration 0006: recordings, transcripts, and transcript segments.
const migration0006Recordings = `
CREATE TABLE IF NOT EXISTS recordings (
	id            TEXT PRIMARY KEY,
	note_id       TEXT DEFAULT NULL,
	kind          TEXT NOT NULL DEFAULT 'mic',          -- 'mic' or 'import'
	file_path     TEXT NOT NULL,
	mime          TEXT NOT NULL DEFAULT 'audio/wav',
	bytes         INTEGER NOT NULL DEFAULT 0,
	duration_ms   INTEGER NOT NULL DEFAULT 0,
	sample_rate   INTEGER NOT NULL DEFAULT 0,
	channels      INTEGER NOT NULL DEFAULT 0,
	status        TEXT NOT NULL DEFAULT 'recording',    -- recording, transcribing, ready, failed
	provider_id   TEXT DEFAULT NULL,
	model_id      TEXT DEFAULT NULL,
	language      TEXT DEFAULT NULL,
	error         TEXT DEFAULT NULL,
	original_name TEXT DEFAULT NULL,
	created_at    TEXT NOT NULL,
	ended_at      TEXT DEFAULT NULL
);
CREATE INDEX IF NOT EXISTS idx_recordings_note_id ON recordings(note_id);
CREATE INDEX IF NOT EXISTS idx_recordings_status ON recordings(status);
CREATE INDEX IF NOT EXISTS idx_recordings_created_at ON recordings(created_at DESC);

CREATE TABLE IF NOT EXISTS transcripts (
	id            TEXT PRIMARY KEY,
	recording_id  TEXT NOT NULL,
	note_id       TEXT DEFAULT NULL,
	provider_id   TEXT DEFAULT NULL,
	model_id      TEXT DEFAULT NULL,
	language      TEXT DEFAULT NULL,
	status        TEXT NOT NULL DEFAULT 'pending',      -- pending, running, done, failed, cancelled
	created_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_transcripts_recording_id ON transcripts(recording_id);
CREATE INDEX IF NOT EXISTS idx_transcripts_note_id ON transcripts(note_id);

CREATE TABLE IF NOT EXISTS transcript_segments (
	id            TEXT PRIMARY KEY,
	transcript_id TEXT NOT NULL,
	seq           INTEGER NOT NULL,
	start_ms      INTEGER NOT NULL DEFAULT 0,
	end_ms        INTEGER NOT NULL DEFAULT 0,
	text          TEXT NOT NULL DEFAULT '',
	is_final      INTEGER NOT NULL DEFAULT 0,
	source        TEXT NOT NULL DEFAULT 'batch',        -- chunked, streaming, batch
	created_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_transcript_segments_transcript ON transcript_segments(transcript_id, seq);
`

// Migration 0007: provider configs created before the default-enabled fix were
// inserted with is_enabled=0 even though they hold a valid API key. Re-enable
// those configs so they can be selected for tasks.
const migration0007EnableConfiguredProviders = `
UPDATE provider_configs SET is_enabled = 1 WHERE has_key = 1 AND is_enabled = 0;
`

// Migration 0008: older UI builds double-encoded note JSON on every save,
// exponentially growing content_json (up to several megabytes of escaped
// quotes) and breaking the extension WebSocket when listing notes. Reset the
// unrecoverable oversized payloads to an empty document.
const migration0008RepairOversizedNotes = `
UPDATE notes
SET content_json = '{"type":"doc","content":[]}',
    plain_text = '',
    title = CASE WHEN trim(title) = '' THEN 'Untitled' ELSE title END,
    base_rev = base_rev + 1,
    updated_at = datetime('now')
WHERE length(content_json) > 65536;
`

func init() {
	Register(Migration{ID: 1, Name: "0001_settings", Up: migration0001Settings})
	Register(Migration{ID: 2, Name: "0002_notes", Up: migration0002Notes})
	Register(Migration{ID: 3, Name: "0003_notes_fts", Up: migration0003FTS})
	Register(Migration{ID: 4, Name: "0004_providers", Up: migration0004Providers})
	Register(Migration{ID: 5, Name: "0005_task_routing", Up: migration0005TaskRouting})
	Register(Migration{ID: 6, Name: "0006_recordings", Up: migration0006Recordings})
	Register(Migration{ID: 7, Name: "0007_enable_configured_providers", Up: migration0007EnableConfiguredProviders})
	Register(Migration{ID: 8, Name: "0008_repair_oversized_notes", Up: migration0008RepairOversizedNotes})
}
