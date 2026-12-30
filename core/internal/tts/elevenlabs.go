package tts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/logging"
	"github.com/ainote/ainote/core/internal/providerconfig"
)

// ElevenLabsAdapter implements Adapter for ElevenLabs text-to-speech API
// (https://developers.elevenlabs.io/docs/api-reference/text-to-speech).
//
// POST https://api.elevenlabs.io/v1/text-to-speech/{voice_id} with JSON body
// { "text": "...", "model_id": "...", "voice_settings": {...} } and
// xi-api-key: <key> header.
// Response: audio bytes (MP3 by default).
type ElevenLabsAdapter struct {
	providerID string
	baseURL    string
	apiKey     string
	client     *http.Client
}

// NewElevenLabsAdapter creates an ElevenLabs TTS adapter.
func NewElevenLabsAdapter(providerID string, cfg providerconfig.ProviderConfig, pc *providerconfig.Service) (*ElevenLabsAdapter, error) {
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.elevenlabs.io"
	}
	apiKey := ""
	if cfg.HasKey {
		if pc == nil {
			return nil, fmt.Errorf("retrieve API key: provider config service is unavailable")
		}
		k, err := pc.GetAPIKey(providerID)
		if err != nil {
			return nil, fmt.Errorf("retrieve API key: %w", err)
		}
		apiKey = k
	}
	return &ElevenLabsAdapter{
		providerID: providerID,
		baseURL:    baseURL,
		apiKey:     apiKey,
		client:     &http.Client{Timeout: 120 * time.Second},
	}, nil
}

// ProviderID returns the provider id.
func (a *ElevenLabsAdapter) ProviderID() string { return a.providerID }

// Voices returns the list of available ElevenLabs voices via GET /v1/voices.
func (a *ElevenLabsAdapter) Voices(ctx context.Context) ([]Voice, error) {
	urlStr := a.baseURL + "/v1/voices"

	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, urlStr, nil)
	if err != nil {
		return nil, fmt.Errorf("create voices request: %w", err)
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("xi-api-key", a.apiKey)
	httpReq.Header.Set("User-Agent", "AINote-TTS/0.1")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, ipc.Err(ipc.CodeBadRequest, "voices request cancelled")
		}
		return nil, fmt.Errorf("voices request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
		return nil, a.mapError(resp.StatusCode, bodyBytes, resp.Header.Get("Content-Type"))
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("read voices response: %w", err)
	}

	var envelope struct {
		Voices []struct {
			VoiceID  string `json:"voice_id"`
			Name     string `json:"name"`
			Category string `json:"category,omitempty"`
		} `json:"voices"`
	}
	if err := json.Unmarshal(bodyBytes, &envelope); err != nil {
		return nil, fmt.Errorf("parse voices response: %w", err)
	}

	voices := make([]Voice, 0, len(envelope.Voices))
	for _, v := range envelope.Voices {
		voices = append(voices, Voice{
			ID:       v.VoiceID,
			Name:     v.Name,
			Gender:   "",
			Age:      "",
			Language: "",
		})
	}
	return voices, nil
}

// Synthesize calls ElevenLabs TTS API and returns audio bytes.
func (a *ElevenLabsAdapter) Synthesize(ctx context.Context, req Request) (Result, error) {
	if strings.TrimSpace(req.Text) == "" {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "text is required")
	}
	if strings.TrimSpace(req.Model) == "" {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "TTS model is required")
	}

	urlStr := a.baseURL + "/v1/text-to-speech/" + req.Voice

	body := map[string]any{
		"text":     req.Text,
		"model_id": req.Model,
	}
	if req.Voice != "" {
		body["voice_id"] = req.Voice
	}
	if req.Speed != 0 {
		body["stability"] = 0.5
		body["similarity_boost"] = 0.75
	}

	raw, err := json.Marshal(body)
	if err != nil {
		return Result{}, ipc.Err(ipc.CodeInternal, fmt.Sprintf("encode request: %v", err))
	}

	reqCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, urlStr, bytes.NewReader(raw))
	if err != nil {
		return Result{}, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "audio/mpeg")
	httpReq.Header.Set("xi-api-key", a.apiKey)
	httpReq.Header.Set("User-Agent", "AINote-TTS/0.1")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return Result{}, ipc.Err(ipc.CodeBadRequest, "speech synthesis cancelled")
		}
		return Result{}, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
		return Result{}, a.mapError(resp.StatusCode, bodyBytes, resp.Header.Get("Content-Type"))
	}

	audioBytes, err := io.ReadAll(io.LimitReader(resp.Body, 24<<20))
	if err != nil {
		return Result{}, fmt.Errorf("read response: %w", err)
	}
	if len(audioBytes) == 0 {
		return Result{}, ipc.Err(ipc.CodeProviderUnavailable, "provider returned empty audio")
	}

	contentType := resp.Header.Get("Content-Type")
	mimeType, ext, format := audioMimeFromContentType(contentType, req.Format)
	if mimeType == "" {
		mimeType, ext, format = audioMimeForFormat(req.Format)
	}

	return Result{
		Audio:    audioBytes,
		MimeType: mimeType,
		Ext:      ext,
		Format:   format,
		Bytes:    len(audioBytes),
	}, nil
}

// mapError normalizes an ElevenLabs HTTP error into an *ipc.Error.
func (a *ElevenLabsAdapter) mapError(status int, body []byte, contentType string) error {
	msg := extractElevenLabsError(body, contentType)
	msg = a.redact(msg)
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{
			Code:    "E_AUTH",
			Message: msg,
			HTTP:    status,
		})
	case http.StatusTooManyRequests:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{
			Code:    "E_RATE_LIMIT",
			Message: msg,
			HTTP:    status,
		})
	case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{
			Code:    "E_PROVIDER_UNAVAILABLE",
			Message: msg,
			HTTP:    status,
		})
	case http.StatusBadRequest:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{
			Code:    "E_BAD_REQUEST",
			Message: msg,
			HTTP:    status,
		})
	default:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{
			Code:    "E_PROVIDER_UNAVAILABLE",
			Message: msg,
			HTTP:    status,
		})
	}
}

// extractElevenLabsError extracts an error message from an ElevenLabs error response.
func extractElevenLabsError(body []byte, contentType string) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return "empty error body"
	}
	var envelope struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err == nil && envelope.Error.Message != "" {
		return envelope.Error.Message
	}
	return strings.TrimSpace(string(trimmed))
}

// redact removes the configured API key from s.
func (a *ElevenLabsAdapter) redact(s string) string {
	if a.apiKey != "" && len(a.apiKey) >= 4 {
		s = strings.ReplaceAll(s, a.apiKey, "[REDACTED]")
	}
	s = logging.Redact(s)
	return s
}
