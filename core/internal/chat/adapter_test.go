package chat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ainote/ainote/core/internal/providerconfig"
)

func TestCompleteNonStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path != "/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"id": "chatcmpl-1",
			"object": "chat.completion",
			"created": 1234567890,
			"model": "test-model",
			"choices": [{
				"index": 0,
				"message": {"role": "assistant", "content": "Hello, world!"},
				"finish_reason": "stop"
			}],
			"usage": {"prompt_tokens": 5, "completion_tokens": 3, "total_tokens": 8}
		}`))
	}))
	defer srv.Close()

	pc := providerconfig.New(nil)
	cfg := providerconfig.ProviderConfig{
		ID:         "test",
		ProviderID: "test",
		BaseURL:    srv.URL,
		HasKey:     false,
	}
	a, err := NewOpenAIChatAdapter("test", cfg, pc)
	if err != nil {
		t.Fatalf("NewOpenAIChatAdapter: %v", err)
	}

	ctx := context.Background()
	req := ChatRequest{
		Model:    "test-model",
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
	if result.Model != "test-model" {
		t.Fatalf("expected model 'test-model', got %q", result.Model)
	}
	if result.PromptTokens != 5 || result.CompletionTokens != 3 || result.TotalTokens != 8 {
		t.Fatalf("unexpected token counts: %d/%d/%d", result.PromptTokens, result.CompletionTokens, result.TotalTokens)
	}
	if result.FinishReason != "stop" {
		t.Fatalf("expected finish_reason 'stop', got %q", result.FinishReason)
	}
	if result.Streamed {
		t.Fatal("expected Streamed=false for non-streaming")
	}
}

func TestCompleteStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(
			"data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"content\":\" world\"}}]}\n\n" +
				"data: [DONE]\n\n",
		))
	}))
	defer srv.Close()

	pc := providerconfig.New(nil)
	cfg := providerconfig.ProviderConfig{
		ID:         "test",
		ProviderID: "test",
		BaseURL:    srv.URL,
		HasKey:     false,
	}
	a, err := NewOpenAIChatAdapter("test", cfg, pc)
	if err != nil {
		t.Fatalf("NewOpenAIChatAdapter: %v", err)
	}

	ctx := context.Background()
	req := ChatRequest{
		Model:    "test-model",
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

func TestCompleteError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"message":"Invalid API key"}}`))
	}))
	defer srv.Close()

	pc := providerconfig.New(nil)
	cfg := providerconfig.ProviderConfig{
		ID:         "test",
		ProviderID: "test",
		BaseURL:    srv.URL,
		HasKey:     false,
	}
	a, err := NewOpenAIChatAdapter("test", cfg, pc)
	if err != nil {
		t.Fatalf("NewOpenAIChatAdapter: %v", err)
	}

	ctx := context.Background()
	req := ChatRequest{
		Model:    "test-model",
		Messages: []ChatMessage{{Role: "user", Content: "Hello"}},
	}

	_, err = a.Complete(ctx, req)
	if err == nil {
		t.Fatal("expected error for unauthorized request")
	}
	if !strings.Contains(err.Error(), "Invalid API key") {
		t.Fatalf("expected auth error message, got: %v", err)
	}
}
