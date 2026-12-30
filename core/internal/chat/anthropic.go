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
	"github.com/ainote/ainote/core/internal/providerconfig"
)

// AnthropicChatAdapter implements Adapter for Anthropic's Claude API
// (https://docs.anthropic.com/en/api/messages).
type AnthropicChatAdapter struct {
	providerID string
	baseURL    string
	apiKey     string
	client     *http.Client
}

// NewAnthropicChatAdapter creates an Anthropic Claude chat adapter.
func NewAnthropicChatAdapter(providerID string, cfg providerconfig.ProviderConfig, pc *providerconfig.Service) (*AnthropicChatAdapter, error) {
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.anthropic.com/v1"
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
	return &AnthropicChatAdapter{
		providerID: providerID,
		baseURL:    baseURL,
		apiKey:     apiKey,
		client:     &http.Client{Timeout: 120 * time.Second},
	}, nil
}

// ProviderID returns the provider id.
func (a *AnthropicChatAdapter) ProviderID() string { return a.providerID }

// Complete sends a non-streaming chat completion request to Anthropic.
func (a *AnthropicChatAdapter) Complete(ctx context.Context, req ChatRequest) (ChatResult, error) {
	return a.doRequest(ctx, req, nil)
}

// CompleteStream sends a streaming chat completion request to Anthropic.
func (a *AnthropicChatAdapter) CompleteStream(ctx context.Context, req ChatRequest, onDelta func(string)) (ChatResult, error) {
	return a.doRequest(ctx, req, onDelta)
}

// anthropicRequest is the request body for Anthropic's /v1/messages endpoint.
type anthropicRequest struct {
	Model      string    `json:"model"`
	MaxTokens  int       `json:"max_tokens"`
	Messages   []msg     `json:"messages"`
	System     string    `json:"system,omitempty"`
	Stream     bool      `json:"stream,omitempty"`
	Temperature float64   `json:"temperature,omitempty"`
}

// msg is a single message in an Anthropic request.
type msg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// anthropicResponse is a non-streaming response from Anthropic.
type anthropicResponse struct {
	ID         string         `json:"id"`
	Model      string         `json:"model"`
	Content    []contentBlock `json:"content"`
	StopReason string         `json:"stop_reason"`
	Usage      struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// contentBlock is a single content block in an Anthropic response.
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// anthropicChunk is a single SSE streaming chunk from Anthropic.
type anthropicChunk struct {
	Type      string `json:"type"`
	Delta     struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		StopReason string `json:"stop_reason"`
	} `json:"delta"`
	ContentBlock struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content_block"`
	MessageDelta struct {
		StopReason string `json:"stop_reason"`
	} `json:"message_delta"`
	Error json.RawMessage `json:"error"`
}

func (a *AnthropicChatAdapter) doRequest(ctx context.Context, req ChatRequest, onDelta func(string)) (ChatResult, error) {
	urlStr := a.baseURL + "/messages"

	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 1024
	}

	body := anthropicRequest{
		Model:       req.Model,
		MaxTokens:   maxTokens,
		Temperature: req.Temperature,
		Messages:    make([]msg, 0, len(req.Messages)),
		Stream:      req.Stream,
	}
	for _, m := range req.Messages {
		body.Messages = append(body.Messages, msg{Role: m.Role, Content: m.Content})
	}

	rawReq, err := json.Marshal(body)
	if err != nil {
		return ChatResult{}, fmt.Errorf("encode request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, bytes.NewReader(rawReq))
	if err != nil {
		return ChatResult{}, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	httpReq.Header.Set("User-Agent", "AINote-Chat/0.1")
	httpReq.Header.Set("x-api-key", a.apiKey)
	httpReq.Header.Set("anthropic-version", "2023-06-01")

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
		var cr anthropicResponse
		if err := json.Unmarshal(bodyBytes, &cr); err != nil {
			return ChatResult{}, fmt.Errorf("parse response: %w", err)
		}
		result := ChatResult{
			Model:            cr.Model,
			PromptTokens:     cr.Usage.InputTokens,
			CompletionTokens: cr.Usage.OutputTokens,
			TotalTokens:      cr.Usage.InputTokens + cr.Usage.OutputTokens,
			Streamed:         false,
		}
		var sb strings.Builder
		for _, c := range cr.Content {
			if c.Type == "text" || c.Type == "" {
				sb.WriteString(c.Text)
			}
		}
		result.Text = strings.TrimSpace(sb.String())
		result.FinishReason = cr.StopReason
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
		var chunk anthropicChunk
		if err := json.Unmarshal([]byte(ev.Data), &chunk); err != nil {
			// Ignore unparseable chunks (comments, heartbeats).
			return nil
		}
		if chunk.Type == "error" {
			if msg := extractAnthropicError(chunk.Error); msg != "" {
				return fmt.Errorf("stream error: %s", msg)
			}
			return fmt.Errorf("stream error event")
		}
		switch ev.Event {
		case "content_block_delta":
			if chunk.Delta.Type == "text_delta" || chunk.Delta.Type == "" {
				if chunk.Delta.Text != "" {
					textBuf.WriteString(chunk.Delta.Text)
					if onDelta != nil {
						onDelta(chunk.Delta.Text)
					}
				}
			}
		case "content_block_start":
			if chunk.ContentBlock.Type == "text" {
				textBuf.WriteString(chunk.ContentBlock.Text)
				if onDelta != nil {
					onDelta(chunk.ContentBlock.Text)
				}
			}
		case "message_delta":
			if chunk.MessageDelta.StopReason != "" {
				result.FinishReason = chunk.MessageDelta.StopReason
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

	result.Text = strings.TrimSpace(textBuf.String())
	result.Chunks = chunks
	return result, nil
}

// mapError normalizes an Anthropic HTTP error into an *ipc.Error.
func (a *AnthropicChatAdapter) mapError(status int, body []byte, contentType string) error {
	msg := extractAnthropicErrorMessage(body, contentType)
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

// extractAnthropicError extracts an error message from an Anthropic error object.
func extractAnthropicError(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	var envelope struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Error.Message != "" {
		msg := envelope.Error.Message
		if envelope.Error.Type != "" {
			msg = envelope.Error.Type + ": " + msg
		}
		return msg
	}
	return ""
}

// extractAnthropicErrorMessage extracts an error message from an error response body.
func extractAnthropicErrorMessage(body []byte, contentType string) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return "empty error body"
	}
	// Try common JSON error envelopes.
	var envelope struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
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
