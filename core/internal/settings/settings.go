package settings

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ainote/ainote/core/internal/store"
)

// ErrNotFound is returned when a setting key does not exist.
var ErrNotFound = errors.New("setting not found")

// Service manages app settings stored in SQLite as key/value pairs.
type Service struct {
	db *store.DB
}

// New creates a settings service backed by the given store.DB.
func New(db *store.DB) *Service {
	return &Service{db: db}
}

// Get returns the raw string value for a key, or ErrNotFound if missing.
func (s *Service) Get(key string) (string, error) {
	var value string
	err := s.db.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("query setting %q: %w", key, err)
	}
	return value, nil
}

// Set stores a string value for a key, inserting or replacing as needed.
func (s *Service) Set(key, value string) error {
	_, err := s.db.Exec(`
		INSERT INTO settings (key, value, updated_at) VALUES (?, ?, datetime('now'))
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = datetime('now')
	`, key, value)
	if err != nil {
		return fmt.Errorf("set setting %q: %w", key, err)
	}
	return nil
}

// Delete removes a setting key. It is not an error if the key does not exist.
func (s *Service) Delete(key string) error {
	_, err := s.db.Exec("DELETE FROM settings WHERE key = ?", key)
	if err != nil {
		return fmt.Errorf("delete setting %q: %w", key, err)
	}
	return nil
}

// GetJSON decodes a JSON-encoded setting value into v.
func (s *Service) GetJSON(key string, v any) error {
	raw, err := s.Get(key)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		return fmt.Errorf("decode setting %q: %w", key, err)
	}
	return nil
}

// SetJSON encodes v as JSON and stores it under key.
func (s *Service) SetJSON(key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode setting %q: %w", key, err)
	}
	return s.Set(key, string(raw))
}

// Keys returns all setting keys matching the given prefix (or all keys when prefix is empty).
func (s *Service) Keys(prefix string) ([]string, error) {
	var rows *sql.Rows
	var err error
	if prefix == "" {
		rows, err = s.db.Query("SELECT key FROM settings ORDER BY key")
	} else {
		rows, err = s.db.Query("SELECT key FROM settings WHERE key LIKE ? || '%' ORDER BY key", prefix)
	}
	if err != nil {
		return nil, fmt.Errorf("list settings: %w", err)
	}
	defer rows.Close()

	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// ProviderKeyPrefix returns the settings prefix used for a provider config.
func ProviderKeyPrefix(provider string) string {
	return "provider." + provider
}

// ChatModelKey returns the settings key for a provider's default chat model.
func ChatModelKey(provider string) string {
	return ProviderKeyPrefix(provider) + ".chat_model"
}

// STTModelKey returns the settings key for a provider's default STT model.
func STTModelKey(provider string) string {
	return ProviderKeyPrefix(provider) + ".stt_model"
}

// TTSModelKey returns the settings key for a provider's default TTS model.
func TTSModelKey(provider string) string {
	return ProviderKeyPrefix(provider) + ".tts_model"
}

// TTSVoiceKey returns the settings key for a provider's default TTS voice.
func TTSVoiceKey(provider string) string {
	return ProviderKeyPrefix(provider) + ".tts_voice"
}

// DefaultTaskProviderKey returns the settings key for the default provider of a task.
func DefaultTaskProviderKey(task string) string {
	return "default_provider." + task
}

// GetDefaultTaskProvider returns the default provider for a task, or "" if unset.
func (s *Service) GetDefaultTaskProvider(task string) (string, error) {
	v, err := s.Get(DefaultTaskProviderKey(task))
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	return v, err
}

// SetDefaultTaskProvider sets the default provider for a task.
func (s *Service) SetDefaultTaskProvider(task, provider string) error {
	return s.Set(DefaultTaskProviderKey(task), provider)
}

// WindowModeKey returns the settings key for the persisted window mode.
func WindowModeKey() string {
	return "window.mode"
}

// The app's "phase" value, reported by app.info.
const Phase = "phase1a"

// AppStartedAt records when the app process started (for diagnostics).
func AppStartedAt() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}


