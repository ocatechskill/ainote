package providerconfig

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildConnectionProbePresetRouting(t *testing.T) {
	tests := []struct {
		provider   string
		baseURL    string
		wantURL    string
		wantHeader string
		wantValue  string
	}{
		{"groq", "https://api.groq.com/openai/v1", "https://api.groq.com/openai/v1/models", "Authorization", "Bearer key-123"},
		{"openrouter", "https://openrouter.ai/api/v1", "https://openrouter.ai/api/v1/models", "Authorization", "Bearer key-123"},
		{"gemini", "https://generativelanguage.googleapis.com/v1beta/openai", "https://generativelanguage.googleapis.com/v1beta/models", "x-goog-api-key", "key-123"},
		{"anthropic", "https://api.anthropic.com/v1", "https://api.anthropic.com/v1/models?limit=1", "x-api-key", "key-123"},
		{"elevenlabs", "https://api.elevenlabs.io", "https://api.elevenlabs.io/v1/models", "xi-api-key", "key-123"},
		{"deepgram", "https://api.deepgram.com", "https://api.deepgram.com/v1/models", "Authorization", "Token key-123"},
		{"custom", "http://localhost:11434/v1/", "http://localhost:11434/v1/models", "Authorization", "Bearer key-123"},
	}
	for _, tc := range tests {
		probe, err := buildConnectionProbe(tc.provider, tc.baseURL, "key-123")
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.provider, err)
		}
		if probe.URL != tc.wantURL {
			t.Errorf("%s: URL = %q, want %q", tc.provider, probe.URL, tc.wantURL)
		}
		if got := probe.Headers[tc.wantHeader]; got != tc.wantValue {
			t.Errorf("%s: header %s = %q, want %q", tc.provider, tc.wantHeader, got, tc.wantValue)
		}
	}
}

func TestTestProviderConnectionSuccess(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"a"},{"id":"b"},{"id":"c"}]}`))
	}))
	defer srv.Close()

	cfg := &ProviderConfig{ID: "custom", ProviderID: "custom", BaseURL: srv.URL + "/v1", HasKey: true}
	msg, err := testProviderConnection(context.Background(), cfg, "secret-key")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotAuth != "Bearer secret-key" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if !strings.Contains(msg, "3 models") {
		t.Errorf("message = %q, want model count", msg)
	}
	if strings.Contains(msg, "secret-key") {
		t.Errorf("message leaked API key: %q", msg)
	}
}

func TestTestProviderConnectionAuthFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid API Key"}}`))
	}))
	defer srv.Close()

	cfg := &ProviderConfig{ID: "custom", ProviderID: "custom", BaseURL: srv.URL + "/v1", HasKey: true}
	_, err := testProviderConnection(context.Background(), cfg, "secret-key")
	if err == nil {
		t.Fatal("expected authentication error")
	}
	if !strings.Contains(err.Error(), "authentication failed") {
		t.Errorf("unexpected error: %v", err)
	}
	if strings.Contains(err.Error(), "secret-key") {
		t.Errorf("error leaked API key: %v", err)
	}
}

func TestTestProviderConnectionRedactsEchoedKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key secret-key"}}`))
	}))
	defer srv.Close()

	cfg := &ProviderConfig{ID: "custom", ProviderID: "custom", BaseURL: srv.URL + "/v1", HasKey: true}
	_, err := testProviderConnection(context.Background(), cfg, "secret-key")
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "secret-key") {
		t.Errorf("error leaked API key: %v", err)
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("error did not redact key: %v", err)
	}
}
