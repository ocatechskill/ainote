package tts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/providerconfig"
)

const testKey = "sk-tts-secret-key-5678"

func testTTSAdapter(baseURL string) *OpenAITTSAdapter {
	return &OpenAITTSAdapter{
		providerID: "openai",
		baseURL:    baseURL,
		authHeader: "Authorization",
		authScheme: "Bearer",
		apiKey:     testKey,
		client:     &http.Client{},
		timeout:    2 * time.Second,
	}
}

func ipcCode(t *testing.T, err error) string {
	t.Helper()
	var ipcErr *ipc.Error
	if !errors.As(err, &ipcErr) {
		t.Fatalf("expected *ipc.Error, got %T: %v", err, err)
	}
	return ipcErr.Code
}

func ipcDetail(t *testing.T, err error) ErrorInfo {
	t.Helper()
	var ipcErr *ipc.Error
	if !errors.As(err, &ipcErr) {
		t.Fatalf("expected *ipc.Error, got %T: %v", err, err)
	}
	info, ok := ipcErr.Details.(ErrorInfo)
	if !ok {
		t.Fatalf("expected ErrorInfo details, got %T (%v)", ipcErr.Details, ipcErr.Details)
	}
	return info
}

func TestOpenAITTSSynthesize(t *testing.T) {
	audioBytes := []byte("RIFF-fake-audio-payload")
	var gotPath, gotAuth, gotCT string
	var payload map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotCT = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(audioBytes)
	}))
	defer srv.Close()

	adapter := testTTSAdapter(srv.URL)
	res, err := adapter.Synthesize(context.Background(), Request{
		Text:   "Hello world",
		Model:  "gpt-4o-mini-tts",
		Voice:  "alloy",
		Format: "wav",
		Speed:  1.5,
	})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if gotPath != "/audio/speech" || gotCT != "application/json" {
		t.Errorf("path=%q content-type=%q", gotPath, gotCT)
	}
	if gotAuth != "Bearer "+testKey {
		t.Errorf("auth = %q", gotAuth)
	}
	if payload["model"] != "gpt-4o-mini-tts" || payload["input"] != "Hello world" || payload["voice"] != "alloy" {
		t.Errorf("payload = %v", payload)
	}
	if payload["response_format"] != "wav" || payload["speed"] != 1.5 {
		t.Errorf("payload format/speed = %v / %v", payload["response_format"], payload["speed"])
	}
	if !bytes.Equal(res.Audio, audioBytes) {
		t.Errorf("audio mismatch")
	}
	if res.MimeType != "audio/wav" || res.Ext != "wav" || res.Format != "wav" || res.Bytes != len(audioBytes) {
		t.Errorf("result meta: %+v", res)
	}
}

func TestOpenAITTSOmitsDefaultSpeedAndDefaultsMP3(t *testing.T) {
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("ID3-fake-mp3"))
	}))
	defer srv.Close()

	adapter := testTTSAdapter(srv.URL)
	res, err := adapter.Synthesize(context.Background(), Request{Text: "hi", Model: "tts-1", Voice: "nova"})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if _, ok := payload["speed"]; ok {
		t.Errorf("default speed should be omitted, got %v", payload["speed"])
	}
	if payload["response_format"] != "mp3" {
		t.Errorf("response_format = %v", payload["response_format"])
	}
	if res.MimeType != "audio/mpeg" || res.Ext != "mp3" || res.Format != "mp3" {
		t.Errorf("result meta: %+v", res)
	}

	// speed == 1.0 is also omitted.
	payload = nil
	_, err = adapter.Synthesize(context.Background(), Request{Text: "hi", Model: "tts-1", Voice: "nova", Speed: 1})
	if err != nil {
		t.Fatalf("Synthesize speed=1: %v", err)
	}
	if _, ok := payload["speed"]; ok {
		t.Errorf("speed=1 should be omitted, got %v", payload["speed"])
	}
}

func TestOpenAITTSTrustsContentTypeOverRequestedFormat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Requested wav, provider answers with MP3.
		w.Header().Set("Content-Type", "audio/mpeg; charset=binary")
		_, _ = w.Write([]byte("ID3-actual-mp3"))
	}))
	defer srv.Close()

	adapter := testTTSAdapter(srv.URL)
	res, err := adapter.Synthesize(context.Background(), Request{Text: "hi", Model: "tts-1", Voice: "nova", Format: "wav"})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if res.MimeType != "audio/mpeg" || res.Ext != "mp3" || res.Format != "mp3" {
		t.Errorf("expected provider content type to win: %+v", res)
	}
}

func TestOpenAITTSUnknownBinaryContentTypeFallsBackToRequestedFormat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte("opaque-audio-bytes"))
	}))
	defer srv.Close()

	adapter := testTTSAdapter(srv.URL)
	res, err := adapter.Synthesize(context.Background(), Request{Text: "hi", Model: "tts-1", Voice: "nova", Format: "wav"})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if res.MimeType != "audio/wav" || res.Ext != "wav" || res.Format != "wav" {
		t.Errorf("fallback meta: %+v", res)
	}
}

func TestOpenAITTSOggOpus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("OggS-fake-opus"))
	}))
	defer srv.Close()

	adapter := testTTSAdapter(srv.URL)
	res, err := adapter.Synthesize(context.Background(), Request{Text: "hi", Model: "tts-1", Voice: "nova", Format: "opus"})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if res.MimeType != "audio/ogg" || res.Ext != "opus" || res.Format != "opus" {
		t.Errorf("opus meta: %+v", res)
	}
}

func TestOpenAITTSJSONErrorWithHTTP200(t *testing.T) {
	cases := []struct {
		name string
		ct   string
		body string
	}{
		{name: "json envelope", ct: "application/json", body: `{"error":{"message":"Voice not found sk-tts-secret-key-5678","type":"invalid_request_error"}}`},
		{name: "json body without json content type", ct: "text/plain", body: `{"error":{"message":"Invalid voice"}}`},
		{name: "json body no content type", ct: "", body: `{"message":"Bad voice sk-tts-secret-key-5678"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.ct != "" {
					w.Header().Set("Content-Type", tc.ct)
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			adapter := testTTSAdapter(srv.URL)
			_, err := adapter.Synthesize(context.Background(), Request{Text: "hi", Model: "tts-1", Voice: "bad"})
			if err == nil {
				t.Fatal("expected error for non-audio response")
			}
			if ipcCode(t, err) != ipc.CodeProviderUnavailable {
				t.Errorf("code = %s (%v)", ipcCode(t, err), err)
			}
			if strings.Contains(err.Error(), testKey) {
				t.Errorf("API key leaked into error: %v", err)
			}
			if !strings.Contains(err.Error(), "expected audio") {
				t.Errorf("message = %q", err.Error())
			}
		})
	}
}

func TestOpenAITTSEmptyBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
	}))
	defer srv.Close()

	adapter := testTTSAdapter(srv.URL)
	_, err := adapter.Synthesize(context.Background(), Request{Text: "hi", Model: "tts-1", Voice: "nova"})
	if err == nil || ipcCode(t, err) != ipc.CodeProviderUnavailable {
		t.Fatalf("expected E_PROVIDER_UNAVAILABLE, got %v", err)
	}
}

func TestOpenAITTSErrorMapping(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		ct         string
		wantCode   string
		wantDetail string
	}{
		{
			name:       "401 auth",
			status:     http.StatusUnauthorized,
			body:       `{"error":{"message":"Incorrect API key sk-tts-secret-key-5678"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeProviderUnavailable,
			wantDetail: "E_AUTH",
		},
		{
			name:       "429 rate limit",
			status:     http.StatusTooManyRequests,
			body:       `{"error":{"message":"Rate limit reached"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeProviderUnavailable,
			wantDetail: "E_RATE_LIMIT",
		},
		{
			name:       "402 credits",
			status:     http.StatusPaymentRequired,
			body:       `{"error":{"message":"Insufficient credits"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeProviderUnavailable,
			wantDetail: "E_PROVIDER_UNAVAILABLE",
		},
		{
			name:       "400 bad voice",
			status:     http.StatusBadRequest,
			body:       `{"error":{"message":"Invalid voice: bogus"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeUnsupported,
			wantDetail: "E_UNSUPPORTED",
		},
		{
			name:       "415 format",
			status:     http.StatusUnsupportedMediaType,
			body:       `{"error":{"message":"Unsupported format"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeUnsupported,
			wantDetail: "E_UNSUPPORTED",
		},
		{
			name:       "413 too large",
			status:     http.StatusRequestEntityTooLarge,
			body:       `{"error":{"message":"Request too large"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeBadRequest,
			wantDetail: "E_BAD_REQUEST",
		},
		{
			name:       "500 html",
			status:     http.StatusInternalServerError,
			body:       `<html>oops sk-tts-secret-key-5678</html>`,
			ct:         "text/html",
			wantCode:   ipc.CodeProviderUnavailable,
			wantDetail: "E_PROVIDER_UNAVAILABLE",
		},
		{
			name:       "503 unavailable",
			status:     http.StatusServiceUnavailable,
			body:       `{"error":{"message":"Overloaded"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeProviderUnavailable,
			wantDetail: "E_PROVIDER_UNAVAILABLE",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.ct)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			adapter := testTTSAdapter(srv.URL)
			_, err := adapter.Synthesize(context.Background(), Request{Text: "hi", Model: "tts-1", Voice: "nova"})
			if err == nil {
				t.Fatal("expected error")
			}
			if got := ipcCode(t, err); got != tc.wantCode {
				t.Errorf("code = %q, want %q (%v)", got, tc.wantCode, err)
			}
			info := ipcDetail(t, err)
			if info.Code != tc.wantDetail {
				t.Errorf("detail code = %q, want %q", info.Code, tc.wantDetail)
			}
			if info.HTTP != tc.status {
				t.Errorf("detail http = %d, want %d", info.HTTP, tc.status)
			}
			if strings.Contains(err.Error(), testKey) || strings.Contains(info.Message, testKey) {
				t.Errorf("API key leaked: %q / %q", err.Error(), info.Message)
			}
		})
	}
}

func TestOpenAITTSValidation(t *testing.T) {
	adapter := testTTSAdapter("http://127.0.0.1:1")
	cases := []struct {
		name     string
		req      Request
		wantCode string
	}{
		{name: "empty text", req: Request{Model: "tts-1", Voice: "nova"}, wantCode: ipc.CodeBadRequest},
		{name: "empty model", req: Request{Text: "hi", Voice: "nova"}, wantCode: ipc.CodeBadRequest},
		{name: "empty voice", req: Request{Text: "hi", Model: "tts-1"}, wantCode: ipc.CodeBadRequest},
		{name: "unsupported format", req: Request{Text: "hi", Model: "tts-1", Voice: "nova", Format: "ogg"}, wantCode: ipc.CodeUnsupported},
		{name: "speed too low", req: Request{Text: "hi", Model: "tts-1", Voice: "nova", Speed: 0.1}, wantCode: ipc.CodeBadRequest},
		{name: "speed too high", req: Request{Text: "hi", Model: "tts-1", Voice: "nova", Speed: 4.5}, wantCode: ipc.CodeBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := adapter.Synthesize(context.Background(), tc.req)
			if err == nil || ipcCode(t, err) != tc.wantCode {
				t.Errorf("got %v, want code %s", err, tc.wantCode)
			}
		})
	}
}

func TestOpenAITTSOversizedResponseRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		chunk := bytes.Repeat([]byte("a"), 1<<20)
		for i := 0; i < (MaxAudioBytes>>20)+1; i++ {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	adapter := testTTSAdapter(srv.URL)
	_, err := adapter.Synthesize(context.Background(), Request{Text: "hi", Model: "tts-1", Voice: "nova"})
	if err == nil {
		t.Fatal("expected oversized audio error")
	}
	if ipcCode(t, err) != ipc.CodeProviderUnavailable {
		t.Errorf("code = %s (%v)", ipcCode(t, err), err)
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("message = %q", err.Error())
	}
}

func TestOpenAITTSNetworkErrorAndCancel(t *testing.T) {
	adapter := testTTSAdapter("http://127.0.0.1:1")
	_, err := adapter.Synthesize(context.Background(), Request{Text: "hi", Model: "tts-1", Voice: "nova"})
	if err == nil || ipcCode(t, err) != ipc.CodeProviderUnavailable {
		t.Fatalf("network error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = adapter.Synthesize(ctx, Request{Text: "hi", Model: "tts-1", Voice: "nova"})
	if err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
		t.Fatalf("cancel: %v", err)
	}
}

func TestOpenAITTSTimeout(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(400 * time.Millisecond):
		case <-done:
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("late"))
	}))
	defer func() {
		close(done)
		srv.Close()
	}()

	adapter := testTTSAdapter(srv.URL)
	adapter.timeout = 30 * time.Millisecond
	start := time.Now()
	_, err := adapter.Synthesize(context.Background(), Request{Text: "hi", Model: "tts-1", Voice: "nova"})
	if err == nil || ipcCode(t, err) != ipc.CodeTimeout {
		t.Fatalf("expected timeout, got %v", err)
	}
	if time.Since(start) > 300*time.Millisecond {
		t.Errorf("timeout not enforced: %v", time.Since(start))
	}
}

func TestNewTTSAdapter(t *testing.T) {
	a, err := NewAdapter("elevenlabs", providerconfig.ProviderConfig{ProviderID: "elevenlabs", BaseURL: "https://api.elevenlabs.io"}, nil)
	if err != nil {
		t.Fatalf("NewAdapter elevenlabs: %v", err)
	}
	impl, ok := a.(*ElevenLabsAdapter)
	if !ok {
		t.Fatalf("type = %T", a)
	}
	if impl.ProviderID() != "elevenlabs" {
		t.Errorf("providerID = %q", impl.ProviderID())
	}
	// Verify elevenlabs adapter implements VoiceLister.
	if _, ok := a.(VoiceLister); !ok {
		t.Errorf("elevenlabs adapter does not implement VoiceLister")
	}
	if _, err := NewAdapter("custom", providerconfig.ProviderConfig{ProviderID: "custom"}, nil); err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
		t.Errorf("custom without base URL: %v", err)
	}
	gadapter, gerr := NewAdapter("groq", providerconfig.ProviderConfig{ProviderID: "groq"}, nil)
	if gerr != nil {
		t.Fatalf("NewAdapter: %v", gerr)
	}
	impl2, ok := gadapter.(*OpenAITTSAdapter)
	if !ok {
		t.Fatalf("type = %T", gadapter)
	}
	if impl2.baseURL != "https://api.groq.com/openai/v1" || impl2.authHeader != "Authorization" || impl2.authScheme != "Bearer" {
		t.Errorf("adapter fields: base=%q header=%q scheme=%q", impl2.baseURL, impl2.authHeader, impl2.authScheme)
	}
	if gadapter.ProviderID() != "groq" {
		t.Errorf("providerID = %q", gadapter.ProviderID())
	}
}

func TestElevenLabsVoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/voices" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("xi-api-key") != "sk-elevenlabs-secret-5678" {
			t.Errorf("unexpected xi-api-key: %q", r.Header.Get("xi-api-key"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"voices": [
				{"voice_id": "21m00Tcm4TlvDq8ikWAM", "name": "Rachel", "category": "premade"},
				{"voice_id": "EXAVITQu4vr4xnSDxMaL", "name": "Bella", "category": "premade"}
			]
		}`))
	}))
	defer srv.Close()

	adapter := &ElevenLabsAdapter{
		providerID: "elevenlabs",
		baseURL:    srv.URL,
		apiKey:     "sk-elevenlabs-secret-5678",
		client:     &http.Client{},
	}
	var adapterIf Adapter = adapter
	vl, ok := adapterIf.(VoiceLister)
	if !ok {
		t.Fatal("adapter does not implement VoiceLister")
	}
	voices, err := vl.Voices(context.Background())
	if err != nil {
		t.Fatalf("Voices: %v", err)
	}
	if len(voices) != 2 {
		t.Errorf("expected 2 voices, got %d: %+v", len(voices), voices)
	}
	if voices[0].ID != "21m00Tcm4TlvDq8ikWAM" || voices[0].Name != "Rachel" {
		t.Errorf("voice[0] = %+v", voices[0])
	}
	if voices[1].ID != "EXAVITQu4vr4xnSDxMaL" || voices[1].Name != "Bella" {
		t.Errorf("voice[1] = %+v", voices[1])
	}
}

func TestElevenLabsVoicesAuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key sk-elevenlabs-secret-5678"}}`))
	}))
	defer srv.Close()

	adapter := &ElevenLabsAdapter{
		providerID: "elevenlabs",
		baseURL:    srv.URL,
		apiKey:     "sk-elevenlabs-secret-5678",
		client:     &http.Client{},
	}
	var adapterIf Adapter = adapter
	vl, ok := adapterIf.(VoiceLister)
	if !ok {
		t.Fatal("adapter does not implement VoiceLister")
	}
	_, err := vl.Voices(context.Background())
	if err == nil {
		t.Fatal("expected error for auth failure")
	}
	if ipcCode(t, err) != ipc.CodeProviderUnavailable {
		t.Errorf("code = %s (%v)", ipcCode(t, err), err)
	}
	if strings.Contains(err.Error(), "sk-elevenlabs-secret-5678") {
		t.Errorf("API key leaked into error: %v", err)
	}
}
