// Package stt implements batch speech-to-text adapters for the 1A providers
// (Groq, OpenAI, Custom via OpenAI-compatible multipart upload; OpenRouter via
// base64 JSON). Adapters never log or embed API keys in errors.
package stt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/logging"
	"github.com/ainote/ainote/core/internal/providercatalog"
	"github.com/ainote/ainote/core/internal/providerconfig"
)

// Transport names for the supported STT request formats.
const (
	TransportOpenAIMultipart = "openai-multipart"
	TransportOpenRouterJSON  = "openrouter-json"
	TransportDeepgramRaw     = "deepgram-raw"

	maxSTTResponseBytes = 8 << 20
	maxSTTErrorBytes    = 512 << 10
	maxErrorChars       = 400
)

// Segment is a timed transcript segment (verbose_json responses).
type Segment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

// Usage is provider-reported transcription usage, when available.
type Usage struct {
	Type             string  `json:"type,omitempty"`
	Seconds          float64 `json:"seconds,omitempty"`
	PromptTokens     int     `json:"promptTokens,omitempty"`
	CompletionTokens int     `json:"completionTokens,omitempty"`
	TotalTokens      int     `json:"totalTokens,omitempty"`
}

// Request is a batch transcription request.
type Request struct {
	// Audio is the complete audio file bytes.
	Audio []byte
	// Filename is the original file name (used for multipart and to derive the
	// audio format for OpenRouter). Defaults to "audio.wav".
	Filename string
	// Model is the STT model id (e.g. "whisper-large-v3-turbo").
	Model string
	// Language is an optional ISO-639-1 language hint.
	Language string
	// Prompt is an optional vocabulary/context hint.
	Prompt string
	// ResponseFormat overrides the OpenAI-compatible response_format field
	// (default "json"; "verbose_json" returns segments/language/duration).
	ResponseFormat string
}

// Result is the outcome of a batch transcription.
type Result struct {
	Text       string    `json:"text"`
	Language   string    `json:"language,omitempty"`
	DurationMs int64     `json:"durationMs,omitempty"`
	Segments   []Segment `json:"segments,omitempty"`
	Model      string    `json:"model,omitempty"`
	Usage      *Usage    `json:"usage,omitempty"`
	Provider   string    `json:"provider,omitempty"`
	Transport  string    `json:"transport,omitempty"`
}

// Limits describes a provider's STT constraints. These are conservative
// defaults; providers enforce their own runtime limits (HTTP 413/400 are
// mapped to E_FILE_TOO_LARGE / E_UNSUPPORTED).
type Limits struct {
	ProviderID       string   `json:"providerId"`
	Transport        string   `json:"transport"`
	SupportedFormats []string `json:"supportedFormats"`
	MaxUploadBytes   int64    `json:"maxUploadBytes"`
	DefaultTimeoutMs int64    `json:"defaultTimeoutMs"`
	Note             string   `json:"note,omitempty"`
}

// Adapter transcribes audio with a single provider.
type Adapter interface {
	// Transcribe sends audio to the provider and returns the transcript.
	Transcribe(ctx context.Context, req Request) (Result, error)
	// ProviderID returns the provider id this adapter targets.
	ProviderID() string
	// Limits returns the provider's STT metadata.
	Limits() Limits
}

// ErrorInfo is the structured detail attached to STT IPC errors.
type ErrorInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	HTTP    int    `json:"http,omitempty"`
}

var defaultFormats = []string{"wav", "mp3", "m4a", "flac", "ogg", "opus", "webm", "mp4", "mpeg", "mpga"}

// LimitsFor returns STT metadata for a provider id. Unknown providers get
// conservative OpenAI-compatible defaults.
func LimitsFor(providerID string) Limits {
	switch providerID {
	case "groq":
		return Limits{
			ProviderID:       "groq",
			Transport:        TransportOpenAIMultipart,
			SupportedFormats: defaultFormats,
			MaxUploadBytes:   25 << 20,
			DefaultTimeoutMs: 90_000,
			Note:             "Groq enforces its own file-size limit at runtime; 413/400 limit errors are mapped to E_FILE_TOO_LARGE.",
		}
	case "openrouter":
		return Limits{
			ProviderID:       "openrouter",
			Transport:        TransportOpenRouterJSON,
			SupportedFormats: defaultFormats,
			MaxUploadBytes:   25 << 20,
			DefaultTimeoutMs: 90_000,
			Note:             "OpenRouter receives base64-encoded JSON; credits are required for paid audio models.",
		}
	case "openai":
		return Limits{
			ProviderID:       "openai",
			Transport:        TransportOpenAIMultipart,
			SupportedFormats: defaultFormats,
			MaxUploadBytes:   25 << 20,
			DefaultTimeoutMs: 90_000,
			Note:             "OpenAI Whisper-compatible endpoints accept files up to 25 MB.",
		}
	case "custom":
		return Limits{
			ProviderID:       "custom",
			Transport:        TransportOpenAIMultipart,
			SupportedFormats: defaultFormats,
			MaxUploadBytes:   25 << 20,
			DefaultTimeoutMs: 90_000,
			Note:             "Custom OpenAI-compatible endpoints may impose lower limits; 413/400 limit errors are mapped to E_FILE_TOO_LARGE.",
		}
	case "deepgram":
		return Limits{
			ProviderID:       "deepgram",
			Transport:        TransportDeepgramRaw,
			SupportedFormats: defaultFormats,
			MaxUploadBytes:   100 << 20, // 100 MB
			DefaultTimeoutMs: 300_000,   // 5 min for longer files
			Note:             "Deepgram accepts raw audio via multipart /v1/listen; 100 MB upload limit.",
		}
	case "elevenlabs":
		return Limits{
			ProviderID:       "elevenlabs",
			Transport:        TransportOpenAIMultipart,
			SupportedFormats: []string{"wav", "mp3", "m4a", "flac", "ogg", "opus"},
			MaxUploadBytes:   50 << 20, // 50 MB
			DefaultTimeoutMs: 120_000,  // 2 min
			Note:             "ElevenLabs speech-to-text via /v1/speech-to-text multipart; 50 MB upload limit.",
		}
	default:
		return Limits{
			ProviderID:       providerID,
			Transport:        TransportOpenAIMultipart,
			SupportedFormats: defaultFormats,
			MaxUploadBytes:   25 << 20,
			DefaultTimeoutMs: 90_000,
		}
	}
}

// TransportFor returns the STT transport used for a provider id.
func TransportFor(providerID string) string {
	switch providerID {
	case "openrouter":
		return TransportOpenRouterJSON
	default:
		return TransportOpenAIMultipart
	}
}

// NewAdapter creates the STT adapter for a configured provider. The API key is
// read from the OS keychain via the provider config service; it is never
// returned to callers or included in errors.
func NewAdapter(providerID string, cfg providerconfig.ProviderConfig, pc *providerconfig.Service) (Adapter, error) {
	preset := providercatalog.ByID(providerID)
	switch providerID {
	case "groq", "openai", "openrouter", "custom":
		// Supported by batch adapters in 1A.
	case "deepgram":
		// Deepgram uses a custom raw audio transport.
	case "elevenlabs":
		// ElevenLabs uses OpenAI-compatible multipart transport.
	default:
		return nil, ipc.Err(ipc.CodeUnsupported, fmt.Sprintf("speech-to-text is not supported for provider %q in this release", providerID))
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
	if preset != nil {
		if preset.AuthHeader != "" {
			authHeader = preset.AuthHeader
		}
		if preset.AuthScheme != "" || preset.AuthHeader == "" {
			authScheme = preset.AuthScheme
		}
		if preset.AuthHeader == "" {
			authScheme = "Bearer"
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

	if providerID == "deepgram" {
		return &DeepgramAdapter{
			providerID: providerID,
			baseURL:    baseURL,
			apiKey:     apiKey,
			client:     &http.Client{},
			limits:     LimitsFor(providerID),
		}, nil
	}
	if providerID == "elevenlabs" {
		return NewElevenLabsAdapter(providerID, cfg, pc)
	}

	return &OpenAICompatibleAdapter{
		providerID: providerID,
		transport:  TransportFor(providerID),
		baseURL:    baseURL,
		authHeader: authHeader,
		authScheme: authScheme,
		apiKey:     apiKey,
		limits:     LimitsFor(providerID),
		client:     &http.Client{},
	}, nil
}

// OpenAICompatibleAdapter implements Adapter for OpenAI-compatible multipart
// STT endpoints and OpenRouter's base64 JSON format.
type OpenAICompatibleAdapter struct {
	providerID string
	transport  string
	baseURL    string
	authHeader string
	authScheme string
	apiKey     string
	limits     Limits
	client     *http.Client
}

// ProviderID returns the provider id.
func (a *OpenAICompatibleAdapter) ProviderID() string { return a.providerID }

// Limits returns the provider's STT metadata.
func (a *OpenAICompatibleAdapter) Limits() Limits { return a.limits }

// Transcribe sends the audio to the provider and parses the transcript.
func (a *OpenAICompatibleAdapter) Transcribe(ctx context.Context, req Request) (Result, error) {
	if len(req.Audio) == 0 {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "no audio supplied")
	}
	if req.Model == "" {
		return Result{}, ipc.Err(ipc.CodeBadRequest, "STT model is required")
	}
	if a.limits.MaxUploadBytes > 0 && int64(len(req.Audio)) > a.limits.MaxUploadBytes {
		return Result{}, fileTooLargeError(a.limits.MaxUploadBytes, int64(len(req.Audio)))
	}

	filename := strings.TrimSpace(req.Filename)
	if filename == "" {
		filename = "audio.wav"
	}
	responseFormat := strings.TrimSpace(req.ResponseFormat)
	if responseFormat == "" {
		responseFormat = "json"
	}

	var (
		urlStr      = a.baseURL + "/audio/transcriptions"
		body        []byte
		contentType string
	)
	switch a.transport {
	case TransportOpenAIMultipart:
		rawBody, ct, err := buildMultipartBody(req, filename, responseFormat)
		if err != nil {
			return Result{}, ipc.Err(ipc.CodeInternal, "build transcription request: "+a.redact(err.Error()))
		}
		body, contentType = rawBody, ct
	case TransportOpenRouterJSON:
		rawBody, err := buildOpenRouterBody(req, filename)
		if err != nil {
			return Result{}, ipc.Err(ipc.CodeInternal, "build transcription request: "+a.redact(err.Error()))
		}
		body, contentType = rawBody, "application/json"
	default:
		return Result{}, ipc.Err(ipc.CodeUnsupported, "unsupported STT transport: "+a.transport)
	}

	timeout := time.Duration(a.limits.DefaultTimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, urlStr, bytes.NewReader(body))
	if err != nil {
		return Result{}, ipc.Err(ipc.CodeInternal, "create transcription request: "+a.redact(err.Error()))
	}
	httpReq.Header.Set("Content-Type", contentType)
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "AINote-STT/0.1")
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
		if errors.Is(reqCtx.Err(), context.Canceled) {
			return Result{}, ipc.Err(ipc.CodeBadRequest, "transcription cancelled")
		}
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return Result{}, ipc.Err(ipc.CodeTimeout, "transcription request timed out")
		}
		return Result{}, ipc.Err(ipc.CodeProviderUnavailable, "transcription request failed: "+a.redact(err.Error()))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxSTTErrorBytes))
		return Result{}, a.mapHTTPError(resp.StatusCode, errBody, resp.Header.Get("Content-Type"))
	}

	respBody, err := readLimited(resp.Body, maxSTTResponseBytes)
	if err != nil {
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return Result{}, ipc.Err(ipc.CodeTimeout, "transcription request timed out")
		}
		return Result{}, ipc.Err(ipc.CodeProviderUnavailable, "read transcription response: "+a.redact(err.Error()))
	}

	result, err := parseResponse(respBody, a.providerID, a.transport, req.Model)
	if err != nil {
		return Result{}, a.redactError(err)
	}
	return result, nil
}

func buildMultipartBody(req Request, filename, responseFormat string) ([]byte, string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return nil, "", err
	}
	if _, err := part.Write(req.Audio); err != nil {
		return nil, "", err
	}
	if err := mw.WriteField("model", req.Model); err != nil {
		return nil, "", err
	}
	if err := mw.WriteField("response_format", responseFormat); err != nil {
		return nil, "", err
	}
	if lang := strings.TrimSpace(req.Language); lang != "" {
		if err := mw.WriteField("language", lang); err != nil {
			return nil, "", err
		}
	}
	if prompt := strings.TrimSpace(req.Prompt); prompt != "" {
		if err := mw.WriteField("prompt", prompt); err != nil {
			return nil, "", err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), mw.FormDataContentType(), nil
}

func buildOpenRouterBody(req Request, filename string) ([]byte, error) {
	format := strings.TrimPrefix(strings.ToLower(filepath.Ext(filename)), ".")
	if format == "" {
		format = "wav"
	}
	payload := map[string]any{
		"model": req.Model,
		"input_audio": map[string]string{
			"data":   base64.StdEncoding.EncodeToString(req.Audio),
			"format": format,
		},
	}
	if lang := strings.TrimSpace(req.Language); lang != "" {
		payload["language"] = lang
	}
	if prompt := strings.TrimSpace(req.Prompt); prompt != "" {
		payload["prompt"] = prompt
	}
	return json.Marshal(payload)
}

// openAIResponse covers OpenAI-compatible JSON and verbose_json responses.
type openAIResponse struct {
	Text     string  `json:"text"`
	Language string  `json:"language"`
	Duration float64 `json:"duration"`
	Model    string  `json:"model"`
	Segments []struct {
		Start float64 `json:"start"`
		End   float64 `json:"end"`
		Text  string  `json:"text"`
	} `json:"segments"`
	Usage struct {
		Type             string  `json:"type"`
		Seconds          float64 `json:"seconds"`
		PromptTokens     int     `json:"prompt_tokens"`
		CompletionTokens int     `json:"completion_tokens"`
		TotalTokens      int     `json:"total_tokens"`
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

func parseResponse(body []byte, providerID, transport, model string) (Result, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return Result{}, ipc.Err(ipc.CodeProviderUnavailable, "provider returned an empty transcription response")
	}
	var parsed openAIResponse
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		snippet := truncate(cleanInline(string(trimmed)), 160)
		return Result{}, ipc.Err(ipc.CodeProviderUnavailable, "invalid transcription response: "+snippet)
	}
	if e := errorFromRaw(parsed.Error); e != "" {
		return Result{}, ipc.ErrDetails(ipc.CodeProviderUnavailable, e, ErrorInfo{
			Code:    "E_PROVIDER_UNAVAILABLE",
			Message: e,
		})
	}

	text := strings.TrimSpace(parsed.Text)
	segments := make([]Segment, 0, len(parsed.Segments))
	for _, s := range parsed.Segments {
		seg := Segment{Start: s.Start, End: s.End, Text: strings.TrimSpace(s.Text)}
		if seg.Text == "" {
			continue
		}
		segments = append(segments, seg)
	}
	if text == "" && len(segments) > 0 {
		parts := make([]string, 0, len(segments))
		for _, s := range segments {
			parts = append(parts, s.Text)
		}
		text = strings.Join(parts, " ")
	}
	if text == "" && len(segments) == 0 {
		// A legitimately silent clip can produce an empty transcript; return it
		// as a successful empty result so callers can distinguish silence from
		// a provider failure.
		text = ""
	}

	res := Result{
		Text:      text,
		Language:  strings.TrimSpace(parsed.Language),
		Segments:  segments,
		Model:     model,
		Provider:  providerID,
		Transport: transport,
	}
	if parsed.Model != "" {
		res.Model = parsed.Model
	}
	if parsed.Duration > 0 {
		res.DurationMs = int64(parsed.Duration * 1000)
	}
	usage := Usage{
		Type:             parsed.Usage.Type,
		Seconds:          parsed.Usage.Seconds,
		PromptTokens:     parsed.Usage.PromptTokens,
		CompletionTokens: parsed.Usage.CompletionTokens,
		TotalTokens:      parsed.Usage.TotalTokens,
	}
	if usage.Type != "" || usage.Seconds > 0 || usage.PromptTokens > 0 || usage.CompletionTokens > 0 || usage.TotalTokens > 0 {
		res.Usage = &usage
	}
	return res, nil
}

// mapHTTPError normalizes a non-2xx response into an *ipc.Error. The provider
// message is redacted before it is embedded in the error.
func (a *OpenAICompatibleAdapter) mapHTTPError(status int, body []byte, contentType string) *ipc.Error {
	msg := a.redact(extractErrorMessage(body, contentType))
	if msg == "" {
		msg = http.StatusText(status)
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{Code: "E_AUTH", Message: msg, HTTP: status})
	case status == http.StatusTooManyRequests:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{Code: "E_RATE_LIMIT", Message: msg, HTTP: status})
	case status == http.StatusRequestEntityTooLarge:
		return ipc.ErrDetails(ipc.CodeFileTooLarge, msg, ErrorInfo{Code: "E_FILE_TOO_LARGE", Message: msg, HTTP: status})
	case status == http.StatusUnsupportedMediaType:
		return ipc.ErrDetails(ipc.CodeUnsupported, msg, ErrorInfo{Code: "E_UNSUPPORTED", Message: msg, HTTP: status})
	case status == http.StatusBadRequest:
		if isTooLargeMessage(msg) {
			return ipc.ErrDetails(ipc.CodeFileTooLarge, msg, ErrorInfo{Code: "E_FILE_TOO_LARGE", Message: msg, HTTP: status})
		}
		return ipc.ErrDetails(ipc.CodeUnsupported, msg, ErrorInfo{Code: "E_UNSUPPORTED", Message: msg, HTTP: status})
	case status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{Code: "E_PROVIDER_UNAVAILABLE", Message: msg, HTTP: status})
	default:
		return ipc.ErrDetails(ipc.CodeProviderUnavailable, msg, ErrorInfo{Code: "E_PROVIDER_UNAVAILABLE", Message: msg, HTTP: status})
	}
}

func fileTooLargeError(limit, size int64) *ipc.Error {
	msg := fmt.Sprintf("audio file is too large (%d bytes; limit %d bytes)", size, limit)
	return ipc.ErrDetails(ipc.CodeFileTooLarge, msg, ErrorInfo{Code: "E_FILE_TOO_LARGE", Message: msg})
}

// redact removes the configured API key and common secret patterns from s.
func (a *OpenAICompatibleAdapter) redact(s string) string {
	if a.apiKey != "" && len(a.apiKey) >= 4 {
		s = strings.ReplaceAll(s, a.apiKey, "[REDACTED]")
	}
	s = logging.Redact(s)
	return truncate(cleanInline(s), maxErrorChars)
}

// redactError rewrites an error message to strip the API key while preserving
// the IPC error code and details.
func (a *OpenAICompatibleAdapter) redactError(err error) *ipc.Error {
	var ipcErr *ipc.Error
	if errors.As(err, &ipcErr) {
		out := ipc.ErrDetails(ipcErr.Code, a.redact(ipcErr.Message), ipcErr.Details)
		if info, ok := ipcErr.Details.(ErrorInfo); ok {
			info.Message = a.redact(info.Message)
			out.Details = info
		}
		return out
	}
	return ipc.Err(ipc.CodeProviderUnavailable, a.redact(err.Error()))
}

func isTooLargeMessage(msg string) bool {
	m := strings.ToLower(msg)
	needles := []string{
		"too large", "too big", "exceed", "maximum", "max size", "file size",
		"file_size", "payload", "limit", "413", "entity too large",
	}
	for _, n := range needles {
		if strings.Contains(m, n) {
			return true
		}
	}
	return false
}

func errorFromRaw(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return cleanInline(s)
	}
	var env struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	}
	if err := json.Unmarshal(trimmed, &env); err == nil {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = strings.TrimSpace(env.Type)
		}
		if msg == "" {
			msg = cleanInline(string(trimmed))
		}
		return msg
	}
	return cleanInline(string(trimmed))
}

func extractErrorMessage(body []byte, contentType string) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return ""
	}
	var env map[string]any
	if err := json.Unmarshal(trimmed, &env); err == nil {
		if e, ok := env["error"]; ok {
			switch v := e.(type) {
			case string:
				return cleanInline(v)
			case map[string]any:
				for _, k := range []string{"message", "detail", "error"} {
					if s, ok := v[k].(string); ok && strings.TrimSpace(s) != "" {
						return cleanInline(s)
					}
				}
			}
		}
		for _, k := range []string{"message", "detail"} {
			if s, ok := env[k].(string); ok && strings.TrimSpace(s) != "" {
				return cleanInline(s)
			}
		}
	}
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "html") || bytes.HasPrefix(trimmed, []byte("<")) {
		return "provider returned a non-JSON HTML error response"
	}
	return cleanInline(string(trimmed))
}

func cleanInline(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimFunc(s, unicode.IsSpace)
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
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
