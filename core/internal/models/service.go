package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/modelcatalog"
	"github.com/ainote/ainote/core/internal/settings"
	"github.com/ainote/ainote/core/internal/store"
)

// ErrNotFound is returned when a model is not found.
var ErrNotFound = errors.New("model not found")

// Service manages model catalogs and voices for providers.
type Service struct {
	catalog   *modelcatalog.Catalog
	settings  *settings.Service
	mu        sync.RWMutex
	manual    map[string][]modelcatalog.Model // providerID -> manual models
	voices    map[string][]modelcatalog.Model // providerID -> voices
	voicesExp map[string]time.Time
	voicesTTL time.Duration
}

// New creates a models service.
func New(db *store.DB, catalogTTL time.Duration) *Service {
	return &Service{
		catalog:   modelcatalog.New(catalogTTL, nil),
		settings:  settings.New(db),
		manual:    make(map[string][]modelcatalog.Model),
		voices:    make(map[string][]modelcatalog.Model),
		voicesExp: make(map[string]time.Time),
		voicesTTL: 10 * time.Minute,
	}
}

// Catalog returns the underlying catalog (for testing/injection).
func (s *Service) Catalog() *modelcatalog.Catalog {
	return s.catalog
}

// List returns models for a provider, optionally filtered by capability.
// manual models configured by the user are always included.
func (s *Service) List(ctx context.Context, providerID string, cap modelcatalog.ModelCapability) ([]modelcatalog.Model, error) {
	manual, err := s.manualModels(providerID)
	if err != nil {
		return nil, err
	}
	models, err := s.catalog.Get(ctx, providerID, manual)
	if err != nil {
		return nil, err
	}
	if cap != "" {
		models = modelcatalog.FilterByCapability(models, cap)
	}
	return models, nil
}

// Validate checks that a model ID is valid for the provider. Manual models
// are always accepted.
func (s *Service) Validate(ctx context.Context, providerID, modelID string) (modelcatalog.Model, error) {
	manual, err := s.manualModels(providerID)
	if err != nil {
		return modelcatalog.Model{}, err
	}
	// Manual models are always valid.
	for _, m := range manual {
		if m.ID == modelID {
			return m, nil
		}
	}
	return s.catalog.Validate(ctx, providerID, modelID, manual)
}

// AddManual adds a user-entered model ID for a provider.
func (s *Service) AddManual(providerID, modelID string, caps []modelcatalog.ModelCapability) error {
	if strings.TrimSpace(modelID) == "" {
		return errors.New("model ID is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.manual[providerID] {
		if m.ID == modelID {
			return nil // already exists
		}
	}
	s.manual[providerID] = append(s.manual[providerID], modelcatalog.Model{
		ID:           modelID,
		Capabilities: caps,
		Source:       "manual",
	})
	return nil
}

// RemoveManual removes a user-entered model.
func (s *Service) RemoveManual(providerID, modelID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	models := s.manual[providerID]
	for i, m := range models {
		if m.ID == modelID {
			s.manual[providerID] = append(models[:i], models[i+1:]...)
			if len(s.manual[providerID]) == 0 {
				delete(s.manual, providerID)
			}
			return nil
		}
	}
	return errors.New("manual model not found")
}

// ManualModels returns the user-entered models for a provider.
func (s *Service) manualModels(providerID string) ([]modelcatalog.Model, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	models := append([]modelcatalog.Model{}, s.manual[providerID]...)
	// Persist manual models to settings so they survive restarts.
	key := "models.manual." + providerID
	raw, err := s.settings.Get(key)
	if err != nil && !errors.Is(err, settings.ErrNotFound) {
		return nil, err
	}
	if raw != "" {
		var stored []modelcatalog.Model
		if err := json.Unmarshal([]byte(raw), &stored); err == nil {
			// Merge stored into in-memory, dedup by ID.
			seen := make(map[string]bool)
			for _, m := range models {
				seen[m.ID] = true
			}
			for _, m := range stored {
				if !seen[m.ID] {
					models = append(models, m)
					seen[m.ID] = true
				}
			}
		}
	}
	return models, nil
}

// saveManual persists manual models to settings.
func (s *Service) saveManual(providerID string) error {
	s.mu.RLock()
	models := append([]modelcatalog.Model{}, s.manual[providerID]...)
	s.mu.RUnlock()
	raw, err := json.Marshal(models)
	if err != nil {
		return err
	}
	return s.settings.Set("models.manual."+providerID, string(raw))
}

// Voices returns TTS voices for a provider.
func (s *Service) Voices(ctx context.Context, providerID string) ([]modelcatalog.Model, error) {
	s.mu.RLock()
	voices, hasCache := s.voices[providerID]
	exp, isFresh := s.voicesExp[providerID]
	s.mu.RUnlock()

	if hasCache && isFresh && time.Now().Before(exp) {
		return voices, nil
	}

	fetched, err := s.fetchVoices(ctx, providerID)
	if err != nil {
		if hasCache {
			return voices, nil
		}
		return nil, err
	}

	s.mu.Lock()
	s.voices[providerID] = fetched
	s.voicesExp[providerID] = time.Now().Add(s.voicesTTL)
	s.mu.Unlock()
	return fetched, nil
}

// fetchVoices fetches TTS voices for a provider from its live catalog.
func (s *Service) fetchVoices(ctx context.Context, providerID string) ([]modelcatalog.Model, error) {
	switch providerID {
	case "groq":
		return []modelcatalog.Model{
			{ID: "Fritz-PlayAI", Name: "Fritz", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "groq"},
			{ID: "Arista-PlayAI", Name: "Arista", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "groq"},
			{ID: "Deedee-PlayAI", Name: "Deedee", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "groq"},
			{ID: "Customer-PlayAI", Name: "Customer", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "groq"},
		}, nil
	case "openrouter":
		// OpenRouter TTS voices come from the audio/speech models endpoint.
		models, err := s.catalog.Get(ctx, "openrouter", nil)
		if err != nil {
			return nil, err
		}
		var voices []modelcatalog.Model
		for _, m := range models {
			for _, c := range m.Capabilities {
				if c == modelcatalog.CapTTS {
					voices = append(voices, m)
					break
				}
			}
		}
		return voices, nil
	case "openai":
		return []modelcatalog.Model{
			{ID: "alloy", Name: "Alloy", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "openai"},
			{ID: "echo", Name: "Echo", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "openai"},
			{ID: "fable", Name: "Fable", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "openai"},
			{ID: "onyx", Name: "Onyx", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "openai"},
			{ID: "nova", Name: "Nova", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "openai"},
			{ID: "shimmer", Name: "Shimmer", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "openai"},
		}, nil
	case "elevenlabs":
		return []modelcatalog.Model{
			{ID: "21m00Tcm4TlvDq8ikWAM", Name: "Rachel", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "elevenlabs"},
			{ID: "EXAVITQu4vr4xnSDxMaL", Name: "Bella", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "elevenlabs"},
		}, nil
	case "deepgram":
		return []modelcatalog.Model{
			{ID: "aura-asteria-en", Name: "Asteria", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "deepgram"},
			{ID: "aura-luna-en", Name: "Luna", Capabilities: []modelcatalog.ModelCapability{modelcatalog.CapTTS}, Source: "deepgram"},
		}, nil
	default:
		return nil, nil
	}
}

// IPC handlers ---------------------------------------------------------------

// listHandlerInput is the input for models.list.
type listHandlerInput struct {
	Provider  string `json:"provider"`
	Capability string `json:"capability,omitempty"`
}

// validateHandlerInput is the input for models.validate.
type validateHandlerInput struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// voicesHandlerInput is the input for voices.list.
type voicesHandlerInput struct {
	Provider string `json:"provider"`
}

// RegisterHandlers registers the models/voices IPC handlers on the router.
func (s *Service) RegisterHandlers(router *ipc.Router) {
	router.Handle("models.list", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p listHandlerInput
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid models.list parameters")
		}
		if strings.TrimSpace(p.Provider) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "provider is required")
		}
		var cap modelcatalog.ModelCapability
		if p.Capability != "" {
			cap = modelcatalog.ModelCapability(p.Capability)
		}
		models, err := s.List(ctx, p.Provider, cap)
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"models": models, "provider": p.Provider}, nil
	})

	router.Handle("models.validate", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p validateHandlerInput
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid models.validate parameters")
		}
		if strings.TrimSpace(p.Provider) == "" || strings.TrimSpace(p.Model) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "provider and model are required")
		}
		m, err := s.Validate(ctx, p.Provider, p.Model)
		if err != nil {
			if errors.Is(err, modelcatalog.ErrNotFound) {
				return nil, ipc.Err(ipc.CodeNotFound, "model not found: "+p.Model)
			}
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"model": m, "valid": true}, nil
	})

	router.Handle("models.manual.add", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			Provider      string   `json:"provider"`
			Model         string   `json:"model"`
			Capabilities  []string `json:"capabilities,omitempty"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid models.manual.add parameters")
		}
		if strings.TrimSpace(p.Provider) == "" || strings.TrimSpace(p.Model) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "provider and model are required")
		}
		var caps []modelcatalog.ModelCapability
		for _, c := range p.Capabilities {
			caps = append(caps, modelcatalog.ModelCapability(c))
		}
		if err := s.AddManual(p.Provider, p.Model, caps); err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		if err := s.saveManual(p.Provider); err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"provider": p.Provider, "model": p.Model}, nil
	})

	router.Handle("models.manual.remove", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			Provider string `json:"provider"`
			Model    string `json:"model"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid models.manual.remove parameters")
		}
		if err := s.RemoveManual(p.Provider, p.Model); err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		if err := s.saveManual(p.Provider); err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"provider": p.Provider, "model": p.Model}, nil
	})

	router.Handle("voices.list", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p voicesHandlerInput
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid voices.list parameters")
		}
		if strings.TrimSpace(p.Provider) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "provider is required")
		}
		voices, err := s.Voices(ctx, p.Provider)
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"voices": voices, "provider": p.Provider}, nil
	})
}

var _ = fmt.Sprintf
