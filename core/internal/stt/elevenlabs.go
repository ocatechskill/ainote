package stt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/providerconfig"
)

// ElevenLabsAdapter implements Adapter for ElevenLabs speech-to-text API
// (https://developers.elevenlabs.io/docs/speech-to-text).
//
// POST https://api.elevenlabs.io/v1/speech-to-text with multipart form data
// containing file (audio) and model_id. Headers: xi-api-key: <key>.
// Response: {"text": "...", "words": [{"word": "...", "start": 0.0, "end": 1.0}, ...]}
type ElevenLabsAdapter struct {
	providerID string
	baseURL    string
	apiKey     string
	client     *http.Client
	limits     Limits
}

// NewElevenLabsAdapter creates an ElevenLabs STT adapter.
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
		limits: Limits{
			ProviderID:       providerID,
			Transport:        TransportOpenAIMultipart,
			SupportedFormats: []string{"wav", "mp3", "m4a", "flac", "ogg", "opus"},
			MaxUploadBytes:   50 << 20, // 50 MB
			DefaultTimeoutMs: 120000,
		},
	}, nil
}

// ProviderID returns the provider id.
func (a *ElevenLabsAdapter) ProviderID() string { return a.providerID }

// Limits returns the provider's STT metadata.
func (a *ElevenLabsAdapter) Limits() Limits { return a.limits }

// Transcribe sends audio to ElevenLabs STT API and returns the transcript.
func (a *ElevenLabsAdapter) Transcribe(ctx context.Context, req Request) (Result, error) {
	if len(req.Audio) == 0 {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "no audio supplied")
	}
	if req.Model == "" {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "STT model is required")
	}
	if a.limits.MaxUploadBytes > 0 && int64(len(req.Audio)) > a.limits.MaxUploadBytes {
		return Result{}, fileTooLargeError(a.limits.MaxUploadBytes, int64(len(req.Audio)))
	}

	urlStr := a.baseURL + "/v1/speech-to-text"

	// Build multipart form data
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	// Add audio file
	fileWriter, err := writer.CreateFormFile("file", "audio.wav")
	if err != nil {
		return Result{}, ipc.Err(ipc.CodeInternal, fmt.Sprintf("create multipart form: %v", err))
	}
	if _, err := fileWriter.Write(req.Audio); err != nil {
		return Result{}, ipc.Err(ipc.CodeInternal, fmt.Sprintf("write audio to form: %v", err))
	}

	// Add model_id field
	if err := writer.WriteField("model_id", req.Model); err != nil {
		return Result{}, ipc.Err(ipc.CodeInternal, fmt.Sprintf("write model_id field: %v", err))
	}

	// Add language if specified
	if req.Language != "" {
		if err := writer.WriteField("language", req.Language); err != nil {
			return Result{}, ipc.Err(ipc.CodeInternal, fmt.Sprintf("write language field: %v", err))
		}
	}

	if err := writer.Close(); err != nil {
		return Result{}, ipc.Err(ipc.CodeInternal, fmt.Sprintf("close multipart writer: %v", err))
	}

	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(a.limits.DefaultTimeoutMs)*time.Millisecond)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, urlStr, &buf)
	if err != nil {
		return Result{}, fmt.Errorf("create transcription request: %w", err)
	}
	httpReq.Header.Set("Content-Type", writer.FormDataContentType())
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "AINote-STT/0.1")
	httpReq.Header.Set("xi-api-key", a.apiKey)

	resp, err := a.client.Do(httpReq)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return Result{}, fmt.Errorf("transcription cancelled")
		}
		return Result{}, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return Result{}, a.mapError(resp.StatusCode, bodyBytes, resp.Header.Get("Content-Type"))
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxSTTResponseBytes))
	if err != nil {
		return Result{}, fmt.Errorf("read response: %w", err)
	}

	var elvResp struct {
		Text  string `json:"text"`
		Words []struct {
			Word  string  `json:"word"`
			Start float64 `json:"start"`
			End   float64 `json:"end"`
		} `json:"words"`
	}

	if err := json.Unmarshal(bodyBytes, &elvResp); err != nil {
		return Result{}, fmt.Errorf("parse response: %w", err)
	}

	result := Result{
		Text:  strings.TrimSpace(elvResp.Text),
		Model: req.Model,
	}

	if len(elvResp.Words) > 0 {
		var segs []Segment
		for _, w := range elvResp.Words {
			segs = append(segs, Segment{
				Start: w.Start,
				End:   w.End,
				Text:  w.Word,
			})
		}
		if len(segs) > 0 {
			result.Segments = segs
		}
	}

	return result, nil
}

// mapError normalizes an ElevenLabs HTTP error into an *ipc.Error.
func (a *ElevenLabsAdapter) mapError(status int, body []byte, contentType string) error {
	msg := extractElevenLabsError(body, contentType)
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
