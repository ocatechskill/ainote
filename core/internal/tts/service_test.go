package tts

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ainote/ainote/core/internal/ipc"
)

type fakeTTSAdapter struct {
	mu       sync.Mutex
	calls    int
	lastReq  Request
	audio    []byte
	mimeType string
	ext      string
	format   string
	err      error
}

func (f *fakeTTSAdapter) ProviderID() string { return "fake" }

func (f *fakeTTSAdapter) Synthesize(ctx context.Context, req Request) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastReq = req
	if f.err != nil {
		return Result{}, f.err
	}
	audio := f.audio
	if audio == nil {
		audio = []byte("fake-audio-" + req.Text)
	}
	ext, format, mime := f.ext, f.format, f.mimeType
	if ext == "" {
		ext = "mp3"
	}
	if format == "" {
		format = "mp3"
	}
	if mime == "" {
		mime = "audio/mpeg"
	}
	return Result{Audio: audio, MimeType: mime, Ext: ext, Format: format, Bytes: len(audio)}, nil
}

func (f *fakeTTSAdapter) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func newTestTTSService(t *testing.T, fake *fakeTTSAdapter) (*Service, *Cache) {
	t.Helper()
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	svc := NewServiceWithCache(nil, cache)
	svc.SetAdapterFactory(func(providerID string) (Adapter, error) {
		if providerID == "missing" {
			return nil, ipc.Err(ipc.CodeNotFound, "provider is not configured: missing")
		}
		return fake, nil
	})
	return svc, cache
}

func validInput() SynthesizeInput {
	return SynthesizeInput{
		Provider: "groq",
		Model:    "playai-tts",
		Voice:    "Fritz-PlayAI",
		Text:     "Hello from AINote",
		Format:   "mp3",
	}
}

func TestSynthesizeCachesByRequestHash(t *testing.T) {
	fake := &fakeTTSAdapter{}
	svc, cache := newTestTTSService(t, fake)

	in := validInput()
	first, err := svc.Synthesize(context.Background(), in)
	if err != nil {
		t.Fatalf("Synthesize 1: %v", err)
	}
	if first.Cached {
		t.Error("first call should not be cached")
	}
	if fake.callCount() != 1 {
		t.Errorf("adapter calls = %d, want 1", fake.callCount())
	}
	if first.AssetID != AssetIDFor(in) {
		t.Errorf("assetID = %q, want %q", first.AssetID, AssetIDFor(in))
	}
	if first.Bytes != int64(len("fake-audio-Hello from AINote")) || first.MimeType != "audio/mpeg" || first.Ext != "mp3" || first.Format != "mp3" {
		t.Errorf("output = %+v", first)
	}
	if fake.lastReq.Speed != 0 || fake.lastReq.Text != in.Text || fake.lastReq.Voice != in.Voice || fake.lastReq.Model != in.Model || fake.lastReq.Format != "mp3" {
		t.Errorf("adapter request = %+v", fake.lastReq)
	}

	// Second identical call is served from cache.
	second, err := svc.Synthesize(context.Background(), in)
	if err != nil {
		t.Fatalf("Synthesize 2: %v", err)
	}
	if !second.Cached {
		t.Error("second call should be cached")
	}
	if fake.callCount() != 1 {
		t.Errorf("adapter calls after cache hit = %d, want 1", fake.callCount())
	}
	if second.AssetID != first.AssetID || second.Bytes != first.Bytes {
		t.Errorf("cached output differs: %+v vs %+v", first, second)
	}

	// Normalization: whitespace variants of the same request hit the cache too.
	spaced := in
	spaced.Text = "  " + in.Text + "  "
	spaced.Format = "MP3"
	third, err := svc.Synthesize(context.Background(), spaced)
	if err != nil {
		t.Fatalf("Synthesize 3: %v", err)
	}
	if !third.Cached || third.AssetID != first.AssetID || fake.callCount() != 1 {
		t.Errorf("normalized request should hit cache: %+v calls=%d", third, fake.callCount())
	}

	// A different text produces a different asset and a new provider call.
	other := in
	other.Text = "Different text"
	fourth, err := svc.Synthesize(context.Background(), other)
	if err != nil {
		t.Fatalf("Synthesize 4: %v", err)
	}
	if fourth.Cached || fourth.AssetID == first.AssetID || fake.callCount() != 2 {
		t.Errorf("different text: %+v calls=%d", fourth, fake.callCount())
	}

	// Speed is part of the cache key.
	fast := in
	fast.Speed = 1.5
	fifth, err := svc.Synthesize(context.Background(), fast)
	if err != nil {
		t.Fatalf("Synthesize 5: %v", err)
	}
	if fifth.Cached || fifth.AssetID == first.AssetID || fake.callCount() != 3 {
		t.Errorf("different speed: %+v calls=%d", fifth, fake.callCount())
	}

	// The cached audio is retrievable and matches what the adapter returned.
	chunk, err := cache.ReadChunk(first.AssetID, 0, DefaultReadChunkBytes)
	if err != nil {
		t.Fatalf("ReadChunk: %v", err)
	}
	if string(chunk.Data) != "fake-audio-Hello from AINote" || !chunk.EOF {
		t.Errorf("cached audio = %q eof=%v", chunk.Data, chunk.EOF)
	}
}

func TestSynthesizeValidation(t *testing.T) {
	fake := &fakeTTSAdapter{}
	svc, _ := newTestTTSService(t, fake)

	longText := strings.Repeat("a", 20001)
	cases := []struct {
		name     string
		mutate   func(*SynthesizeInput)
		wantCode string
	}{
		{name: "missing provider", mutate: func(in *SynthesizeInput) { in.Provider = "" }, wantCode: ipc.CodeBadRequest},
		{name: "missing model", mutate: func(in *SynthesizeInput) { in.Model = "" }, wantCode: ipc.CodeBadRequest},
		{name: "missing voice", mutate: func(in *SynthesizeInput) { in.Voice = "" }, wantCode: ipc.CodeBadRequest},
		{name: "missing text", mutate: func(in *SynthesizeInput) { in.Text = "   " }, wantCode: ipc.CodeBadRequest},
		{name: "text too long", mutate: func(in *SynthesizeInput) { in.Text = longText }, wantCode: ipc.CodeBadRequest},
		{name: "unsupported format", mutate: func(in *SynthesizeInput) { in.Format = "ogg" }, wantCode: ipc.CodeUnsupported},
		{name: "speed too low", mutate: func(in *SynthesizeInput) { in.Speed = 0.1 }, wantCode: ipc.CodeBadRequest},
		{name: "speed too high", mutate: func(in *SynthesizeInput) { in.Speed = 4.1 }, wantCode: ipc.CodeBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := validInput()
			tc.mutate(&in)
			_, err := svc.Synthesize(context.Background(), in)
			if err == nil || ipcCode(t, err) != tc.wantCode {
				t.Errorf("got %v, want %s", err, tc.wantCode)
			}
		})
	}
	if fake.callCount() != 0 {
		t.Errorf("adapter should not be called for invalid input; calls=%d", fake.callCount())
	}
}

func TestSynthesizeAdapterAndProviderErrorsAreNotCached(t *testing.T) {
	fake := &fakeTTSAdapter{err: ipc.ErrDetails(ipc.CodeProviderUnavailable, "bad voice", ErrorInfo{Code: "E_UNSUPPORTED", HTTP: 400})}
	svc, cache := newTestTTSService(t, fake)

	in := validInput()
	_, err := svc.Synthesize(context.Background(), in)
	if err == nil || ipcCode(t, err) != ipc.CodeProviderUnavailable {
		t.Fatalf("expected provider error, got %v", err)
	}
	if _, statErr := cache.Stat(AssetIDFor(in)); statErr == nil {
		t.Error("failed synthesis must not create a cache entry")
	}

	// Provider lookup failure.
	missing := validInput()
	missing.Provider = "missing"
	_, err = svc.Synthesize(context.Background(), missing)
	if err == nil || ipcCode(t, err) != ipc.CodeNotFound {
		t.Errorf("missing provider: %v", err)
	}

	// Recovery: after the adapter error is fixed, the same request succeeds.
	fake.mu.Lock()
	fake.err = nil
	fake.mu.Unlock()
	out, err := svc.Synthesize(context.Background(), in)
	if err != nil || out.Cached {
		t.Errorf("retry after failure: out=%+v err=%v", out, err)
	}
}

func TestSynthesizeHandlers(t *testing.T) {
	fake := &fakeTTSAdapter{audio: []byte("0123456789abcdefghij"), mimeType: "audio/wav", ext: "wav", format: "wav"}
	svc, _ := newTestTTSService(t, fake)
	router := ipc.NewRouter()
	svc.RegisterHandlers(router)

	dispatch := func(method, params string) ipc.Response {
		return router.Dispatch(context.Background(), ipc.Request{V: ipc.Version, ID: "1", Method: method, Params: json.RawMessage(params)})
	}

	// tts.synthesize
	resp := dispatch("tts.synthesize", `{"provider":"groq","model":"playai-tts","voice":"Fritz-PlayAI","text":"hello","format":"wav","speed":1.25}`)
	if !resp.OK {
		t.Fatalf("tts.synthesize failed: %+v", resp.Error)
	}
	raw, _ := json.Marshal(resp.Result)
	var out SynthesizeOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode synthesize output: %v", err)
	}
	if !IsValidAssetID(out.AssetID) || out.Bytes != 20 || out.Cached || out.MimeType != "audio/wav" || out.Ext != "wav" {
		t.Errorf("synthesize output = %+v", out)
	}
	if fake.lastReq.Speed != 1.25 || fake.lastReq.Format != "wav" {
		t.Errorf("adapter request = %+v", fake.lastReq)
	}

	// Invalid JSON and validation errors.
	if r := dispatch("tts.synthesize", `not-json`); r.OK || r.Error == nil || r.Error.Code != ipc.CodeBadRequest {
		t.Errorf("bad json: %+v", r)
	}
	if r := dispatch("tts.synthesize", `{"provider":"groq"}`); r.OK || r.Error == nil || r.Error.Code != ipc.CodeBadRequest {
		t.Errorf("validation: %+v", r)
	}

	// assets.stat
	resp = dispatch("assets.stat", `{"assetId":"`+out.AssetID+`"}`)
	if !resp.OK {
		t.Fatalf("assets.stat failed: %+v", resp.Error)
	}
	raw, _ = json.Marshal(resp.Result)
	var statOut struct {
		Asset AssetMeta `json:"asset"`
	}
	if err := json.Unmarshal(raw, &statOut); err != nil {
		t.Fatalf("decode stat: %v", err)
	}
	if statOut.Asset.ID != out.AssetID || statOut.Asset.MimeType != "audio/wav" || statOut.Asset.Bytes != 20 {
		t.Errorf("asset meta = %+v", statOut.Asset)
	}

	// assets.readChunk (paginated)
	var assembled []byte
	offset := int64(0)
	for page := 0; page < 10; page++ {
		resp = dispatch("assets.readChunk", `{"assetId":"`+out.AssetID+`","offset":`+itoa(offset)+`,"length":7}`)
		if !resp.OK {
			t.Fatalf("assets.readChunk failed: %+v", resp.Error)
		}
		raw, _ = json.Marshal(resp.Result)
		var chunkResp struct {
			Chunk struct {
				AssetID    string `json:"assetId"`
				MimeType   string `json:"mimeType"`
				Data       string `json:"data"`
				Offset     int64  `json:"offset"`
				Length     int    `json:"length"`
				NextOffset int64  `json:"nextOffset"`
				EOF        bool   `json:"eof"`
				TotalBytes int64  `json:"totalBytes"`
			} `json:"chunk"`
		}
		if err := json.Unmarshal(raw, &chunkResp); err != nil {
			t.Fatalf("decode chunk: %v", err)
		}
		c := chunkResp.Chunk
		if c.AssetID != out.AssetID || c.MimeType != "audio/wav" || c.TotalBytes != 20 || c.Offset != offset {
			t.Errorf("chunk meta = %+v", c)
		}
		data, derr := base64.StdEncoding.DecodeString(c.Data)
		if derr != nil {
			t.Fatalf("chunk base64: %v", derr)
		}
		if len(data) != c.Length {
			t.Errorf("chunk length mismatch: %d vs %d", len(data), c.Length)
		}
		assembled = append(assembled, data...)
		offset = c.NextOffset
		if c.EOF {
			break
		}
	}
	if string(assembled) != "0123456789abcdefghij" {
		t.Errorf("assembled = %q", assembled)
	}

	// assets.readChunk error paths.
	if r := dispatch("assets.readChunk", `{"assetId":"bad"}`); r.OK || r.Error == nil || r.Error.Code != ipc.CodeBadRequest {
		t.Errorf("bad asset id: %+v", r)
	}
	if r := dispatch("assets.readChunk", `{"assetId":"`+AssetIDFor(validInput())+`"}`); r.OK || r.Error == nil || r.Error.Code != ipc.CodeNotFound {
		t.Errorf("missing asset: %+v", r)
	}

	// assets.export
	dest := filepath.Join(t.TempDir(), "speech.wav")
	resp = dispatch("assets.export", `{"assetId":"`+out.AssetID+`","path":`+jsonString(dest)+`}`)
	if !resp.OK {
		t.Fatalf("assets.export failed: %+v", resp.Error)
	}
	exported, rerr := os.ReadFile(dest)
	if rerr != nil || string(exported) != "0123456789abcdefghij" {
		t.Errorf("exported file: %q err=%v", exported, rerr)
	}
	if r := dispatch("assets.export", `{"assetId":"`+out.AssetID+`","path":""}`); r.OK || r.Error == nil || r.Error.Code != ipc.CodeBadRequest {
		t.Errorf("export empty path: %+v", r)
	}

	// assets.delete then stat -> not found.
	resp = dispatch("assets.delete", `{"assetId":"`+out.AssetID+`"}`)
	if !resp.OK {
		t.Fatalf("assets.delete failed: %+v", resp.Error)
	}
	if r := dispatch("assets.stat", `{"assetId":"`+out.AssetID+`"}`); r.OK || r.Error == nil || r.Error.Code != ipc.CodeNotFound {
		t.Errorf("stat after delete: %+v", r)
	}

	// Handler input validation.
	for _, method := range []string{"assets.stat", "assets.readChunk", "assets.export", "assets.delete"} {
		if r := dispatch(method, `{bad`); r.OK || r.Error == nil || r.Error.Code != ipc.CodeBadRequest {
			t.Errorf("%s bad json: %+v", method, r)
		}
	}
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// TestSynthesizeNoHTTPDetailsInCacheMeta ensures cached metadata stays free of
// provider URLs and secrets even after a real HTTP synthesis.
func TestSynthesizeNoHTTPDetailsInCacheMeta(t *testing.T) {
	srv := newAudioServer(t, []byte("ID3-audio"))
	defer srv.Close()

	svc, cache := newTestTTSService(t, &fakeTTSAdapter{})
	// Point the service at a real adapter factory using the HTTP adapter.
	httpAdapter := &OpenAITTSAdapter{
		providerID: "openai",
		baseURL:    srv.URL,
		authHeader: "Authorization",
		authScheme: "Bearer",
		apiKey:     testKey,
		client:     &http.Client{},
		timeout:    DefaultTimeout,
	}
	svc.SetAdapterFactory(func(string) (Adapter, error) { return httpAdapter, nil })

	in := SynthesizeInput{Provider: "openai", Model: "tts-1", Voice: "alloy", Text: "secret note text", Format: "mp3"}
	out, err := svc.Synthesize(context.Background(), in)
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	metaBytes, err := os.ReadFile(filepath.Join(cache.Dir(), out.AssetID+".json"))
	if err != nil {
		t.Fatalf("read meta: %v", err)
	}
	meta := string(metaBytes)
	for _, forbidden := range []string{srv.URL, "http://", testKey, "secret note text", "alloy", "tts-1"} {
		if strings.Contains(meta, forbidden) {
			t.Errorf("cache metadata contains %q: %s", forbidden, meta)
		}
	}
	entries, _ := os.ReadDir(cache.Dir())
	for _, e := range entries {
		data, _ := os.ReadFile(filepath.Join(cache.Dir(), e.Name()))
		if strings.Contains(string(data), testKey) || strings.Contains(string(data), srv.URL) {
			t.Errorf("cache file %s contains secret/URL data", e.Name())
		}
	}
}

func newAudioServer(t *testing.T, audio []byte) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/audio/speech", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(audio)
	})
	return httptest.NewServer(mux)
}
