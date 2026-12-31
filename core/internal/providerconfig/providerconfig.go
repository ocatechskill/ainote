package providerconfig

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ainote/ainote/core/internal/providercatalog"
	"github.com/ainote/ainote/core/internal/secrets"
	"github.com/ainote/ainote/core/internal/store"
)

// ErrNotFound is returned when a provider config does not exist.
var ErrNotFound = errors.New("provider config not found")

// ErrRouteNotFound is returned when a task routing default does not exist.
var ErrRouteNotFound = errors.New("task route not found")

// ProviderConfig is a user-configured provider account. The API key is
// stored in the OS keychain, not in SQLite. SQLite only tracks has_key
// and a key_hint (last 4 chars) for UI display.
type ProviderConfig struct {
	ID         string  `json:"id"`
	ProviderID string  `json:"providerId"`
	BaseURL    string  `json:"baseUrl"`
	ChatModel  *string `json:"chatModel,omitempty"`
	STTModel   *string `json:"sttModel,omitempty"`
	TTSModel   *string `json:"ttsModel,omitempty"`
	TTSVoice   *string `json:"ttsVoice,omitempty"`
	IsEnabled  bool    `json:"isEnabled"`
	HasKey     bool    `json:"hasKey"`
	KeyHint    string  `json:"keyHint,omitempty"`
	CreatedAt  string  `json:"createdAt"`
	UpdatedAt  string  `json:"updatedAt"`
}

// PresetView is a preset plus whether the user has configured it.
type PresetView struct {
	providercatalog.Preset
	Configured bool `json:"configured"`
}

// TaskRoute is the routing default for a task type.
type TaskRoute struct {
	Task       string  `json:"task"`
	ProviderID string  `json:"providerId"`
	ModelID    *string `json:"modelId,omitempty"`
	VoiceID    *string `json:"voiceId,omitempty"`
	UpdatedAt  string  `json:"updatedAt,omitempty"`
}

// Service manages provider configs and task routing.
type Service struct {
	db *store.DB
}

// New creates a provider config service.
func New(db *store.DB) *Service {
	return &Service{db: db}
}

// keyID returns the keychain credential id for a provider config.
func keyID(configID string) string {
	return "provider-key-" + configID
}

// List returns all provider configs.
func (s *Service) List() ([]ProviderConfig, error) {
	rows, err := s.db.Query(`
		SELECT id, provider_id, base_url, chat_model, stt_model, tts_model, tts_voice,
		       is_enabled, has_key, key_hint, created_at, updated_at
		FROM provider_configs ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("list provider configs: %w", err)
	}
	defer rows.Close()

	var configs []ProviderConfig
	for rows.Next() {
		var c ProviderConfig
		var chatModel, sttModel, ttsModel, ttsVoice sql.NullString
		var isEnabled, hasKey int
		if err := rows.Scan(&c.ID, &c.ProviderID, &c.BaseURL, &chatModel, &sttModel, &ttsModel, &ttsVoice,
			&isEnabled, &hasKey, &c.KeyHint, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.IsEnabled = isEnabled == 1
		c.HasKey = hasKey == 1
		if chatModel.Valid {
			c.ChatModel = &chatModel.String
		}
		if sttModel.Valid {
			c.STTModel = &sttModel.String
		}
		if ttsModel.Valid {
			c.TTSModel = &ttsModel.String
		}
		if ttsVoice.Valid {
			c.TTSVoice = &ttsVoice.String
		}
		configs = append(configs, c)
	}
	return configs, rows.Err()
}

// Get returns a provider config by ID.
func (s *Service) Get(id string) (*ProviderConfig, error) {
	row := s.db.QueryRow(`
		SELECT id, provider_id, base_url, chat_model, stt_model, tts_model, tts_voice,
		       is_enabled, has_key, key_hint, created_at, updated_at
		FROM provider_configs WHERE id = ?
	`, id)
	var c ProviderConfig
	var chatModel, sttModel, ttsModel, ttsVoice sql.NullString
	var isEnabled, hasKey int
	if err := row.Scan(&c.ID, &c.ProviderID, &c.BaseURL, &chatModel, &sttModel, &ttsModel, &ttsVoice,
		&isEnabled, &hasKey, &c.KeyHint, &c.CreatedAt, &c.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get provider config %q: %w", id, err)
	}
	c.IsEnabled = isEnabled == 1
	c.HasKey = hasKey == 1
	if chatModel.Valid {
		c.ChatModel = &chatModel.String
	}
	if sttModel.Valid {
		c.STTModel = &sttModel.String
	}
	if ttsModel.Valid {
		c.TTSModel = &ttsModel.String
	}
	if ttsVoice.Valid {
		c.TTSVoice = &ttsVoice.String
	}
	return &c, nil
}

// CreateInput is the input for creating a provider config.
type CreateInput struct {
	ProviderID string  `json:"providerId"`
	BaseURL    string  `json:"baseUrl"`
	APIKey     string  `json:"apiKey,omitempty"` // never stored in SQLite; goes to keychain
	ChatModel  *string `json:"chatModel,omitempty"`
	STTModel   *string `json:"sttModel,omitempty"`
	TTSModel   *string `json:"ttsModel,omitempty"`
	TTSVoice   *string `json:"ttsVoice,omitempty"`
	IsEnabled  bool    `json:"isEnabled"`
}

// Create creates a provider config and stores the API key in the keychain.
func (s *Service) Create(in CreateInput) (*ProviderConfig, error) {
	preset := providercatalog.ByID(in.ProviderID)
	if preset == nil {
		return nil, fmt.Errorf("unknown provider id: %s", in.ProviderID)
	}
	baseURL := normalizeBaseURL(in.BaseURL)
	if baseURL == "" {
		// Fall back to the preset's default endpoint when none is supplied.
		baseURL = normalizeBaseURL(preset.BaseURL)
	}
	if err := providercatalog.ValidateBaseURL(baseURL); err != nil {
		return nil, err
	}

	id := in.ProviderID
	// Only one config per provider_id (unique index enforces this).
	existing, err := s.Get(id)
	if err == nil && existing != nil {
		return nil, fmt.Errorf("provider %s is already configured", in.ProviderID)
	}

	keyHint := ""
	if in.APIKey != "" {
		if err := secrets.Set(keyID(id), in.APIKey); err != nil {
			return nil, fmt.Errorf("store API key: %w", err)
		}
		if len(in.APIKey) >= 4 {
			keyHint = in.APIKey[len(in.APIKey)-4:]
		}
	}

	now := nowISO()
	_, err = s.db.Exec(`
		INSERT INTO provider_configs (id, provider_id, base_url, chat_model, stt_model, tts_model, tts_voice,
		       is_enabled, has_key, key_hint, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, in.ProviderID, baseURL, in.ChatModel, in.STTModel, in.TTSModel, in.TTSVoice,
		boolToInt(in.IsEnabled), boolToInt(in.APIKey != ""), keyHint, now, now)
	if err != nil {
		// Rollback keychain write on DB failure.
		_ = secrets.Delete(keyID(id))
		return nil, fmt.Errorf("create provider config: %w", err)
	}

	return s.Get(id)
}

// UpdateInput is the input for updating a provider config.
type UpdateInput struct {
	APIKey    *string `json:"apiKey,omitempty"` // if non-nil, replaces key in keychain
	BaseURL   *string `json:"baseUrl,omitempty"`
	ChatModel *string `json:"chatModel,omitempty"`
	STTModel  *string `json:"sttModel,omitempty"`
	TTSModel  *string `json:"ttsModel,omitempty"`
	TTSVoice  *string `json:"ttsVoice,omitempty"`
	IsEnabled *bool   `json:"isEnabled,omitempty"`
}

// Update updates a provider config. The actual config ID equals the provider ID.
func (s *Service) Update(id string, in UpdateInput) (*ProviderConfig, error) {
	existing, err := s.Get(id)
	if err != nil {
		return nil, err
	}

	baseURL := existing.BaseURL
	if in.BaseURL != nil {
		nextBaseURL := normalizeBaseURL(*in.BaseURL)
		if nextBaseURL == "" {
			// Empty means "reset to the preset default endpoint".
			if preset := providercatalog.ByID(existing.ProviderID); preset != nil {
				nextBaseURL = normalizeBaseURL(preset.BaseURL)
			}
		}
		if err := providercatalog.ValidateBaseURL(nextBaseURL); err != nil {
			return nil, err
		}
		baseURL = nextBaseURL
	}

	// Preserve model/voice fields when the caller does not supply them.
	chatModel := existing.ChatModel
	if in.ChatModel != nil {
		chatModel = in.ChatModel
	}
	sttModel := existing.STTModel
	if in.STTModel != nil {
		sttModel = in.STTModel
	}
	ttsModel := existing.TTSModel
	if in.TTSModel != nil {
		ttsModel = in.TTSModel
	}
	ttsVoice := existing.TTSVoice
	if in.TTSVoice != nil {
		ttsVoice = in.TTSVoice
	}

	hasKey := existing.HasKey
	keyHint := existing.KeyHint
	if in.APIKey != nil {
		if *in.APIKey == "" {
			// Clear the key.
			_ = secrets.Delete(keyID(id))
			hasKey = false
			keyHint = ""
		} else {
			if err := secrets.Set(keyID(id), *in.APIKey); err != nil {
				return nil, fmt.Errorf("store API key: %w", err)
			}
			hasKey = true
			if len(*in.APIKey) >= 4 {
				keyHint = (*in.APIKey)[len(*in.APIKey)-4:]
			}
		}
	}

	now := nowISO()
	_, err = s.db.Exec(`
		UPDATE provider_configs
		SET base_url = ?, chat_model = ?, stt_model = ?, tts_model = ?, tts_voice = ?,
		    is_enabled = ?, has_key = ?, key_hint = ?, updated_at = ?
		WHERE id = ?
	`, baseURL, chatModel, sttModel, ttsModel, ttsVoice,
		boolToInt(optionalBool(in.IsEnabled, existing.IsEnabled)),
		boolToInt(hasKey), keyHint, now, id)
	if err != nil {
		return nil, fmt.Errorf("update provider config: %w", err)
	}

	return s.Get(id)
}

// Delete removes a provider config and its API key from the keychain.
func (s *Service) Delete(id string) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	_ = secrets.Delete(keyID(id))
	_, err := s.db.Exec("DELETE FROM provider_configs WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete provider config: %w", err)
	}
	// Drop task routes that point at the removed provider so routing falls
	// back to the next configured provider instead of failing later.
	_, _ = s.db.Exec("DELETE FROM task_routing WHERE provider_id = ?", id)
	return nil
}

// GetAPIKey returns the decrypted API key for a provider config. Callers must
// never log or return the value.
func (s *Service) GetAPIKey(id string) (string, error) {
	c, err := s.Get(id)
	if err != nil {
		return "", err
	}
	if !c.HasKey {
		return "", fmt.Errorf("no API key configured for provider %s", id)
	}
	return secrets.Get(keyID(id))
}

// Presets returns all presets with configured status.
func (s *Service) Presets() ([]PresetView, error) {
	configs, err := s.List()
	if err != nil {
		return nil, err
	}
	configured := make(map[string]bool)
	for _, c := range configs {
		configured[c.ProviderID] = true
	}
	var out []PresetView
	for _, p := range providercatalog.Presets() {
		out = append(out, PresetView{
			Preset:     p,
			Configured: configured[p.ID],
		})
	}
	return out, nil
}

// ListTaskRoutes returns all task routing defaults.
func (s *Service) ListTaskRoutes() ([]TaskRoute, error) {
	rows, err := s.db.Query(`SELECT task, provider_id, model_id, voice_id, updated_at FROM task_routing ORDER BY task`)
	if err != nil {
		return nil, fmt.Errorf("list task routes: %w", err)
	}
	defer rows.Close()

	var routes []TaskRoute
	for rows.Next() {
		var r TaskRoute
		var modelID, voiceID sql.NullString
		if err := rows.Scan(&r.Task, &r.ProviderID, &modelID, &voiceID, &r.UpdatedAt); err != nil {
			return nil, err
		}
		if modelID.Valid {
			r.ModelID = &modelID.String
		}
		if voiceID.Valid {
			r.VoiceID = &voiceID.String
		}
		routes = append(routes, r)
	}
	return routes, rows.Err()
}

// ProvidersForTask returns configured provider configs that support the given
// capability (e.g. CapSTT, CapTTS, CapChat, CapSTTStreaming), filtered to
// enabled providers that have an API key, in preset priority order.
func (s *Service) ProvidersForTask(capability string) ([]ProviderConfig, error) {
	configs, err := s.List()
	if err != nil {
		return nil, fmt.Errorf("list provider configs: %w", err)
	}

	var out []ProviderConfig
	for _, p := range providercatalog.Presets() {
		if !p.HasCapability(capability) {
			continue
		}
		for _, c := range configs {
			if c.ProviderID != p.ID {
				continue
			}
			if c.IsEnabled && c.HasKey {
				out = append(out, c)
			}
		}
	}
	return out, nil
}

// GetTaskRoute returns the routing default for a task type, or
// ErrRouteNotFound when none is configured.
func (s *Service) GetTaskRoute(task string) (*TaskRoute, error) {
	var r TaskRoute
	var modelID, voiceID sql.NullString
	err := s.db.QueryRow(`SELECT task, provider_id, model_id, voice_id, updated_at FROM task_routing WHERE task = ?`, task).
		Scan(&r.Task, &r.ProviderID, &modelID, &voiceID, &r.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrRouteNotFound
		}
		return nil, fmt.Errorf("get task route %q: %w", task, err)
	}
	if modelID.Valid {
		r.ModelID = &modelID.String
	}
	if voiceID.Valid {
		r.VoiceID = &voiceID.String
	}
	return &r, nil
}

// SetTaskRoute sets the routing default for a task type.
func (s *Service) SetTaskRoute(task, providerID string, modelID, voiceID *string) error {
	now := nowISO()
	_, err := s.db.Exec(`
		INSERT INTO task_routing (task, provider_id, model_id, voice_id, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(task) DO UPDATE SET
			provider_id = excluded.provider_id,
			model_id = excluded.model_id,
			voice_id = excluded.voice_id,
			updated_at = excluded.updated_at
	`, task, providerID, modelID, voiceID, now)
	if err != nil {
		return fmt.Errorf("set task route: %w", err)
	}
	return nil
}

// TestConnection checks that the provider is reachable and that the stored
// API key is accepted. It performs an authenticated models-list request
// against the provider's configured base URL. The returned message is safe to
// show in the UI; API keys are never included.
func (s *Service) TestConnection(ctx context.Context, id string) (string, error) {
	c, err := s.Get(id)
	if err != nil {
		return "", err
	}
	if !c.HasKey {
		return "", errors.New("no API key configured")
	}
	apiKey, err := secrets.Get(keyID(id))
	if err != nil {
		return "", fmt.Errorf("API key not retrievable from keychain: %w", err)
	}
	return testProviderConnection(ctx, c, apiKey)
}

func normalizeBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	return strings.TrimRight(raw, "/")
}

// OptionalBool returns def when b is nil, otherwise *b.
func optionalBool(b *bool, def bool) bool {
	if b != nil {
		return *b
	}
	return def
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nowISO() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}
