package stt

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ainote/ainote/core/internal/audio"
	"github.com/ainote/ainote/core/internal/ipc"
)

// TestLiveSTT exercises the real provider endpoints with one second of
// silence. It is skipped unless AINOTE_LIVE_STT=1 is set. Keys are read from
// the process environment, falling back to the repository .env file (dev
// only). No key material is ever logged.
func TestLiveSTT(t *testing.T) {
	if os.Getenv("AINOTE_LIVE_STT") != "1" {
		t.Skip("set AINOTE_LIVE_STT=1 (with provider keys in env or .env) to run live STT smoke tests")
	}
	loadRepoDotenvBestEffort()

	// 1 second of 16 kHz mono silence in canonical WAV form.
	silence := audio.BuildCanonicalWAV(make([]byte, 16000*2))

	cases := []struct {
		provider  string
		envVar    string
		baseURL   string
		model     string
		transport string
	}{
		{provider: "groq", envVar: "GROQ_API_KEY", baseURL: "https://api.groq.com/openai/v1", model: "whisper-large-v3-turbo", transport: TransportOpenAIMultipart},
		{provider: "openrouter", envVar: "OPENROUTER_API_KEY", baseURL: "https://openrouter.ai/api/v1", model: "openai/whisper-large-v3-turbo", transport: TransportOpenRouterJSON},
		{provider: "openai", envVar: "OPENAI_API_KEY", baseURL: "https://api.openai.com/v1", model: "whisper-1", transport: TransportOpenAIMultipart},
	}
	if customBase, customKey := os.Getenv("AINOTE_CUSTOM_STT_BASE_URL"), os.Getenv("AINOTE_CUSTOM_STT_API_KEY"); customBase != "" && customKey != "" {
		model := os.Getenv("AINOTE_CUSTOM_STT_MODEL")
		if model == "" {
			model = "whisper-1"
		}
		cases = append(cases, struct {
			provider  string
			envVar    string
			baseURL   string
			model     string
			transport string
		}{provider: "custom", envVar: "AINOTE_CUSTOM_STT_API_KEY", baseURL: customBase, model: model, transport: TransportOpenAIMultipart})
	}

	ran := 0
	for _, tc := range cases {
		key := strings.TrimSpace(os.Getenv(tc.envVar))
		if key == "" {
			t.Logf("%s: skipped (no %s)", tc.provider, tc.envVar)
			continue
		}
		ran++
		adapter := &OpenAICompatibleAdapter{
			providerID: tc.provider,
			transport:  tc.transport,
			baseURL:    strings.TrimRight(tc.baseURL, "/"),
			authHeader: "Authorization",
			authScheme: "Bearer",
			apiKey:     key,
			limits:     LimitsFor(tc.provider),
			client:     &http.Client{},
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		start := time.Now()
		res, err := adapter.Transcribe(ctx, Request{Audio: silence, Filename: "silence.wav", Model: tc.model, Language: "en"})
		elapsed := time.Since(start)
		cancel()
		if err != nil {
			if strings.Contains(err.Error(), key) {
				t.Fatalf("%s: API key leaked into error", tc.provider)
			}
			var ipcErr *ipc.Error
			detailCode := ""
			if errors.As(err, &ipcErr) {
				if info, ok := ipcErr.Details.(ErrorInfo); ok {
					detailCode = info.Code
				}
			}
			switch detailCode {
			case "E_AUTH":
				t.Errorf("%s: authentication failed with the supplied key: %v", tc.provider, err)
			case "E_RATE_LIMIT", "E_PROVIDER_UNAVAILABLE":
				// OpenRouter needs credits; provider-side outages aren't a code defect.
				t.Logf("%s: provider-side failure (not a code defect): %v", tc.provider, err)
			default:
				t.Errorf("%s: transcribe failed: %v", tc.provider, err)
			}
			continue
		}
		t.Logf("%s: ok in %v text=%q segments=%d", tc.provider, elapsed.Round(time.Millisecond), res.Text, len(res.Segments))
	}
	if ran == 0 {
		t.Skip("no provider keys available in environment or .env")
	}
}

// loadRepoDotenvBestEffort fills missing environment variables from the
// repository .env file. It never logs values.
func loadRepoDotenvBestEffort() {
	path := filepath.Join("..", "..", "..", ".env")
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		if k != "" && v != "" && os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}
