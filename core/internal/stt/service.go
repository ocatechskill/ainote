package stt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ainote/ainote/core/internal/audio"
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
// When the audio exceeds the provider's MaxUploadBytes, the WAV is split into
// chunks, each chunk is transcribed, and transcripts are merged with overlap
// deduplication.
func (s *Service) Transcribe(ctx context.Context, providerID string, req Request) (Result, error) {
	adapter, err := s.Adapter(providerID)
	if err != nil {
		return Result{}, err
	}

	limits := adapter.Limits()
	if limits.MaxUploadBytes > 0 && int64(len(req.Audio)) > limits.MaxUploadBytes {
		return s.transcribeSplit(ctx, adapter, req, limits.MaxUploadBytes)
	}
	return adapter.Transcribe(ctx, req)
}

// transcribeSplit splits a WAV that exceeds the provider's upload limit into
// chunks, transcribes each chunk, and merges the transcripts.
func (s *Service) transcribeSplit(ctx context.Context, adapter Adapter, req Request, maxUploadBytes int64) (Result, error) {
	pcm, info, err := audio.DecodePCM16WAV(req.Audio)
	if err != nil {
		return Result{}, ipc.Err(ipc.CodeDecode, "decode WAV for splitting: "+err.Error())
	}

	// Each WAV chunk has a 44-byte header; reserve headroom.
	maxPayloadBytes := maxUploadBytes - 44
	if maxPayloadBytes <= 0 {
		return Result{}, ipc.Err(ipc.CodeFileTooLarge, "provider upload limit too small for WAV header overhead")
	}

	// PCM16 mono at 16 kHz = 2 bytes per frame, 32000 bytes/sec.
	bytesPerSec := int64(info.SampleRate * info.Channels * 2)
	if bytesPerSec <= 0 {
		return Result{}, ipc.Err(ipc.CodeInternal, "invalid PCM info: zero bytes per second")
	}

	// Target chunk duration: 30 seconds (fits well within most limits).
	chunkSecs := int64(30)
	chunkBytes := bytesPerSec * chunkSecs
	if chunkBytes > maxPayloadBytes {
		chunkBytes = maxPayloadBytes
	}
	// Round down to frame boundary.
	frameSize := int64(info.Channels * 2)
	chunkBytes = (chunkBytes / frameSize) * frameSize
	if chunkBytes <= 0 {
		return Result{}, ipc.Err(ipc.CodeFileTooLarge, "audio frame is larger than provider upload limit")
	}

	var chunks [][]byte
	for off := int64(0); off < int64(len(pcm)); off += chunkBytes {
		end := off + chunkBytes
		if end > int64(len(pcm)) {
			end = int64(len(pcm))
		}
		chunkPCM := pcm[off:end]
		chunkWAV := audio.BuildCanonicalWAV(chunkPCM)
		chunks = append(chunks, chunkWAV)
	}

	if len(chunks) == 0 {
		return Result{}, ipc.Err(ipc.CodeInternal, "no chunks produced from split WAV")
	}

	var texts []string
	var combined Result
	first := true
	for i, chunkWAV := range chunks {
		chunkReq := req
		chunkReq.Audio = chunkWAV
		chunkReq.Filename = fmt.Sprintf("chunk-%02d.wav", i+1)

		chunkRes, err := adapter.Transcribe(ctx, chunkReq)
		if err != nil {
			// If a single chunk fails, return the error so the caller can retry
			// or fall back. Already-transcribed chunks are not lost; the WAV
			// is preserved on disk for recovery.
			return Result{}, err
		}
		if first {
			combined = chunkRes
			first = false
		} else {
			// Merge segments and duration from subsequent chunks.
			combined.Segments = append(combined.Segments, chunkRes.Segments...)
			combined.DurationMs += chunkRes.DurationMs
		}
		texts = append(texts, chunkRes.Text)
	}

	combined.Text = audio.MergeOverlaps(texts)
	combined.Provider = adapter.ProviderID()
	combined.Model = req.Model
	return combined, nil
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
