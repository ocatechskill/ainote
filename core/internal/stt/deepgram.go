package stt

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

// DeepgramAdapter implements Adapter for Deepgram's speech-to-text API
// (https://developers.deepgram.com/docs).
//
// Batch transcription: POST https://api.deepgram.com/v1/listen with raw audio
// body and Authorization: Token <key> header. Query options for model,
// language, smart_format, punctuate, interim_results=false.
// Response: {"results": {"channels": [{"alternatives": [{"transcript": "..."}]}]}}
type DeepgramAdapter struct {
	providerID string
	baseURL    string
	apiKey     string
	client     *http.Client
	limits     Limits
}

// NewDeepgramAdapter creates a Deepgram STT adapter.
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
		limits: Limits{
			ProviderID:       providerID,
			Transport:        TransportDeepgramRaw,
			SupportedFormats: []string{"wav", "mp3", "m4a", "flac", "ogg", "opus", "webm", "mp4"},
			MaxUploadBytes:   100 << 20, // 100 MB
			DefaultTimeoutMs: 120000,
		},
	}, nil
}

// ProviderID returns the provider id.
func (a *DeepgramAdapter) ProviderID() string { return a.providerID }

// Limits returns the provider's STT metadata.
func (a *DeepgramAdapter) Limits() Limits { return a.limits }

// Transcribe sends audio to Deepgram's /v1/listen endpoint and parses the
// transcript from the response.
func (a *DeepgramAdapter) Transcribe(ctx context.Context, req Request) (Result, error) {
	if len(req.Audio) == 0 {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "no audio supplied")
	}
	if req.Model == "" {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "STT model is required")
	}
	if a.limits.MaxUploadBytes > 0 && int64(len(req.Audio)) > a.limits.MaxUploadBytes {
		return Result{}, fileTooLargeError(a.limits.MaxUploadBytes, int64(len(req.Audio)))
	}

	urlStr := a.baseURL + "/v1/listen"

	// Build query parameters
	query := ""
	if req.Model != "" {
		query += "model=" + req.Model
	}
	if req.Language != "" {
		if query != "" {
			query += "&"
		}
		query += "language=" + req.Language
	}
	query += "&smart_format=true&punctuate=true&interim_results=false"
	if query != "" {
		urlStr += "?" + query
	}

	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(a.limits.DefaultTimeoutMs)*time.Millisecond)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, urlStr, bytes.NewReader(req.Audio))
	if err != nil {
		return Result{}, fmt.Errorf("create transcription request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/octet-stream")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "AINote-STT/0.1")
	httpReq.Header.Set("Authorization", "Token "+a.apiKey)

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

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return Result{}, fmt.Errorf("read response: %w", err)
	}

	var dgResp deepgramResponse
	if err := json.Unmarshal(bodyBytes, &dgResp); err != nil {
		return Result{}, fmt.Errorf("parse response: %w", err)
	}

	var sb strings.Builder
	if len(dgResp.Results.Channels) > 0 {
		for _, alt := range dgResp.Results.Channels[0].Alternatives {
			sb.WriteString(alt.Transcript)
		}
	}

	result := Result{
		Text:  strings.TrimSpace(sb.String()),
		Model: req.Model,
	}

	if dgResp.Results.Channels[0].Alternatives[0].Words != nil {
		// Build segments from word timings if available
		var segs []Segment
		for _, alt := range dgResp.Results.Channels[0].Alternatives {
			for _, w := range alt.Words {
				segs = append(segs, Segment{
					Start: w.Start,
					End:   w.End,
					Text:  w.Word,
				})
			}
		}
		if len(segs) > 0 {
			result.Segments = segs
		}
	}

	return result, nil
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

// deepgramResponse is the response from Deepgram's /v1/listen endpoint.
type deepgramResponse struct {
	Results struct {
		Channels []struct {
			Alternatives []struct {
				Transcript string `json:"transcript"`
				Words      []struct {
					Word  string  `json:"word"`
					Start float64 `json:"start"`
					End   float64 `json:"end"`
				} `json:"words"`
			} `json:"alternatives"`
		} `json:"channels"`
	} `json:"results"`
}
