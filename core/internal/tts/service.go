package tts

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/paths"
	"github.com/ainote/ainote/core/internal/providerconfig"
)

// AdapterFactory resolves an adapter for a provider id.
type AdapterFactory func(providerID string) (Adapter, error)

// Service synthesizes speech through provider adapters and caches the audio
// by request hash in the local cache directory.
type Service struct {
	providerCfg    *providerconfig.Service
	cache          *Cache
	adapterFactory AdapterFactory
}

// SetAdapterFactory overrides how adapters are resolved (tests/embedding).
// Passing nil restores the default provider-config based resolution.
func (s *Service) SetAdapterFactory(fn AdapterFactory) {
	s.adapterFactory = fn
}

func (s *Service) adapterFor(providerID string) (Adapter, error) {
	if s.adapterFactory != nil {
		return s.adapterFactory(providerID)
	}
	return s.Adapter(providerID)
}

// NewService creates a TTS service using the default local cache directory
// (cleanup runs at construction).
func NewService(pc *providerconfig.Service) (*Service, error) {
	dir, err := paths.TTSCacheDir()
	if err != nil {
		return nil, err
	}
	cache, err := NewCache(dir)
	if err != nil {
		return nil, err
	}
	return NewServiceWithCache(pc, cache), nil
}

// NewServiceWithCache creates a TTS service with an explicit cache (tests).
func NewServiceWithCache(pc *providerconfig.Service, cache *Cache) *Service {
	return &Service{providerCfg: pc, cache: cache}
}

// Cache returns the asset cache.
func (s *Service) Cache() *Cache { return s.cache }

// SynthesizeInput is the input for tts.synthesize and Service.Synthesize.
type SynthesizeInput struct {
	Provider string  `json:"provider"`
	Model    string  `json:"model"`
	Voice    string  `json:"voice"`
	Text     string  `json:"text"`
	Format   string  `json:"format,omitempty"`
	Speed    float64 `json:"speed,omitempty"`
}

// SynthesizeOutput is returned by tts.synthesize. It contains no audio bytes;
// callers fetch the audio via assets.readChunk.
type SynthesizeOutput struct {
	AssetID  string `json:"assetId"`
	MimeType string `json:"mimeType"`
	Ext      string `json:"ext"`
	Format   string `json:"format"`
	Bytes    int64  `json:"bytes"`
	SHA256   string `json:"sha256"`
	Cached   bool   `json:"cached"`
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

func normalizeInput(in SynthesizeInput) (SynthesizeInput, error) {
	in.Provider = strings.ToLower(strings.TrimSpace(in.Provider))
	in.Model = strings.TrimSpace(in.Model)
	in.Voice = strings.TrimSpace(in.Voice)
	in.Text = strings.TrimSpace(in.Text)
	in.Format = NormalizeFormat(in.Format)
	if in.Provider == "" {
		return in, ipc.Err(ipc.CodeBadRequest, "provider is required")
	}
	if in.Model == "" {
		return in, ipc.Err(ipc.CodeBadRequest, "model is required")
	}
	if in.Voice == "" {
		return in, ipc.Err(ipc.CodeBadRequest, "voice is required")
	}
	if in.Text == "" {
		return in, ipc.Err(ipc.CodeBadRequest, "text is required")
	}
	if len(in.Text) > 20000 {
		return in, ipc.Err(ipc.CodeBadRequest, "text is too long (maximum 20000 characters per request)")
	}
	if !IsSupportedFormat(in.Format) {
		return in, ipc.Err(ipc.CodeUnsupported, "unsupported audio format: "+in.Format)
	}
	if in.Speed != 0 && (in.Speed < 0.25 || in.Speed > 4.0) {
		return in, ipc.Err(ipc.CodeBadRequest, "speed must be between 0.25 and 4.0")
	}
	return in, nil
}

// AssetIDFor computes the content-addressed asset id for a normalized request.
// Only request parameters are hashed; no API key or base URL is involved.
func AssetIDFor(in SynthesizeInput) string {
	h := sha256.New()
	parts := []string{
		in.Provider,
		in.Model,
		in.Voice,
		NormalizeFormat(in.Format),
		strconv.FormatFloat(in.Speed, 'f', -1, 64),
		strings.TrimSpace(in.Text),
	}
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Synthesize returns a cached asset when available, otherwise calls the
// provider and stores the audio in the cache.
func (s *Service) Synthesize(ctx context.Context, in SynthesizeInput) (SynthesizeOutput, error) {
	norm, err := normalizeInput(in)
	if err != nil {
		return SynthesizeOutput{}, err
	}
	if s.cache == nil {
		return SynthesizeOutput{}, ipc.Err(ipc.CodeInternal, "TTS cache is unavailable")
	}

	id := AssetIDFor(norm)
	if meta, statErr := s.cache.Stat(id); statErr == nil {
		return SynthesizeOutput{
			AssetID:  meta.ID,
			MimeType: meta.MimeType,
			Ext:      meta.Ext,
			Format:   meta.Format,
			Bytes:    meta.Bytes,
			SHA256:   meta.SHA256,
			Cached:   true,
		}, nil
	}

	adapter, err := s.adapterFor(norm.Provider)
	if err != nil {
		return SynthesizeOutput{}, err
	}
	res, err := adapter.Synthesize(ctx, Request{
		Text:   norm.Text,
		Model:  norm.Model,
		Voice:  norm.Voice,
		Format: norm.Format,
		Speed:  norm.Speed,
	})
	if err != nil {
		return SynthesizeOutput{}, err
	}

	meta, err := s.cache.Put(id, res.Audio, res.MimeType, res.Ext, res.Format)
	if err != nil {
		return SynthesizeOutput{}, err
	}
	return SynthesizeOutput{
		AssetID:  meta.ID,
		MimeType: meta.MimeType,
		Ext:      meta.Ext,
		Format:   meta.Format,
		Bytes:    meta.Bytes,
		SHA256:   meta.SHA256,
		Cached:   false,
	}, nil
}

// RegisterHandlers registers TTS and asset IPC handlers on the router.
func (s *Service) RegisterHandlers(router *ipc.Router) {
	router.Handle("tts.synthesize", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var in SynthesizeInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid tts.synthesize parameters")
		}
		out, err := s.Synthesize(ctx, in)
		if err != nil {
			return nil, asIPCError(err)
		}
		return out, nil
	})

	router.Handle("assets.stat", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			AssetID string `json:"assetId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid assets.stat parameters")
		}
		meta, err := s.cache.Stat(p.AssetID)
		if err != nil {
			return nil, asIPCError(err)
		}
		return map[string]any{"asset": meta}, nil
	})

	router.Handle("assets.readChunk", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			AssetID string `json:"assetId"`
			Offset  int64  `json:"offset"`
			Length  int64  `json:"length"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid assets.readChunk parameters")
		}
		chunk, err := s.cache.ReadChunk(p.AssetID, p.Offset, p.Length)
		if err != nil {
			return nil, asIPCError(err)
		}
		return map[string]any{
			"chunk": map[string]any{
				"assetId":    chunk.AssetID,
				"mimeType":   chunk.MimeType,
				"data":       base64.StdEncoding.EncodeToString(chunk.Data),
				"offset":     chunk.Offset,
				"length":     chunk.Length,
				"nextOffset": chunk.NextOffset,
				"eof":        chunk.EOF,
				"totalBytes": chunk.TotalBytes,
			},
		}, nil
	})

	router.Handle("assets.export", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			AssetID string `json:"assetId"`
			Path    string `json:"path"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid assets.export parameters")
		}
		n, err := s.cache.Export(p.AssetID, p.Path)
		if err != nil {
			return nil, asIPCError(err)
		}
		return map[string]any{"assetId": p.AssetID, "path": p.Path, "bytes": n}, nil
	})

	router.Handle("assets.delete", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			AssetID string `json:"assetId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid assets.delete parameters")
		}
		if err := s.cache.Delete(p.AssetID); err != nil {
			return nil, asIPCError(err)
		}
		return map[string]any{"assetId": p.AssetID, "deleted": true}, nil
	})

	router.Handle("voices.list", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			Provider string `json:"provider"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid voices.list parameters")
		}
		if strings.TrimSpace(p.Provider) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "provider is required")
		}
		adapter, err := s.adapterFor(p.Provider)
		if err != nil {
			return nil, asIPCError(err)
		}
		vl, ok := adapter.(VoiceLister)
		if !ok {
			return map[string]any{"provider": p.Provider, "voices": []Voice{}}, nil
		}
		voices, err := vl.Voices(ctx)
		if err != nil {
			return nil, asIPCError(err)
		}
		if voices == nil {
			voices = []Voice{}
		}
		return map[string]any{"provider": p.Provider, "voices": voices}, nil
	})

	router.Handle("tts.cache.clear", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		if s.cache == nil {
			return nil, ipc.Err(ipc.CodeInternal, "TTS cache is unavailable")
		}
		if err := s.cache.ClearAll(); err != nil {
			return nil, asIPCError(err)
		}
		return map[string]any{"cleared": true}, nil
	})
}

func asIPCError(err error) *ipc.Error {
	if errors.Is(err, ErrAssetNotFound) {
		return ipc.Err(ipc.CodeNotFound, "asset not found")
	}
	var ipcErr *ipc.Error
	if errors.As(err, &ipcErr) {
		return ipcErr
	}
	return ipc.Err(ipc.CodeInternal, err.Error())
}
