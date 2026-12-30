package modelcatalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// ModelCapability is what a model can do.
type ModelCapability string

const (
	CapChat ModelCapability = "chat"
	CapSTT  ModelCapability = "stt"
	CapTTS  ModelCapability = "tts"
)

// Model is a single discovered model.
type Model struct {
	ID           string            `json:"id"`
	Name         string            `json:"name,omitempty"`
	Capabilities []ModelCapability `json:"capabilities"`
	Source       string            `json:"source"` // preset id or "manual"
	ContextLen   int               `json:"contextLen,omitempty"`
}

// Catalog is a thread-safe model cache with TTL.
type Catalog struct {
	mu      sync.RWMutex
	models  map[string][]Model // key = provider id
	expires map[string]time.Time
	ttl     time.Duration
	client  *http.Client
}

// New creates a catalog with the given TTL and HTTP client.
func New(ttl time.Duration, client *http.Client) *Catalog {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &Catalog{
		models:  make(map[string][]Model),
		expires: make(map[string]time.Time),
		ttl:     ttl,
		client:  client,
	}
}

// Get returns the cached models for a provider, fetching from the live API
// if the cache is missing or expired. Manual models are always included.
func (c *Catalog) Get(ctx context.Context, providerID string, manualModels []Model) ([]Model, error) {
	c.mu.RLock()
	models, hasCache := c.models[providerID]
	exp, isFresh := c.expires[providerID]
	c.mu.RUnlock()

	if hasCache && isFresh && time.Now().Before(exp) {
		return append(models, manualModels...), nil
	}

	// Fetch live.
	fetched, err := c.fetchProviderModels(ctx, providerID)
	if err != nil {
		// On failure, return stale cache if available, otherwise manual only.
		if hasCache {
			return append(models, manualModels...), nil
		}
		return manualModels, nil
	}

	// Merge with manual models (manual takes precedence by ID).
	merged := mergeModels(fetched, manualModels)

	c.mu.Lock()
	c.models[providerID] = merged
	c.expires[providerID] = time.Now().Add(c.ttl)
	c.mu.Unlock()

	return merged, nil
}

// fetchProviderModels discovers models from a provider's live API.
func (c *Catalog) fetchProviderModels(ctx context.Context, providerID string) ([]Model, error) {
	switch providerID {
	case "groq":
		// Groq has no TTS models as of 2026-12-30 (PlayAI TTS decommissioned).
		return c.fetchOpenAICompatible(ctx, "https://api.groq.com/openai/v1/models", "groq", []ModelCapability{CapChat, CapSTT})
	case "openrouter":
		return c.fetchOpenRouter(ctx)
	case "nvidia":
		return c.fetchOpenAICompatible(ctx, "https://integrate.api.nvidia.com/v1/models", "nvidia", []ModelCapability{CapChat})
	case "openai":
		return c.fetchOpenAICompatible(ctx, "https://api.openai.com/v1/models", "openai", []ModelCapability{CapChat, CapSTT, CapTTS})
	case "gemini":
		return c.fetchGemini(ctx)
	case "anthropic":
		return c.fetchAnthropic(ctx)
	case "custom":
		// Custom providers are configured by the user; no live catalog.
		return nil, nil
	default:
		return nil, fmt.Errorf("no model discovery for provider %q", providerID)
	}
}

// fetchOpenAICompatible fetches /models from an OpenAI-compatible endpoint.
func (c *Catalog) fetchOpenAICompatible(ctx context.Context, urlStr, provider string, caps []ModelCapability) ([]Model, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "AINote-Catalog/0.1")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("parse models: %w", err)
	}

	var models []Model
	for _, m := range out.Data {
		if m.ID == "" {
			continue
		}
		models = append(models, Model{
			ID:           m.ID,
			Capabilities: caps,
			Source:       provider,
		})
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}

// fetchOpenRouter fetches /models and the audio catalogs from OpenRouter.
func (c *Catalog) fetchOpenRouter(ctx context.Context) ([]Model, error) {
	models, err := c.fetchOpenAICompatible(ctx, "https://openrouter.ai/api/v1/models", "openrouter", []ModelCapability{CapChat})
	if err != nil {
		return nil, err
	}

	// Add STT models from the audio catalog.
	sttModels, err := c.fetchOpenRouterAudio(ctx, "https://openrouter.ai/api/v1/audio/transcriptions/models", CapSTT)
	if err == nil {
		models = append(models, sttModels...)
	}

	// Add TTS models from the audio catalog.
	ttsModels, err := c.fetchOpenRouterAudio(ctx, "https://openrouter.ai/api/v1/audio/speech/models", CapTTS)
	if err == nil {
		models = append(models, ttsModels...)
	}

	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}

// fetchOpenRouterAudio fetches an OpenRouter audio catalog endpoint.
func (c *Catalog) fetchOpenRouterAudio(ctx context.Context, urlStr string, cap ModelCapability) ([]Model, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "AINote-Catalog/0.1")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("parse audio models: %w", err)
	}

	var models []Model
	for _, m := range out.Data {
		if m.ID == "" {
			continue
		}
		models = append(models, Model{
			ID:           m.ID,
			Capabilities: []ModelCapability{cap},
			Source:       "openrouter",
		})
	}
	return models, nil
}

// fetchGemini discovers Gemini chat models via /v1beta/models.
func (c *Catalog) fetchGemini(ctx context.Context) ([]Model, error) {
	return c.fetchOpenAICompatible(ctx, "https://generativelanguage.googleapis.com/v1beta/models", "gemini", []ModelCapability{CapChat})
}

// fetchAnthropic discovers Anthropic models via /v1/models.
func (c *Catalog) fetchAnthropic(ctx context.Context) ([]Model, error) {
	return c.fetchOpenAICompatible(ctx, "https://api.anthropic.com/v1/models", "anthropic", []ModelCapability{CapChat})
}

// mergeModels merges fetched models with manual models, deduplicating by ID.
func mergeModels(fetched, manual []Model) []Model {
	seen := make(map[string]bool)
	var out []Model
	for _, m := range fetched {
		if !seen[m.ID] {
			seen[m.ID] = true
			out = append(out, m)
		}
	}
	for _, m := range manual {
		if !seen[m.ID] {
			seen[m.ID] = true
			out = append(out, m)
		}
	}
	return out
}

// FilterByCapability returns models that support the given capability.
func FilterByCapability(models []Model, cap ModelCapability) []Model {
	var out []Model
	for _, m := range models {
		for _, c := range m.Capabilities {
			if c == cap {
				out = append(out, m)
				break
			}
		}
	}
	return out
}

// Search returns models whose ID or name contains the query (case-insensitive).
func Search(models []Model, query string) []Model {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return models
	}
	var out []Model
	for _, m := range models {
		if strings.Contains(strings.ToLower(m.ID), q) || strings.Contains(strings.ToLower(m.Name), q) {
			out = append(out, m)
		}
	}
	return out
}

// ErrNotFound is returned when a model is not in the catalog.
var ErrNotFound = errors.New("model not in catalog")

// Validate checks that a model ID exists in the catalog for the given provider.
func (c *Catalog) Validate(ctx context.Context, providerID string, modelID string, manualModels []Model) (Model, error) {
	models, err := c.Get(ctx, providerID, manualModels)
	if err != nil {
		return Model{}, err
	}
	for _, m := range models {
		if m.ID == modelID {
			return m, nil
		}
	}
	return Model{}, ErrNotFound
}
