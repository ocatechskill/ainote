package stt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/providerconfig"
)

const testKey = "sk-test-secret-key-1234"

func testAdapter(baseURL, transport string) *OpenAICompatibleAdapter {
	return &OpenAICompatibleAdapter{
		providerID: "groq",
		transport:  transport,
		baseURL:    baseURL,
		authHeader: "Authorization",
		authScheme: "Bearer",
		apiKey:     testKey,
		limits:     LimitsFor("groq"),
		client:     &http.Client{},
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

func TestMultipartTranscribe(t *testing.T) {
	audioBytes := []byte("RIFF-fake-wav-bytes-0123456789")
	var gotModel, gotFormat, gotLang, gotPrompt, gotFilename string
	var gotFile []byte
	var gotAuth, gotPath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if r.Header.Get("User-Agent") == "" {
			t.Errorf("missing user agent")
		}
		mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "multipart/form-data" {
			t.Errorf("unexpected content type %q (%v)", r.Header.Get("Content-Type"), err)
			http.Error(w, "bad content type", http.StatusBadRequest)
			return
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("read multipart: %v", err)
				return
			}
			data, _ := io.ReadAll(part)
			switch part.FormName() {
			case "file":
				gotFilename = part.FileName()
				gotFile = data
			case "model":
				gotModel = string(data)
			case "response_format":
				gotFormat = string(data)
			case "language":
				gotLang = string(data)
			case "prompt":
				gotPrompt = string(data)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":" hello world ","language":"english","duration":2.5,"segments":[{"start":0,"end":1.2,"text":"hello"},{"start":1.2,"end":2.5,"text":" world "}],"usage":{"type":"duration","seconds":2.5}}`))
	}))
	defer srv.Close()

	adapter := testAdapter(srv.URL, TransportOpenAIMultipart)
	adapter.providerID = "groq"

	res, err := adapter.Transcribe(context.Background(), Request{
		Audio:    audioBytes,
		Filename: "clip.wav",
		Model:    "whisper-large-v3-turbo",
		Language: "en",
		Prompt:   "AINote, Groq",
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if gotPath != "/audio/transcriptions" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != "Bearer "+testKey {
		t.Errorf("auth header = %q", gotAuth)
	}
	if gotModel != "whisper-large-v3-turbo" || gotFormat != "json" || gotLang != "en" || gotPrompt != "AINote, Groq" {
		t.Errorf("form fields: model=%q format=%q lang=%q prompt=%q", gotModel, gotFormat, gotLang, gotPrompt)
	}
	if gotFilename != "clip.wav" || !bytes.Equal(gotFile, audioBytes) {
		t.Errorf("file part: name=%q bytes=%d", gotFilename, len(gotFile))
	}
	if res.Text != "hello world" {
		t.Errorf("text = %q", res.Text)
	}
	if res.Language != "english" || res.DurationMs != 2500 {
		t.Errorf("language=%q durationMs=%d", res.Language, res.DurationMs)
	}
	if len(res.Segments) != 2 || res.Segments[1].Text != "world" || res.Segments[1].End != 2.5 {
		t.Errorf("segments = %+v", res.Segments)
	}
	if res.Usage == nil || res.Usage.Seconds != 2.5 || res.Usage.Type != "duration" {
		t.Errorf("usage = %+v", res.Usage)
	}
	if res.Provider != "groq" || res.Transport != TransportOpenAIMultipart || res.Model != "whisper-large-v3-turbo" {
		t.Errorf("metadata: provider=%q transport=%q model=%q", res.Provider, res.Transport, res.Model)
	}
}

func TestMultipartOmitsOptionalFields(t *testing.T) {
	audioBytes := []byte("wav")
	var fields []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mediaType, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType != "multipart/form-data" {
			t.Errorf("media type = %q", mediaType)
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("multipart: %v", err)
				break
			}
			fields = append(fields, part.FormName())
			_, _ = io.Copy(io.Discard, part)
		}
		_, _ = w.Write([]byte(`{"text":"ok"}`))
	}))
	defer srv.Close()

	adapter := testAdapter(srv.URL, TransportOpenAIMultipart)
	res, err := adapter.Transcribe(context.Background(), Request{Audio: audioBytes, Model: "whisper-1"})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if res.Text != "ok" {
		t.Errorf("text = %q", res.Text)
	}
	joined := "," + strings.Join(fields, ",") + ","
	for _, f := range fields {
		if f == "language" || f == "prompt" {
			t.Errorf("optional field %q should be omitted", f)
		}
	}
	if !strings.Contains(joined, ",file,") || !strings.Contains(joined, ",model,") || !strings.Contains(joined, ",response_format,") {
		t.Errorf("missing expected fields: %v", fields)
	}
}

func TestOpenRouterJSONTranscribe(t *testing.T) {
	audioBytes := []byte("RIFF-openrouter-audio")
	var gotPath, gotAuth, gotTitle, gotModel, gotFormat, gotLang, gotPrompt, gotData string
	var gotCT string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotTitle = r.Header.Get("X-Title")
		gotCT = r.Header.Get("Content-Type")
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Model      string `json:"model"`
			Language   string `json:"language"`
			Prompt     string `json:"prompt"`
			InputAudio struct {
				Data   string `json:"data"`
				Format string `json:"format"`
			} `json:"input_audio"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("decode body: %v", err)
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		gotModel = payload.Model
		gotLang = payload.Language
		gotPrompt = payload.Prompt
		gotData = payload.InputAudio.Data
		gotFormat = payload.InputAudio.Format
		_, _ = w.Write([]byte(`{"text":"transcribed by openrouter","usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer srv.Close()

	adapter := testAdapter(srv.URL, TransportOpenRouterJSON)
	adapter.providerID = "openrouter"

	res, err := adapter.Transcribe(context.Background(), Request{
		Audio:    audioBytes,
		Filename: "meeting.MP3",
		Model:    "openai/whisper-large-v3-turbo",
		Language: "en",
		Prompt:   "names",
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if gotPath != "/audio/transcriptions" || gotCT != "application/json" {
		t.Errorf("path=%q content-type=%q", gotPath, gotCT)
	}
	if gotAuth != "Bearer "+testKey || gotTitle != "AINote" {
		t.Errorf("headers: auth=%q title=%q", gotAuth, gotTitle)
	}
	if gotModel != "openai/whisper-large-v3-turbo" || gotLang != "en" || gotPrompt != "names" || gotFormat != "mp3" {
		t.Errorf("payload: model=%q lang=%q prompt=%q format=%q", gotModel, gotLang, gotPrompt, gotFormat)
	}
	decoded, _ := base64.StdEncoding.DecodeString(gotData)
	if !bytes.Equal(decoded, audioBytes) {
		t.Errorf("input_audio.data did not round-trip the audio")
	}
	if res.Text != "transcribed by openrouter" {
		t.Errorf("text = %q", res.Text)
	}
	if res.Usage == nil || res.Usage.TotalTokens != 15 || res.Usage.PromptTokens != 10 || res.Usage.CompletionTokens != 5 {
		t.Errorf("usage = %+v", res.Usage)
	}
	if res.Provider != "openrouter" || res.Transport != TransportOpenRouterJSON {
		t.Errorf("provider=%q transport=%q", res.Provider, res.Transport)
	}
}

func TestTranscriptFromSegmentsOnly(t *testing.T) {
	body := []byte(`{"segments":[{"start":0,"end":1,"text":" Hello "},{"start":1,"end":2,"text":""},{"start":2,"end":3,"text":"there"}]}`)
	res, err := parseResponse(body, "groq", TransportOpenAIMultipart, "whisper-large-v3-turbo")
	if err != nil {
		t.Fatalf("parseResponse: %v", err)
	}
	if res.Text != "Hello there" {
		t.Errorf("text = %q", res.Text)
	}
	if len(res.Segments) != 2 {
		t.Errorf("segments = %+v", res.Segments)
	}
}

func TestParseEmptyTranscriptIsNotAnError(t *testing.T) {
	res, err := parseResponse([]byte(`{"text":"   "}`), "groq", TransportOpenAIMultipart, "whisper-1")
	if err != nil {
		t.Fatalf("parseResponse: %v", err)
	}
	if res.Text != "" {
		t.Errorf("text = %q, want empty", res.Text)
	}
}

func TestParseErrorEnvelopeWithHTTP200(t *testing.T) {
	_, err := parseResponse([]byte(`{"error":{"message":"quota exceeded","type":"insufficient_quota"}}`), "groq", TransportOpenAIMultipart, "whisper-1")
	if err == nil {
		t.Fatal("expected error")
	}
	if ipcCode(t, err) != ipc.CodeProviderUnavailable {
		t.Errorf("code = %s", ipcCode(t, err))
	}
	if !strings.Contains(err.Error(), "quota exceeded") {
		t.Errorf("message = %q", err.Error())
	}
}

func TestParseInvalidJSON(t *testing.T) {
	_, err := parseResponse([]byte(`<html>oops sk-test-secret-key-1234</html>`), "groq", TransportOpenAIMultipart, "whisper-1")
	if err == nil {
		t.Fatal("expected error")
	}
	if ipcCode(t, err) != ipc.CodeProviderUnavailable {
		t.Errorf("code = %s", ipcCode(t, err))
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		ct         string
		wantCode   string
		wantDetail string
	}{
		{
			name:       "401 unauthorized",
			status:     http.StatusUnauthorized,
			body:       `{"error":{"message":"Invalid API key sk-test-secret-key-1234","type":"invalid_request_error"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeProviderUnavailable,
			wantDetail: "E_AUTH",
		},
		{
			name:       "403 forbidden",
			status:     http.StatusForbidden,
			body:       `{"error":{"message":"forbidden"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeProviderUnavailable,
			wantDetail: "E_AUTH",
		},
		{
			name:       "429 rate limited",
			status:     http.StatusTooManyRequests,
			body:       `{"error":{"message":"Rate limit reached"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeProviderUnavailable,
			wantDetail: "E_RATE_LIMIT",
		},
		{
			name:       "413 payload too large",
			status:     http.StatusRequestEntityTooLarge,
			body:       `{"error":{"message":"Request Entity Too Large"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeFileTooLarge,
			wantDetail: "E_FILE_TOO_LARGE",
		},
		{
			name:       "400 file too large message",
			status:     http.StatusBadRequest,
			body:       `{"error":{"message":"File size exceeds the maximum allowed size of 25 MB"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeFileTooLarge,
			wantDetail: "E_FILE_TOO_LARGE",
		},
		{
			name:       "400 unsupported model",
			status:     http.StatusBadRequest,
			body:       `{"error":{"message":"model not found: whisper-0"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeUnsupported,
			wantDetail: "E_UNSUPPORTED",
		},
		{
			name:       "415 unsupported media",
			status:     http.StatusUnsupportedMediaType,
			body:       `{"error":{"message":"Unsupported audio format"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeUnsupported,
			wantDetail: "E_UNSUPPORTED",
		},
		{
			name:       "503 provider unavailable",
			status:     http.StatusServiceUnavailable,
			body:       `{"error":{"message":"Service temporarily unavailable"}}`,
			ct:         "application/json",
			wantCode:   ipc.CodeProviderUnavailable,
			wantDetail: "E_PROVIDER_UNAVAILABLE",
		},
		{
			name:       "500 html body",
			status:     http.StatusInternalServerError,
			body:       `<html><body>Internal error sk-test-secret-key-1234</body></html>`,
			ct:         "text/html",
			wantCode:   ipc.CodeProviderUnavailable,
			wantDetail: "E_PROVIDER_UNAVAILABLE",
		},
		{
			name:       "402 payment required",
			status:     http.StatusPaymentRequired,
			body:       `{"error":{"message":"Insufficient credits"}}`,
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

			adapter := testAdapter(srv.URL, TransportOpenAIMultipart)
			_, err := adapter.Transcribe(context.Background(), Request{Audio: []byte("audio"), Model: "whisper-1"})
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
				t.Errorf("API key leaked into error: %q / %q", err.Error(), info.Message)
			}
		})
	}
}

func TestMultipartLimitMapsToFileTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = w.Write([]byte(`{"error":{"message":"too big"}}`))
	}))
	defer srv.Close()

	adapter := testAdapter(srv.URL, TransportOpenAIMultipart)
	adapter.providerID = "openai"
	_, err := adapter.Transcribe(context.Background(), Request{Audio: []byte("audio"), Model: "whisper-1"})
	if err == nil || ipcCode(t, err) != ipc.CodeFileTooLarge {
		t.Fatalf("expected E_FILE_TOO_LARGE, got %v", err)
	}
}

func TestPreflightSizeLimitSkipsNetwork(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"text":"should not be called"}`))
	}))
	defer srv.Close()

	adapter := testAdapter(srv.URL, TransportOpenAIMultipart)
	adapter.limits.MaxUploadBytes = 8

	_, err := adapter.Transcribe(context.Background(), Request{Audio: []byte("123456789"), Model: "whisper-1"})
	if err == nil {
		t.Fatal("expected error")
	}
	if ipcCode(t, err) != ipc.CodeFileTooLarge {
		t.Errorf("code = %s (%v)", ipcCode(t, err), err)
	}
	if detail := ipcDetail(t, err); detail.Code != "E_FILE_TOO_LARGE" {
		t.Errorf("detail code = %q", detail.Code)
	}
	if hits.Load() != 0 {
		t.Errorf("network was called %d times, want 0", hits.Load())
	}
}

func TestEmptyAudioAndMissingModel(t *testing.T) {
	adapter := testAdapter("http://127.0.0.1:1", TransportOpenAIMultipart)

	_, err := adapter.Transcribe(context.Background(), Request{Model: "whisper-1"})
	if err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
		t.Errorf("empty audio: %v", err)
	}

	_, err = adapter.Transcribe(context.Background(), Request{Audio: []byte("audio")})
	if err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
		t.Errorf("missing model: %v", err)
	}
}

func TestTimeout(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-done:
		}
		_, _ = w.Write([]byte(`{"text":"late"}`))
	}))
	defer func() {
		close(done)
		srv.Close()
	}()

	adapter := testAdapter(srv.URL, TransportOpenAIMultipart)
	adapter.limits.DefaultTimeoutMs = 25

	start := time.Now()
	_, err := adapter.Transcribe(context.Background(), Request{Audio: []byte("audio"), Model: "whisper-1"})
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if ipcCode(t, err) != ipc.CodeTimeout {
		t.Errorf("code = %s (%v)", ipcCode(t, err), err)
	}
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Errorf("timeout not enforced: elapsed %v", elapsed)
	}
}

func TestContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"text":"ok"}`))
	}))
	defer srv.Close()

	adapter := testAdapter(srv.URL, TransportOpenAIMultipart)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := adapter.Transcribe(ctx, Request{Audio: []byte("audio"), Model: "whisper-1"})
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if ipcCode(t, err) != ipc.CodeBadRequest {
		t.Errorf("code = %s (%v)", ipcCode(t, err), err)
	}
}

func TestNetworkErrorHidesKey(t *testing.T) {
	adapter := testAdapter("http://127.0.0.1:1", TransportOpenAIMultipart)
	_, err := adapter.Transcribe(context.Background(), Request{Audio: []byte("audio"), Model: "whisper-1"})
	if err == nil {
		t.Fatal("expected network error")
	}
	if ipcCode(t, err) != ipc.CodeProviderUnavailable {
		t.Errorf("code = %s", ipcCode(t, err))
	}
	if strings.Contains(err.Error(), testKey) {
		t.Errorf("API key leaked: %v", err)
	}
}

func TestOversizedResponseIsRejected(t *testing.T) {
	big := `{"text":"` + strings.Repeat("a", maxSTTResponseBytes+10) + `"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(big))
	}))
	defer srv.Close()

	adapter := testAdapter(srv.URL, TransportOpenAIMultipart)
	_, err := adapter.Transcribe(context.Background(), Request{Audio: []byte("audio"), Model: "whisper-1"})
	if err == nil {
		t.Fatal("expected oversized response error")
	}
	if ipcCode(t, err) != ipc.CodeProviderUnavailable {
		t.Errorf("code = %s (%v)", ipcCode(t, err), err)
	}
}

func TestLimits(t *testing.T) {
	for _, id := range SupportedProviders {
		l := LimitsFor(id)
		if l.ProviderID != id {
			t.Errorf("%s: providerID = %q", id, l.ProviderID)
		}
		if l.MaxUploadBytes <= 0 {
			t.Errorf("%s: MaxUploadBytes = %d", id, l.MaxUploadBytes)
		}
		if len(l.SupportedFormats) == 0 {
			t.Errorf("%s: no supported formats", id)
		}
		if l.DefaultTimeoutMs <= 0 {
			t.Errorf("%s: default timeout = %d", id, l.DefaultTimeoutMs)
		}
	}
	if got := LimitsFor("openrouter").Transport; got != TransportOpenRouterJSON {
		t.Errorf("openrouter transport = %q", got)
	}
	for _, id := range []string{"groq", "openai", "custom"} {
		if got := LimitsFor(id).Transport; got != TransportOpenAIMultipart {
			t.Errorf("%s transport = %q", id, got)
		}
	}
}

func TestNewAdapterUnsupportedProvider(t *testing.T) {
	_, err := NewAdapter("elevenlabs", providerconfig.ProviderConfig{ProviderID: "elevenlabs", BaseURL: "https://api.elevenlabs.io"}, nil)
	if err == nil {
		t.Fatal("expected unsupported error")
	}
	if ipcCode(t, err) != ipc.CodeUnsupported {
		t.Errorf("code = %s (%v)", ipcCode(t, err), err)
	}
}

func TestNewAdapterRequiresBaseURLForCustom(t *testing.T) {
	_, err := NewAdapter("custom", providerconfig.ProviderConfig{ProviderID: "custom"}, nil)
	if err == nil {
		t.Fatal("expected bad request error")
	}
	if ipcCode(t, err) != ipc.CodeBadRequest {
		t.Errorf("code = %s (%v)", ipcCode(t, err), err)
	}
}

func TestNewAdapterUsesPresetBaseURL(t *testing.T) {
	// No key configured: constructor must not touch the keychain or fail.
	a, err := NewAdapter("groq", providerconfig.ProviderConfig{ProviderID: "groq"}, nil)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	impl, ok := a.(*OpenAICompatibleAdapter)
	if !ok {
		t.Fatalf("adapter type = %T", a)
	}
	if impl.baseURL != "https://api.groq.com/openai/v1" {
		t.Errorf("baseURL = %q", impl.baseURL)
	}
	if impl.transport != TransportOpenAIMultipart {
		t.Errorf("transport = %q", impl.transport)
	}
	if a.ProviderID() != "groq" {
		t.Errorf("providerID = %q", a.ProviderID())
	}
	if a.Limits().ProviderID != "groq" {
		t.Errorf("limits providerID = %q", a.Limits().ProviderID)
	}
}

func TestSTTLimitsHandler(t *testing.T) {
	router := ipc.NewRouter()
	NewService(nil).RegisterHandlers(router)

	dispatch := func(params string) ipc.Response {
		return router.Dispatch(context.Background(), ipc.Request{
			V: ipc.Version, ID: "1", Method: "stt.limits", Params: json.RawMessage(params),
		})
	}

	resp := dispatch(`{}`)
	if !resp.OK {
		t.Fatalf("stt.limits failed: %+v", resp.Error)
	}
	raw, _ := json.Marshal(resp.Result)
	var out struct {
		Providers []Limits `json:"providers"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(out.Providers) != len(SupportedProviders) {
		t.Errorf("providers = %d, want %d", len(out.Providers), len(SupportedProviders))
	}

	resp = dispatch(`{"provider":"openrouter"}`)
	if !resp.OK {
		t.Fatalf("stt.limits provider failed: %+v", resp.Error)
	}
	raw, _ = json.Marshal(resp.Result)
	var single struct {
		Limits Limits `json:"limits"`
	}
	if err := json.Unmarshal(raw, &single); err != nil {
		t.Fatalf("decode single result: %v", err)
	}
	if single.Limits.Transport != TransportOpenRouterJSON {
		t.Errorf("openrouter transport = %q", single.Limits.Transport)
	}

	resp = dispatch(`not-json`)
	if resp.OK || resp.Error == nil || resp.Error.Code != ipc.CodeBadRequest {
		t.Errorf("invalid params: ok=%v error=%+v", resp.OK, resp.Error)
	}
}

func TestServiceAdapterErrors(t *testing.T) {
	svc := NewService(nil)
	_, err := svc.Adapter("groq")
	if err == nil || ipcCode(t, err) != ipc.CodeInternal {
		t.Errorf("nil provider config service: %v", err)
	}
	_, err = svc.Adapter("")
	if err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
		t.Errorf("empty provider: %v", err)
	}
	_, err = svc.Transcribe(context.Background(), "groq", Request{})
	if err == nil {
		t.Error("expected adapter error from Transcribe")
	}
}
