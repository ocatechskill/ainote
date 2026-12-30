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
	"github.com/ainote/ainote/core/internal/providerconfig"
)

// DeepgramAdapter implements Adapter for Deepgram's text-to-speech API
// (https://developers.deepgram.com/docs).
//
// POST https://api.deepgram.com/v1/speak?model=... with JSON body
// { "text": "..." } and Authorization: Token <key> header.
// Response: audio bytes (MP3 by default).
type DeepgramAdapter struct {
	providerID string
	baseURL    string
	apiKey     string
	client     *http.Client
}

// NewDeepgramAdapter creates a Deepgram TTS adapter.
func NewDeepgramAdapter(providerID string, cfg providerconfig.ProviderConfig, pc *providerconfig.Service) (*DeepgramAdapter, error) {
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.deepgram.com"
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
	return &DeepgramAdapter{
		providerID: providerID,
		baseURL:    baseURL,
		apiKey:     apiKey,
		client:     &http.Client{Timeout: 120 * time.Second},
	}, nil
}

// ProviderID returns the provider id.
func (a *DeepgramAdapter) ProviderID() string { return a.providerID }

// Synthesize calls Deepgram's /v1/speak endpoint and returns audio bytes.
func (a *DeepgramAdapter) Synthesize(ctx context.Context, req Request) (Result, error) {
	if strings.TrimSpace(req.Text) == "" {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "text is required")
	}
	if strings.TrimSpace(req.Model) == "" {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "TTS model is required")
	}

	urlStr := a.baseURL + "/v1/speak"
	if req.Model != "" {
		urlStr += "?model=" + req.Model
	}

	body := map[string]string{"text": req.Text}
	raw, err := json.Marshal(body)
	if err != nil {
		return Result{}, ipc.Err(ipc.CodeInternal, "encode request: "+err.Error())
	}

	reqCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, urlStr, bytes.NewReader(raw))
	if err != nil {
		return Result{}, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "audio/*")
	httpReq.Header.Set("Authorization", "Token "+a.apiKey)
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
		mimeType, ext = "audio/mpeg", "mp3"
		format = req.Format
	}

	return Result{
		Audio:    audioBytes,
		MimeType: mimeType,
		Ext:      ext,
		Format:   format,
		Bytes:    len(audioBytes),
	}, nil
}

// mapError normalizes a Deepgram HTTP error into an *ipc.Error.
func (a *DeepgramAdapter) mapError(status int, body []byte, contentType string) error {
	msg := extractDeepgramError(body, contentType)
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

// extractDeepgramError extracts an error message from a Deepgram error response.
func extractDeepgramError(body []byte, contentType string) string {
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
	// Fallback: plain text.
	return strings.TrimSpace(string(trimmed))
}

// audioMimeFromContentType maps a Content-Type header to MIME type, extension, and format.
func audioMimeFromContentType(contentType, requested string) (mimeType, ext, format string) {
	ct := strings.ToLower(contentType)
	switch {
	case strings.Contains(ct, "audio/mpeg"), strings.Contains(ct, "audio/mp3"):
		return "audio/mpeg", "mp3", "mp3"
	case strings.Contains(ct, "audio/wav"), strings.Contains(ct, "audio/x-wav"):
		return "audio/wav", "wav", "wav"
	case strings.Contains(ct, "audio/ogg"), strings.Contains(ct, "application/ogg"):
		return "audio/ogg", "ogg", "opus"
	case strings.Contains(ct, "audio/flac"):
		return "audio/flac", "flac", "flac"
	case strings.Contains(ct, "audio/aac"):
		return "audio/aac", "aac", "aac"
	case strings.Contains(ct, "audio/pcm"), strings.Contains(ct, "audio/l16"):
		return "audio/pcm", "pcm", "pcm"
	case strings.Contains(ct, "application/octet-stream"):
		return audioMimeForFormat(requested)
	}
	return "", "", ""
}

// audioMimeForFormat maps a requested format string to MIME type, extension, and format.
func audioMimeForFormat(format string) (mimeType, ext, formatOut string) {
	switch strings.ToLower(format) {
	case "wav":
		return "audio/wav", "wav", "wav"
	case "mp3":
		return "audio/mpeg", "mp3", "mp3"
	case "opus":
		return "audio/ogg", "ogg", "opus"
	case "flac":
		return "audio/flac", "flac", "flac"
	case "aac":
		return "audio/aac", "aac", "aac"
	case "pcm":
		return "audio/pcm", "pcm", "pcm"
	default:
		return "audio/mpeg", "mp3", "mp3"
	}
}
