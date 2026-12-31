package providerconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ainote/ainote/core/internal/providercatalog"
)

const testConnectionTimeout = 12 * time.Second

type connectionProbe struct {
	URL     string
	Headers map[string]string
}

// buildConnectionProbe constructs the authenticated models-list request used
// by providers.test. Endpoint paths are appended to the configured base URL,
// which may itself include an API prefix such as "/openai/v1".
func buildConnectionProbe(providerID, baseURL, apiKey string) (connectionProbe, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	preset := providercatalog.ByID(providerID)
	if base == "" && preset != nil {
		base = strings.TrimRight(preset.BaseURL, "/")
	}
	if base == "" {
		return connectionProbe{}, errors.New("provider base URL is not configured")
	}

	path := "/models"
	switch providerID {
	case "gemini":
		// Gemini's OpenAI-compatible base ends in /openai, while the native
		// models endpoint lives under /v1beta/models.
		base = strings.TrimSuffix(base, "/openai")
	case "elevenlabs", "deepgram":
		if !strings.HasSuffix(base, "/v1") {
			path = "/v1/models"
		}
	case "anthropic":
		path = "/models?limit=1"
	}

	headers := map[string]string{
		"Accept":     "application/json",
		"User-Agent": "AINote-ProviderTest/0.1",
	}
	if preset != nil && preset.AuthHeader != "" {
		if preset.AuthScheme != "" {
			headers[preset.AuthHeader] = preset.AuthScheme + " " + apiKey
		} else {
			headers[preset.AuthHeader] = apiKey
		}
	} else if apiKey != "" {
		headers["Authorization"] = "Bearer " + apiKey
	}
	if providerID == "anthropic" {
		headers["anthropic-version"] = "2023-06-01"
	}
	if providerID == "openrouter" {
		headers["X-Title"] = "AINote"
	}

	return connectionProbe{URL: base + path, Headers: headers}, nil
}

func testProviderConnection(ctx context.Context, c *ProviderConfig, apiKey string) (string, error) {
	probe, err := buildConnectionProbe(c.ProviderID, c.BaseURL, apiKey)
	if err != nil {
		return "", err
	}

	reqCtx, cancel := context.WithTimeout(ctx, testConnectionTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, probe.URL, nil)
	if err != nil {
		return "", fmt.Errorf("invalid provider URL: %s", redactSecret(err.Error(), apiKey))
	}
	for k, v := range probe.Headers {
		req.Header.Set(k, v)
	}

	client := &http.Client{Timeout: testConnectionTimeout}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return "", errors.New("connection timed out contacting the provider")
		}
		if errors.Is(reqCtx.Err(), context.Canceled) {
			return "", errors.New("connection test cancelled")
		}
		return "", fmt.Errorf("connection failed: %s", redactSecret(err.Error(), apiKey))
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		count := countModelEntries(body)
		if count > 0 {
			return fmt.Sprintf("Connected — authenticated successfully (%d models available)", count), nil
		}
		return "Connected — authenticated successfully", nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return "", fmt.Errorf("authentication failed (HTTP %d) — check your API key", resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound:
		return "", fmt.Errorf("endpoint not found (HTTP 404) — check that the Base URL includes the correct API path")
	default:
		detail := extractProviderErrorMessage(body)
		if detail != "" {
			return "", fmt.Errorf("provider returned HTTP %d: %s", resp.StatusCode, redactSecret(detail, apiKey))
		}
		return "", fmt.Errorf("provider returned HTTP %d", resp.StatusCode)
	}
}

func redactSecret(msg, secret string) string {
	if secret != "" {
		msg = strings.ReplaceAll(msg, secret, "[redacted]")
	}
	return msg
}

func countModelEntries(body []byte) int {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return 0
	}
	switch t := v.(type) {
	case []any:
		return len(t)
	case map[string]any:
		for _, key := range []string{"data", "models"} {
			if arr, ok := t[key].([]any); ok {
				return len(arr)
			}
		}
	}
	return 0
}

func extractProviderErrorMessage(body []byte) string {
	var envelope struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return truncateRunes(strings.TrimSpace(string(body)), 200)
	}
	if len(envelope.Error) > 0 {
		var asString string
		if err := json.Unmarshal(envelope.Error, &asString); err == nil && asString != "" {
			return truncateRunes(asString, 200)
		}
		var asObject struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		}
		if err := json.Unmarshal(envelope.Error, &asObject); err == nil && asObject.Message != "" {
			if asObject.Type != "" {
				return truncateRunes(asObject.Type+": "+asObject.Message, 200)
			}
			return truncateRunes(asObject.Message, 200)
		}
	}
	if envelope.Message != "" {
		return truncateRunes(envelope.Message, 200)
	}
	return truncateRunes(strings.TrimSpace(string(body)), 200)
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}
