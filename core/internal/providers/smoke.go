package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// SmokeResult is a connectivity/authentication check for one provider. It never
// contains request headers, API keys, or raw response bodies.
type SmokeResult struct {
	Provider    string `json:"provider"`
	Label       string `json:"label"`
	Tier        string `json:"tier"`
	EnvVars     string `json:"envVars"`
	KeyPresent  bool   `json:"keyPresent"`
	AuthTested  bool   `json:"authTested"`
	Reachable   bool   `json:"reachable"`
	OK          bool   `json:"ok"`
	HTTPStatus  int    `json:"httpStatus,omitempty"`
	LatencyMs   int64  `json:"latencyMs"`
	ModelsCount int    `json:"modelsCount,omitempty"`
	Message     string `json:"message"`
}

type smokeSpec struct {
	provider  string
	label     string
	tier      string
	envVars   []string
	modelsURL string
	authURL   string // optional dedicated key-validation endpoint (OpenRouter)
	headers   func(key string) map[string]string
}

func defaultSpecs() []smokeSpec {
	bearer := func(key string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + key}
	}
	return []smokeSpec{
		{
			provider: "groq", label: "Groq", tier: "priority",
			envVars:   []string{"GROQ_API_KEY"},
			modelsURL: "https://api.groq.com/openai/v1/models",
			headers:   bearer,
		},
		{
			provider: "openrouter", label: "OpenRouter", tier: "priority",
			envVars:   []string{"OPENROUTER_API_KEY"},
			modelsURL: "https://openrouter.ai/api/v1/models",
			authURL:   "https://openrouter.ai/api/v1/key",
			headers:   bearer,
		},
		{
			provider: "nvidia", label: "NVIDIA", tier: "priority",
			envVars:   []string{"NVIDIA_API_KEY", "NGC_API_KEY"},
			modelsURL: "https://integrate.api.nvidia.com/v1/models",
			headers:   bearer,
		},
		{
			provider: "openai", label: "OpenAI", tier: "paid",
			envVars:   []string{"OPENAI_API_KEY"},
			modelsURL: "https://api.openai.com/v1/models",
			headers:   bearer,
		},
		{
			provider: "gemini", label: "Google Gemini", tier: "paid",
			envVars:   []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"},
			modelsURL: "https://generativelanguage.googleapis.com/v1beta/models",
			headers: func(key string) map[string]string {
				return map[string]string{"x-goog-api-key": key}
			},
		},
		{
			provider: "anthropic", label: "Anthropic Claude", tier: "paid",
			envVars:   []string{"ANTHROPIC_API_KEY"},
			modelsURL: "https://api.anthropic.com/v1/models",
			headers: func(key string) map[string]string {
				return map[string]string{
					"x-api-key":         key,
					"anthropic-version": "2023-06-01",
				}
			},
		},
		{
			provider: "elevenlabs", label: "ElevenLabs", tier: "paid",
			envVars:   []string{"ELEVENLABS_API_KEY", "XI_API_KEY"},
			modelsURL: "https://api.elevenlabs.io/v1/models",
			headers: func(key string) map[string]string {
				return map[string]string{"xi-api-key": key}
			},
		},
		{
			provider: "deepgram", label: "Deepgram", tier: "paid",
			envVars:   []string{"DEEPGRAM_API_KEY"},
			modelsURL: "https://api.deepgram.com/v1/models",
			headers: func(key string) map[string]string {
				return map[string]string{"Authorization": "Token " + key}
			},
		},
	}
}

// RunSmoke checks all Phase 0 providers concurrently. Keys are read from environment
// variables only; a missing key still performs an unauthenticated reachability check.
func RunSmoke(ctx context.Context) []SmokeResult {
	specs := defaultSpecs()
	results := make([]SmokeResult, len(specs))
	client := &http.Client{
		Timeout: 12 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" {
				return errors.New("redirect to non-HTTPS blocked")
			}
			return nil
		},
	}

	var wg sync.WaitGroup
	for i := range specs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = runOne(ctx, client, specs[i])
		}(i)
	}
	wg.Wait()
	return results
}

func runOne(parent context.Context, client *http.Client, spec smokeSpec) SmokeResult {
	key, envUsed := lookupKey(spec.envVars)
	res := SmokeResult{
		Provider:   spec.provider,
		Label:      spec.label,
		Tier:       spec.tier,
		EnvVars:    strings.Join(spec.envVars, " or "),
		KeyPresent: key != "",
	}

	url := spec.modelsURL
	checkingAuth := false
	if key != "" && spec.authURL != "" {
		url = spec.authURL
		checkingAuth = true
	}

	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()

	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		res.Message = "could not build request"
		return res
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "AINote-Phase0-Smoke/0.1")
	if key != "" {
		for k, v := range spec.headers(key) {
			req.Header.Set(k, v)
		}
		res.AuthTested = true
	}

	resp, err := client.Do(req)
	res.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		res.Message = "network error: " + sanitizeNetworkError(err, key)
		return res
	}
	defer resp.Body.Close()

	res.Reachable = true
	res.HTTPStatus = resp.StatusCode
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		res.OK = true
		if !checkingAuth {
			res.ModelsCount = countModels(body)
		}
		if key != "" {
			res.Message = "authenticated request OK"
			if res.ModelsCount > 0 {
				res.Message = fmt.Sprintf("authenticated; %d models listed", res.ModelsCount)
			}
		} else {
			res.Message = "reachable without key (add " + envUsed + " to test authentication)"
			if res.ModelsCount > 0 {
				res.Message = fmt.Sprintf("reachable without key; %d models listed", res.ModelsCount)
			}
		}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		if key != "" {
			res.Message = fmt.Sprintf("authentication failed (HTTP %d); check key and account access", resp.StatusCode)
		} else {
			res.Message = fmt.Sprintf("endpoint reachable; API key not configured (HTTP %d without key)", resp.StatusCode)
		}
	default:
		res.Message = fmt.Sprintf("unexpected HTTP %d", resp.StatusCode)
	}
	return res
}

func lookupKey(names []string) (key, envName string) {
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v, n
		}
	}
	return "", strings.Join(names, " or ")
}

func countModels(body []byte) int {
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
