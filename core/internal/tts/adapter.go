// Package tts implements OpenAI-style speech synthesis for the 1A providers
// (Groq, OpenRouter, OpenAI, Custom) and a content-addressed local asset cache.
package tts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/logging"
	"github.com/ainote/ainote/core/internal/providercatalog"
	"github.com/ainote/ainote/core/internal/providerconfig"
)

const (
	// MaxAudioBytes caps a single synthesized audio response.
	MaxAudioBytes = 24 << 20

	maxTTSErrorBytes = 512 << 10
	maxTTSErrorChars = 400
	// DefaultTimeout is the default synthesis timeout.
	DefaultTimeout = 60 * time.Second
)

// SupportedProviders lists the providers with TTS adapters in 1A, in priority order.
var SupportedProviders = []string{"groq", "openrouter", "openai", "custom"}

// SupportedFormats lists the accepted requested audio formats (OpenAI
// response_format values).
var SupportedFormats = []string{"mp3", "wav", "opus", "flac", "aac", "pcm"}

// Request is a speech synthesis request.
type Request struct {
	Text   string
	Model  string
	Voice  string
	Format string  // mp3 (default), wav, opus, flac, aac, pcm
	Speed  float64 // optional, 0.25–4.0; 0 or 1 means provider default
}

// Result is a successful synthesis. Audio is never logged.
type Result struct {
	Audio    []byte
	MimeType string
	Ext      string
	Format   string
	Bytes    int
}

// Adapter synthesizes speech with a single provider.
type Adapter interface {
	Synthesize(ctx context.Context, req Request) (Result, error)
	ProviderID() string
}

// VoiceLister is an optional interface that TTS adapters may implement to
// enumerate available voices. Adapters that don't implement it simply don't
// offer voice discovery through the voices.list IPC method.
type VoiceLister interface {
	Voices(ctx context.Context) ([]Voice, error)
}

// Voice describes a single synthesizable voice.
type Voice struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Gender   string `json:"gender,omitempty"`
	Age      string `json:"age,omitempty"`
	Language string `json:"language,omitempty"`
}

// ErrorInfo is the structured detail attached to TTS IPC errors.
type ErrorInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	HTTP    int    `json:"http,omitempty"`
}

// IsSupportedFormat reports whether format is a known OpenAI-style format.
func IsSupportedFormat(format string) bool {
	for _, f := range SupportedFormats {
		if f == format {
			return true
		}
	}
	return false
}

// NormalizeFormat lowercases and defaults the requested format.
func NormalizeFormat(format string) string {
	f := strings.ToLower(strings.TrimSpace(format))
	if f == "" {
		return "mp3"
	}
	return f
}

// AudioMetaForFormat returns the MIME type and file extension for a requested
// format.
func AudioMetaForFormat(format string) (mimeType, ext string) {
	switch NormalizeFormat(format) {
	case "wav":
		return "audio/wav", "wav"
	case "opus":
		return "audio/ogg", "opus"
	case "flac":
		return "audio/flac", "flac"
	case "aac":
		return "audio/aac", "aac"
	case "pcm":
		return "audio/pcm", "pcm"
	default:
		return "audio/mpeg", "mp3"
	}
}

// formatFromContentType infers (mime, ext, format) from a provider response
// Content-Type. It returns ok=false when the type is not recognizably audio.
func formatFromContentType(contentType, requested string) (mimeType, ext, format string, ok bool) {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.Index(ct, ";"); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	switch {
	case ct == "audio/mpeg" || ct == "audio/mp3" || ct == "audio/mpeg3":
		return "audio/mpeg", "mp3", "mp3", true
	case ct == "audio/wav" || ct == "audio/x-wav" || ct == "audio/wave" || ct == "audio/vnd.wave":
		return "audio/wav", "wav", "wav", true
	case ct == "audio/ogg" || ct == "application/ogg":
		if NormalizeFormat(requested) == "opus" || strings.Contains(strings.ToLower(contentType), "opus") {
			return "audio/ogg", "opus", "opus", true
		}
		return "audio/ogg", "ogg", "opus", true
	case ct == "audio/opus":
		return "audio/ogg", "opus", "opus", true
	case ct == "audio/flac" || ct == "audio/x-flac":
		return "audio/flac", "flac", "flac", true
	case ct == "audio/aac" || ct == "audio/aacp":
		return "audio/aac", "aac", "aac", true
	case ct == "audio/mp4" || ct == "audio/m4a" || ct == "audio/x-m4a":
		return "audio/mp4", "m4a", "aac", true
	case ct == "audio/pcm" || ct == "audio/l16" || ct == "audio/raw":
		return "audio/pcm", "pcm", "pcm", true
	case ct == "application/octet-stream":
		// Generic binary: trust the requested format.
		m, e := AudioMetaForFormat(requested)
		return m, e, NormalizeFormat(requested), true
	default:
		return "", "", "", false
	}
}

// NewAdapter builds a TTS adapter for a configured provider. The API key is
// loaded from the OS keychain and never returned or logged.
func NewAdapter(providerID string, cfg providerconfig.ProviderConfig, pc *providerconfig.Service) (Adapter, error) {
	preset := providercatalog.ByID(providerID)
	switch providerID {
	case "groq", "openrouter", "openai", "custom":
	case "deepgram":
		return NewDeepgramAdapter(providerID, cfg, pc)
	case "elevenlabs":
		return NewElevenLabsAdapter(providerID, cfg, pc)
	default:
		return nil, ipc.Err(ipc.CodeUnsupported, fmt.Sprintf("text-to-speech is not supported for provider %q in this release", providerID))
	}

	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" && preset != nil {
		baseURL = preset.BaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if baseURL == "" {
		return nil, ipc.Err(ipc.CodeBadRequest, "provider base URL is not configured")
	}

	authHeader, authScheme := "Authorization", "Bearer"
	if preset != nil && preset.AuthHeader != "" {
		authHeader = preset.AuthHeader
		if preset.AuthScheme != "" {
			authScheme = preset.AuthScheme
		}
		if preset.AuthScheme == "" && preset.AuthHeader != "Authorization" {
			authScheme = ""
		}
	}

	apiKey := ""
	if cfg.HasKey {
		if pc == nil {
			return nil, ipc.Err(ipc.CodeInternal, "provider config service is unavailable")
		}
		key, err := pc.GetAPIKey(providerID)
		if err != nil {
			return nil, ipc.Err(ipc.CodeProviderUnavailable, "API key could not be loaded from the OS keychain")
		}
		apiKey = key
	}

	return &OpenAITTSAdapter{
		providerID: providerID,
		baseURL:    baseURL,
		authHeader: authHeader,
		authScheme: authScheme,
		apiKey:     apiKey,
		client:     &http.Client{},
		timeout:    DefaultTimeout,
	}, nil
}

// OpenAITTSAdapter implements the OpenAI-compatible /audio/speech endpoint.
type OpenAITTSAdapter struct {
	providerID string
	baseURL    string
	authHeader string
	authScheme string
	apiKey     string
	client     *http.Client
	timeout    time.Duration
}

// ProviderID returns the provider id.
func (a *OpenAITTSAdapter) ProviderID() string { return a.providerID }

// Synthesize calls /audio/speech and returns validated audio bytes.
func (a *OpenAITTSAdapter) Synthesize(ctx context.Context, req Request) (Result, error) {
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "text is required")
	}
	if strings.TrimSpace(req.Model) == "" {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "TTS model is required")
	}
	if strings.TrimSpace(req.Voice) == "" {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "TTS voice is required")
	}
	format := NormalizeFormat(req.Format)
	if !IsSupportedFormat(format) {
		return Result{}, ipc.Err(ipc.CodeUnsupported, "unsupported audio format: "+format)
	}
	if req.Speed != 0 && (req.Speed < 0.25 || req.Speed > 4.0) {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "speed must be between 0.25 and 4.0")
	}

	body := map[string]any{
		"model":           req.Model,
		"input":           text,
		"voice":           req.Voice,
		"response_format": format,
	}
	if req.Speed != 0 && req.Speed != 1.0 {
		body["speed"] = req.Speed
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Result{}, ipc.Err(ipc.CodeInternal, "encode speech request")
	}

	timeout := a.timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, a.baseURL+"/audio/speech", bytes.NewReader(raw))
	if err != nil {
		return Result{}, ipc.Err(ipc.CodeInternal, "create speech request: "+a.redact(err.Error()))
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "audio/*, application/json")
	httpReq.Header.Set("User-Agent", "AINote-TTS/0.1")
	if a.authScheme != "" {
		httpReq.Header.Set(a.authHeader, a.authScheme+" "+a.apiKey)
	} else {
		httpReq.Header.Set(a.authHeader, a.apiKey)
	}
	if a.providerID == "openrouter" {
		httpReq.Header.Set("X-Title", "AINote")
	}

	resp, err := a.client.Do(httpReq)
	if err != nil {
		if errors.Is(reqCtx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return Result{}, ipc.Err(ipc.CodeBadRequest, "speech synthesis cancelled")
		}
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return Result{}, ipc.Err(ipc.CodeTimeout, "speech synthesis timed out")
		}
		return Result{}, ipc.Err(ipc.CodeProviderUnavailable, "speech request failed: "+a.redact(err.Error()))
	}
	defer resp.Body.Close()

	contentType := resp.Header.Get("Content-Type")
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxTTSErrorBytes))
		return Result{}, a.mapHTTPError(resp.StatusCode, errBody, contentType)
	}

	audioBytes, err := readLimited(resp.Body, MaxAudioBytes)
	if err != nil {
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return Result{}, ipc.Err(ipc.CodeTimeout, "speech synthesis timed out")
		}
		if strings.Contains(err.Error(), "exceeds") {
			return Result{}, ipc.Err(ipc.CodeProviderUnavailable, fmt.Sprintf("audio response exceeds the %d byte limit", MaxAudioBytes))
		}
		return Result{}, ipc.Err(ipc.CodeProviderUnavailable, "read speech response: "+a.redact(err.Error()))
	}

	ctLower := strings.ToLower(contentType)
	trimmed := bytes.TrimSpace(audioBytes)
	looksJSON := bytes.HasPrefix(trimmed, []byte("{")) && !bytes.HasPrefix(trimmed, []byte("RIFF"))
	if strings.Contains(ctLower, "application/json") || strings.Contains(ctLower, "text/") || looksJSON {
		// The provider reported success but sent an error envelope or text.
		msg := a.redact(extractProviderError(trimmed, contentType))
		if msg == "" {
			msg = "provider returned a non-audio response"
		}
		return Result{}, ipc.ErrDetails(ipc.CodeProviderUnavailable, "expected audio: "+msg, ErrorInfo{
			Code:    "E_PROVIDER_UNAVAILABLE",
			Message: msg,
			HTTP:    resp.StatusCode,
		})
	}
	if len(audioBytes) == 0 {
		return Result{}, ipc.Err(ipc.CodeProviderUnavailable, "provider returned empty audio")
	}

	mimeType, ext, outFormat, ok := formatFromContentType(contentType, format)
	if !ok {
		// Unknown but non-JSON body: trust the requested format rather than
		// rejecting playable audio.
		mimeType, ext = AudioMetaForFormat(format)
		outFormat = format
	}
	return Result{
		Audio:    audioBytes,
		MimeType: mimeType,
		Ext:      ext,
		Format:   outFormat,
		Bytes:    len(audioBytes),
	}, nil
}

func (a *OpenAITTSAdapter) mapHTTPError(status int, body []byte, contentType string) *ipc.Error {
	msg := a.redact(extractProviderError(body, contentType))
	if msg == "" {
		msg = http.StatusText(status)
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{Code: "E_AUTH", Message: msg, HTTP: status})
	case status == http.StatusTooManyRequests:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{Code: "E_RATE_LIMIT", Message: msg, HTTP: status})
	case status == http.StatusPaymentRequired:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{Code: "E_PROVIDER_UNAVAILABLE", Message: msg, HTTP: status})
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		return ipc.ErrDetails(ipc.CodeUnsupported, msg, ErrorInfo{Code: "E_UNSUPPORTED", Message: msg, HTTP: status})
	case status == http.StatusUnsupportedMediaType:
		return ipc.ErrDetails(ipc.CodeUnsupported, msg, ErrorInfo{Code: "E_UNSUPPORTED", Message: msg, HTTP: status})
	case status == http.StatusRequestEntityTooLarge:
		return ipc.ErrDetails(ipc.CodeBadRequest, msg, ErrorInfo{Code: "E_BAD_REQUEST", Message: msg, HTTP: status})
	default:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{Code: "E_PROVIDER_UNAVAILABLE", Message: msg, HTTP: status})
	}
}

// redact removes the configured API key and common secret patterns from s.
func (a *OpenAITTSAdapter) redact(s string) string {
	if a.apiKey != "" && len(a.apiKey) >= 4 {
		s = strings.ReplaceAll(s, a.apiKey, "[REDACTED]")
	}
	s = logging.Redact(s)
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(strings.TrimFunc(s, unicode.IsSpace))
	if len(r) > maxTTSErrorChars {
		return string(r[:maxTTSErrorChars]) + "..."
	}
	return string(r)
}

func extractProviderError(body []byte, contentType string) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return ""
	}
	var env map[string]any
	if err := json.Unmarshal(trimmed, &env); err == nil {
		if e, ok := env["error"]; ok {
			switch v := e.(type) {
			case string:
				return v
			case map[string]any:
				for _, k := range []string{"message", "detail", "error"} {
					if s, ok := v[k].(string); ok && strings.TrimSpace(s) != "" {
						return s
					}
				}
			}
		}
		for _, k := range []string{"message", "detail"} {
			if s, ok := env[k].(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "html") || bytes.HasPrefix(trimmed, []byte("<")) {
		return "provider returned a non-JSON error response"
	}
	return string(trimmed)
}

func readLimited(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("response exceeds %d bytes", max)
	}
	return data, nil
}
