package chat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ainote/ainote/core/internal/providerconfig"
)

func TestAnthropicChatAdapterComplete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"id": "msg_01Test",
			"model": "claude-3-7-sonnet-20250219",
			"content": [{"type": "text", "text": "Hello, world!"}],
			"stop_reason": "end_turn",
			"usage": {"input_tokens": 5, "output_tokens": 3}
		}`))
	}))
	defer srv.Close()

	pc := providerconfig.New(nil)
	cfg := providerconfig.ProviderConfig{
		ID:         "anthropic",
		ProviderID: "anthropic",
		BaseURL:    srv.URL + "/v1",
		HasKey:     false,
	}
	a, err := NewAnthropicChatAdapter("anthropic", cfg, pc)
	if err != nil {
		t.Fatalf("NewAnthropicChatAdapter: %v", err)
	}

	ctx := context.Background()
	req := ChatRequest{
		Model:    "claude-3-7-sonnet-20250219",
		Messages: []ChatMessage{{Role: "user", Content: "Hello"}},
		Stream:   false,
	}

	result, err := a.Complete(ctx, req)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if result.Text != "Hello, world!" {
		t.Fatalf("expected text 'Hello, world!', got %q", result.Text)
	}
	if result.Model != "claude-3-7-sonnet-20250219" {
		t.Fatalf("expected model 'claude-3-7-sonnet-20250219', got %q", result.Model)
	}
	if result.Streamed {
		t.Fatal("expected Streamed=false for non-streaming")
	}
}

func TestAnthropicChatAdapterCompleteStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(
			"event: message_start\ndata: {\"type\": \"message_start\", \"message\": {\"id\": \"msg_01\", \"model\": \"claude-3-7-sonnet-20250219\"}}\n\n" +
				"event: content_block_delta\ndata: {\"type\": \"content_block_delta\", \"index\": 0, \"delta\": {\"type\": \"text_delta\", \"text\": \"Hello\"}}\n\n" +
				"event: content_block_delta\ndata: {\"type\": \"content_block_delta\", \"index\": 0, \"delta\": {\"type\": \"text_delta\", \"text\": \" world\"}}\n\n" +
				"event: message_delta\ndata: {\"type\": \"message_delta\", \"delta\": {\"stop_reason\": \"end_turn\"}}\n\n" +
				"data: [DONE]\n\n",
		))
	}))
	defer srv.Close()

	pc := providerconfig.New(nil)
	cfg := providerconfig.ProviderConfig{
		ID:         "anthropic",
		ProviderID: "anthropic",
		BaseURL:    srv.URL + "/v1",
		HasKey:     false,
	}
	a, err := NewAnthropicChatAdapter("anthropic", cfg, pc)
	if err != nil {
		t.Fatalf("NewAnthropicChatAdapter: %v", err)
	}

	ctx := context.Background()
	req := ChatRequest{
		Model:    "claude-3-7-sonnet-20250219",
		Messages: []ChatMessage{{Role: "user", Content: "Hello"}},
		Stream:   true,
	}

	var deltas []string
	result, err := a.CompleteStream(ctx, req, func(delta string) {
		deltas = append(deltas, delta)
	})
	if err != nil {
		t.Fatalf("CompleteStream: %v", err)
	}
	if len(deltas) != 2 {
		t.Fatalf("expected 2 deltas, got %d: %v", len(deltas), deltas)
	}
	if deltas[0] != "Hello" || deltas[1] != " world" {
		t.Fatalf("unexpected deltas: %q", deltas)
	}
	if result.Text != "Hello world" {
		t.Fatalf("expected text 'Hello world', got %q", result.Text)
	}
	if !result.Streamed {
		t.Fatal("expected Streamed=true for streaming")
	}
}

func TestAnthropicChatAdapterAuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"message":"Invalid API key","type":"authentication_error"}}`))
	}))
	defer srv.Close()

	pc := providerconfig.New(nil)
	cfg := providerconfig.ProviderConfig{
		ID:         "anthropic",
		ProviderID: "anthropic",
		BaseURL:    srv.URL + "/v1",
		HasKey:     false,
	}
	a, err := NewAnthropicChatAdapter("anthropic", cfg, pc)
	if err != nil {
		t.Fatalf("NewAnthropicChatAdapter: %v", err)
	}

	ctx := context.Background()
	req := ChatRequest{
		Model:    "claude-3-7-sonnet-20250219",
		Messages: []ChatMessage{{Role: "user", Content: "Hello"}},
	}

	_, err = a.Complete(ctx, req)
	if err == nil {
		t.Fatal("expected error for unauthorized request")
	}
	if !strings.Contains(err.Error(), "Invalid API key") && !strings.Contains(err.Error(), "authentication_error") {
		t.Fatalf("expected auth error message, got: %v", err)
	}
}
