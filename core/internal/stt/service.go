package stt

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/providerconfig"
)

// SupportedProviders lists the providers with batch STT adapters, in the
// priority order used by the UI.
var SupportedProviders = []string{"groq", "openrouter", "openai", "deepgram", "elevenlabs", "custom"}

// Service resolves STT adapters from provider configs and exposes provider
// metadata over IPC. Adapters are created on demand so provider key/base URL
// changes take effect immediately.
type Service struct {
	providerCfg *providerconfig.Service
}

// NewService creates an STT service backed by provider configs.
func NewService(pc *providerconfig.Service) *Service {
	return &Service{providerCfg: pc}
}

// Adapter builds an adapter for the configured provider.
func (s *Service) Adapter(providerID string) (Adapter, error) {
	if strings.TrimSpace(providerID) == "" {
		return nil, ipc.Err(ipc.CodeBadRequest, "provider is required")
	}
	if s.providerCfg == nil {
		return nil, ipc.Err(ipc.CodeInternal, "provider config service is unavailable")
	}
	cfg, err := s.providerCfg.Get(providerID)
	if err != nil {
		if errors.Is(err, providerconfig.ErrNotFound) {
			return nil, ipc.Err(ipc.CodeNotFound, "provider is not configured: "+providerID)
		}
		return nil, ipc.Err(ipc.CodeInternal, "load provider config: "+err.Error())
	}
	if !cfg.IsEnabled {
		return nil, ipc.Err(ipc.CodeProviderUnavailable, "provider is disabled: "+providerID)
	}
	if !cfg.HasKey {
		return nil, ipc.Err(ipc.CodeProviderUnavailable, "no API key is configured for provider: "+providerID)
	}
	return NewAdapter(providerID, *cfg, s.providerCfg)
}

// Transcribe runs a batch transcription against the configured provider.
func (s *Service) Transcribe(ctx context.Context, providerID string, req Request) (Result, error) {
	adapter, err := s.Adapter(providerID)
	if err != nil {
		return Result{}, err
	}
	return adapter.Transcribe(ctx, req)
}

// Limits returns STT metadata for a provider.
func (s *Service) Limits(providerID string) Limits {
	return LimitsFor(providerID)
}

// limitsInput is the optional input for stt.limits.
type limitsInput struct {
	Provider string `json:"provider,omitempty"`
}

// RegisterHandlers registers STT IPC handlers on the router.
func (s *Service) RegisterHandlers(router *ipc.Router) {
	router.Handle("stt.limits", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p limitsInput
		if len(params) > 0 {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, ipc.Err(ipc.CodeBadRequest, "invalid stt.limits parameters")
			}
		}
		if provider := strings.TrimSpace(p.Provider); provider != "" {
			return map[string]any{"limits": LimitsFor(provider)}, nil
		}
		providers := make([]Limits, 0, len(SupportedProviders))
		for _, id := range SupportedProviders {
			providers = append(providers, LimitsFor(id))
		}
		return map[string]any{"providers": providers}, nil
	})
}
