package chat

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
	"github.com/ainote/ainote/core/internal/providercatalog"
	"github.com/ainote/ainote/core/internal/providerconfig"
)

// ChatMessage is a single message in a chat conversation.
type ChatMessage struct {
	Role    string `json:"role"` // "system", "user", "assistant"
	Content string `json:"content"`
}

// ChatRequest is a chat completion request.
type ChatRequest struct {
	Model       string        `json:"model"`
	Messages    []ChatMessage `json:"messages"`
	Stream      bool          `json:"stream"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
	Temperature float64       `json:"temperature,omitempty"`
}

// ChatResponse is a non-streaming chat completion response.
type ChatResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Created int64  `json:"created"`
	Usage   struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
	Choices []struct {
		Index        int         `json:"index"`
		Message      ChatMessage `json:"message"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
}

// ChatChunk is a single SSE streaming chunk.
type ChatChunk struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Created int64  `json:"created"`
	Choices []struct {
		Index        int         `json:"index"`
		Delta        ChatMessage `json:"delta"`
		FinishReason string      `json:"finish_reason,omitempty"`
	} `json:"choices"`
}

// ErrorInfo is a normalized provider error.
type ErrorInfo struct {
	Code    string `json:"code"` // E_AUTH, E_RATE_LIMIT, E_PROVIDER_UNAVAILABLE, E_INTERNAL
	Message string `json:"message"`
	HTTP    int    `json:"http,omitempty"`
}

// ChatResult is the result of a chat completion.
type ChatResult struct {
	Text             string `json:"text"`
	Model            string `json:"model"`
	PromptTokens     int    `json:"promptTokens"`
	CompletionTokens int    `json:"completionTokens"`
	TotalTokens      int    `json:"totalTokens"`
	FinishReason     string `json:"finishReason"`
	Streamed         bool   `json:"streamed"`
	Chunks           int    `json:"chunks"`
}

// Adapter is a chat completion adapter.
type Adapter interface {
	// Complete sends a chat completion request and returns the full result.
	Complete(ctx context.Context, req ChatRequest) (ChatResult, error)
	// CompleteStream sends a streaming chat completion request and invokes
	// onDelta for each text delta. Returns the final result.
	CompleteStream(ctx context.Context, req ChatRequest, onDelta func(string)) (ChatResult, error)
}

// OpenAIChatAdapter implements Adapter for OpenAI-compatible chat endpoints
// (Groq, OpenRouter, NVIDIA, OpenAI, Custom).
type OpenAIChatAdapter struct {
	providerID string
	baseURL    string
	authHeader string
	authScheme string
	apiKey     string
	client     *http.Client
}

// NewOpenAIChatAdapter creates an adapter for an OpenAI-compatible provider.
func NewOpenAIChatAdapter(providerID string, cfg providerconfig.ProviderConfig, pc *providerconfig.Service) (*OpenAIChatAdapter, error) {
	preset := providercatalog.ByID(providerID)
	authHeader := "Authorization"
	authScheme := "Bearer"
	if preset != nil {
		if preset.AuthHeader != "" {
			authHeader = preset.AuthHeader
			// An explicit empty AuthScheme means the key is sent raw in the
			// header (e.g. Gemini's x-goog-api-key), not prefixed with Bearer.
			authScheme = preset.AuthScheme
		}
	}
	if cfg.BaseURL != "" {
		// Use the configured base URL if present.
	} else if preset != nil {
		cfg.BaseURL = preset.BaseURL
	}
	apiKey := ""
	if cfg.HasKey {
		k, err := pc.GetAPIKey(providerID)
		if err != nil {
			return nil, fmt.Errorf("retrieve API key: %w", err)
		}
		apiKey = k
	}
	return &OpenAIChatAdapter{
		providerID: providerID,
		baseURL:    strings.TrimRight(cfg.BaseURL, "/"),
		authHeader: authHeader,
		authScheme: authScheme,
		apiKey:     apiKey,
		client:     &http.Client{Timeout: 120 * time.Second},
	}, nil
}

// Complete sends a non-streaming chat completion request.
func (a *OpenAIChatAdapter) Complete(ctx context.Context, req ChatRequest) (ChatResult, error) {
	req.Stream = false
	return a.doRequest(ctx, req, nil)
}

// CompleteStream sends a streaming chat completion request.
func (a *OpenAIChatAdapter) CompleteStream(ctx context.Context, req ChatRequest, onDelta func(string)) (ChatResult, error) {
	req.Stream = true
	return a.doRequest(ctx, req, onDelta)
}

func (a *OpenAIChatAdapter) doRequest(ctx context.Context, req ChatRequest, onDelta func(string)) (ChatResult, error) {
	urlStr := a.baseURL + "/chat/completions"
	body, err := json.Marshal(req)
	if err != nil {
		return ChatResult{}, fmt.Errorf("encode request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, bytes.NewReader(body))
	if err != nil {
		return ChatResult{}, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	httpReq.Header.Set("User-Agent", "AINote-Chat/0.1")
	if a.authScheme != "" {
		httpReq.Header.Set(a.authHeader, a.authScheme+" "+a.apiKey)
	} else {
		httpReq.Header.Set(a.authHeader, a.apiKey)
	}
	if a.providerID == "openrouter" {
		httpReq.Header.Set("X-Title", "AINote")
	}

	resp, err := a.client.Do(httpReq)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ChatResult{}, ErrStreamClosed
		}
		return ChatResult{}, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return ChatResult{}, a.mapError(resp.StatusCode, bodyBytes, resp.Header.Get("Content-Type"))
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	isSSE := strings.Contains(ct, "text/event-stream")

	if !isSSE || !req.Stream {
		// Non-streaming response.
		bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil {
			return ChatResult{}, fmt.Errorf("read response: %w", err)
		}
		var cr ChatResponse
		if err := json.Unmarshal(bodyBytes, &cr); err != nil {
			return ChatResult{}, fmt.Errorf("parse response: %w", err)
		}
		result := ChatResult{
			Model:            cr.Model,
			PromptTokens:     cr.Usage.PromptTokens,
			CompletionTokens: cr.Usage.CompletionTokens,
			TotalTokens:      cr.Usage.TotalTokens,
			Streamed:         false,
		}
		if len(cr.Choices) > 0 {
			result.Text = cr.Choices[0].Message.Content
			result.FinishReason = cr.Choices[0].FinishReason
		}
		return result, nil
	}

	// Streaming SSE response.
	result := ChatResult{Model: req.Model, Streamed: true}
	var textBuf strings.Builder
	chunks := 0
	err = ParseSSE(resp.Body, func(ev SSEEvent) error {
		if IsDone(ev) {
			return nil // end of stream
		}
		chunks++
		var chunk ChatChunk
		if err := json.Unmarshal([]byte(ev.Data), &chunk); err != nil {
			// Ignore unparseable chunks (comments, heartbeats).
			return nil
		}
		if chunk.Model != "" {
			result.Model = chunk.Model
		}
		if len(chunk.Choices) > 0 {
			delta := chunk.Choices[0].Delta.Content
			if delta != "" {
				textBuf.WriteString(delta)
				if onDelta != nil {
					onDelta(delta)
				}
			}
			if chunk.Choices[0].FinishReason != "" {
				result.FinishReason = chunk.Choices[0].FinishReason
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrStreamClosed) || errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ChatResult{}, ErrStreamClosed
		}
		return ChatResult{}, fmt.Errorf("stream parse: %w", err)
	}

	result.Text = textBuf.String()
	result.Chunks = chunks
	return result, nil
}

// mapError normalizes a provider HTTP error into an ErrorInfo.
func (a *OpenAIChatAdapter) mapError(status int, body []byte, contentType string) error {
	msg := extractErrorMessage(body, contentType)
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

func extractErrorMessage(body []byte, contentType string) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return fmt.Sprintf("HTTP error (no body)")
	}
	// Try common JSON error envelopes.
	var envelope struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    int    `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err == nil && envelope.Error.Message != "" {
		msg := envelope.Error.Message
		if envelope.Error.Type != "" {
			msg = envelope.Error.Type + ": " + msg
		}
		return msg
	}
	// Fallback: plain text.
	return strings.TrimSpace(string(trimmed))
}
