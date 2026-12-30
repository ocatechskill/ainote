package tts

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

	"github.com/ainote/ainote/core/internal/ipc"
)

// TestLiveTTS exercises real /audio/speech endpoints. It is skipped unless
// AINOTE_LIVE_TTS=1 is set. Keys come from the environment, falling back to
// the repository .env file (dev only). No key material is ever logged.
func TestLiveTTS(t *testing.T) {
	if os.Getenv("AINOTE_LIVE_TTS") != "1" {
		t.Skip("set AINOTE_LIVE_TTS=1 (with provider keys in env or .env) to run live TTS smoke tests")
	}
	loadRepoDotenvBestEffort()

	type liveCase struct {
		provider string
		envVar   string
		baseURL  string
		model    string
		voice    string
	}
	cases := []liveCase{
		{provider: "groq", envVar: "GROQ_API_KEY", baseURL: "https://api.groq.com/openai/v1", model: "playai-tts", voice: "Fritz-PlayAI"},
		{provider: "openrouter", envVar: "OPENROUTER_API_KEY", baseURL: "https://openrouter.ai/api/v1", model: "google/gemini-2.5-flash-tts", voice: "Kore"},
		{provider: "openai", envVar: "OPENAI_API_KEY", baseURL: "https://api.openai.com/v1", model: "gpt-4o-mini-tts", voice: "alloy"},
	}
	if base, key := os.Getenv("AINOTE_CUSTOM_TTS_BASE_URL"), os.Getenv("AINOTE_CUSTOM_TTS_API_KEY"); base != "" && key != "" {
		cases = append(cases, liveCase{
			provider: "custom", envVar: "AINOTE_CUSTOM_TTS_API_KEY", baseURL: base,
			model: envOr("AINOTE_CUSTOM_TTS_MODEL", "tts-1"), voice: envOr("AINOTE_CUSTOM_TTS_VOICE", "alloy"),
		})
	}

	ran := 0
	for _, tc := range cases {
		key := strings.TrimSpace(os.Getenv(tc.envVar))
		if key == "" {
			t.Logf("%s: skipped (no %s)", tc.provider, tc.envVar)
			continue
		}
		ran++
		adapter := &OpenAITTSAdapter{
			providerID: tc.provider,
			baseURL:    strings.TrimRight(tc.baseURL, "/"),
			authHeader: "Authorization",
			authScheme: "Bearer",
			apiKey:     key,
			client:     &http.Client{},
			timeout:    90 * time.Second,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		start := time.Now()
		res, err := adapter.Synthesize(ctx, Request{Text: "AINote text to speech smoke test.", Model: tc.model, Voice: tc.voice, Format: "mp3"})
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
			default:
				// Credits, decommissioned models, and provider outages are not
				// adapter defects; record them and move on.
				t.Logf("%s: provider-side failure (not a code defect): %v", tc.provider, err)
			}
			continue
		}
		t.Logf("%s: ok in %v bytes=%d mime=%s ext=%s format=%s", tc.provider, elapsed.Round(time.Millisecond), res.Bytes, res.MimeType, res.Ext, res.Format)
		if res.Bytes == 0 || len(res.Audio) != res.Bytes {
			t.Errorf("%s: empty audio result", tc.provider)
		}
	}
	if ran == 0 {
		t.Skip("no provider keys available in environment or .env")
	}
}

func envOr(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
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
