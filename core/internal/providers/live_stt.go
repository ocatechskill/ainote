package providers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	STTTransportOpenAIMultipart     = "openai-multipart"
	STTTransportOpenRouterJSON      = "openrouter-json"
	STTTransportElevenLabsMultipart = "elevenlabs-multipart"
	STTTransportDeepgramRaw         = "deepgram-raw"

	defaultSTTTimeout = 90 * time.Second
)

// STTResult is a single live speech-to-text call measurement. It never
// contains API keys, request headers, or the audio payload.
type STTResult struct {
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	Transport  string `json:"transport"`
	Endpoint   string `json:"endpoint,omitempty"`
	AudioMs    int64  `json:"audioMs,omitempty"`
	AudioBytes int    `json:"audioBytes,omitempty"`
	OK         bool   `json:"ok"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
	LatencyMs  int64  `json:"latencyMs"`
	Text       string `json:"text,omitempty"`
	Quirk      string `json:"quirk,omitempty"`
	Error      string `json:"error,omitempty"`
	Skipped    bool   `json:"skipped,omitempty"`
	SkipReason string `json:"skipReason,omitempty"`
}

// STTSpec configures one transcription request. Audio must be a complete WAV
// file for the multipart, JSON, and raw transports.
type STTSpec struct {
	Provider  string
	BaseURL   string
	APIKey    string
	Model     string
	Transport string
	Language  string
	Timeout   time.Duration
	Client    *http.Client
	Audio     []byte
	Filename  string
	AudioMs   int64
}

// Transcribe runs one speech-to-text call.
func Transcribe(ctx context.Context, spec STTSpec) STTResult {
	res := STTResult{
		Provider:   spec.Provider,
		Model:      spec.Model,
		Transport:  spec.Transport,
		AudioMs:    spec.AudioMs,
		AudioBytes: len(spec.Audio),
	}
	if len(spec.Audio) == 0 {
		res.Error = "no audio supplied"
		return res
	}
	filename := spec.Filename
	if filename == "" {
		filename = "audio.wav"
	}
	base := strings.TrimRight(spec.BaseURL, "/")

	var (
		urlStr      string
		body        []byte
		contentType string
		authHeader  string
		authValue   string
	)
	switch spec.Transport {
	case STTTransportOpenAIMultipart:
		res.Endpoint = "/audio/transcriptions"
		urlStr = base + res.Endpoint
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		part, err := mw.CreateFormFile("file", filename)
		if err != nil {
			res.Error = "build multipart: " + sanitizeNetworkError(err, spec.APIKey)
			return res
		}
		if _, err := part.Write(spec.Audio); err != nil {
			res.Error = "build multipart: " + sanitizeNetworkError(err, spec.APIKey)
			return res
		}
		_ = mw.WriteField("model", spec.Model)
		_ = mw.WriteField("response_format", "json")
		if spec.Language != "" {
			_ = mw.WriteField("language", spec.Language)
		}
		if err := mw.Close(); err != nil {
			res.Error = "build multipart: " + sanitizeNetworkError(err, spec.APIKey)
			return res
		}
		body = buf.Bytes()
		contentType = mw.FormDataContentType()
		authHeader, authValue = "Authorization", "Bearer "+spec.APIKey

	case STTTransportOpenRouterJSON:
		res.Endpoint = "/audio/transcriptions"
		urlStr = base + res.Endpoint
		payload := map[string]any{
			"model": spec.Model,
			"input_audio": map[string]string{
				"data":   base64.StdEncoding.EncodeToString(spec.Audio),
				"format": "wav",
			},
		}
		if spec.Language != "" {
			payload["language"] = spec.Language
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			res.Error = "encode request"
			return res
		}
		body = raw
		contentType = "application/json"
		authHeader, authValue = "Authorization", "Bearer "+spec.APIKey

	case STTTransportElevenLabsMultipart:
		res.Endpoint = "/v1/speech-to-text"
		urlStr = base + res.Endpoint
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		part, err := mw.CreateFormFile("file", filename)
		if err != nil {
			res.Error = "build multipart: " + sanitizeNetworkError(err, spec.APIKey)
			return res
		}
		if _, err := part.Write(spec.Audio); err != nil {
			res.Error = "build multipart: " + sanitizeNetworkError(err, spec.APIKey)
			return res
		}
		_ = mw.WriteField("model_id", spec.Model)
		if spec.Language != "" {
			_ = mw.WriteField("language_code", spec.Language)
		}
		if err := mw.Close(); err != nil {
			res.Error = "build multipart: " + sanitizeNetworkError(err, spec.APIKey)
			return res
		}
		body = buf.Bytes()
		contentType = mw.FormDataContentType()
		authHeader, authValue = "xi-api-key", spec.APIKey

	case STTTransportDeepgramRaw:
		res.Endpoint = "/v1/listen"
		q := url.Values{}
		q.Set("model", spec.Model)
		q.Set("smart_format", "true")
		if spec.Language != "" {
			q.Set("language", spec.Language)
		}
		urlStr = base + res.Endpoint + "?" + q.Encode()
		body = spec.Audio
		contentType = "audio/wav"
		authHeader, authValue = "Authorization", "Token "+spec.APIKey

	default:
		res.Error = "unsupported STT transport: " + spec.Transport
		return res
	}

	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = defaultSTTTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, bytes.NewReader(body))
	if err != nil {
		res.Error = sanitizeNetworkError(err, spec.APIKey)
		return res
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", liveUserAgent)
	req.Header.Set(authHeader, authValue)
	if spec.Provider == "openrouter" {
		req.Header.Set("X-Title", "AINote Phase 0 Spike")
	}

	client := spec.Client
	if client == nil {
		client = http.DefaultClient
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		res.LatencyMs = time.Since(start).Milliseconds()
		res.Error = sanitizeNetworkError(err, spec.APIKey)
		return res
	}
	defer resp.Body.Close()
	res.HTTPStatus = resp.StatusCode
	respBody, rerr := readLimited(resp.Body, 8<<20)
	res.LatencyMs = time.Since(start).Milliseconds()
	if rerr != nil {
		res.Error = sanitizeNetworkError(rerr, spec.APIKey)
		return res
	}

	if resp.StatusCode != http.StatusOK {
		res.Quirk = rateLimitQuirk(resp.StatusCode, resp.Header)
		if resp.StatusCode == http.StatusRequestEntityTooLarge {
			res.Quirk = addQuirk(res.Quirk, "payload too large (HTTP 413)")
		}
		res.Error = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, sanitizeErrorBody(respBody, resp.Header.Get("Content-Type"), spec.APIKey))
		return res
	}

	text, parseErr := parseSTTResponse(spec.Transport, respBody, spec.APIKey)
	if parseErr != "" {
		res.Error = parseErr
		return res
	}
	res.Text = text
	res.OK = true
	if strings.TrimSpace(text) == "" {
		res.Quirk = addQuirk(res.Quirk, "empty transcript (silence or unsupported audio?)")
	}
	return res
}

func parseSTTResponse(transport string, body []byte, key string) (string, string) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return "", "empty response body"
	}
	if transport == STTTransportDeepgramRaw {
		var out struct {
			Results struct {
				Channels []struct {
					Alternatives []struct {
						Transcript string  `json:"transcript"`
						Confidence float64 `json:"confidence"`
					} `json:"alternatives"`
				} `json:"channels"`
			} `json:"results"`
		}
		if err := json.Unmarshal(trimmed, &out); err != nil {
			return "", "invalid JSON response: " + truncateRunes(redactSecret(string(trimmed), key), 160)
		}
		var parts []string
		for _, ch := range out.Results.Channels {
			if len(ch.Alternatives) > 0 && strings.TrimSpace(ch.Alternatives[0].Transcript) != "" {
				parts = append(parts, strings.TrimSpace(ch.Alternatives[0].Transcript))
			}
		}
		return strings.Join(parts, " "), ""
	}

	var out struct {
		Text     string `json:"text"`
		Segments []struct {
			Text string `json:"text"`
		} `json:"segments"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return "", "invalid JSON response: " + truncateRunes(redactSecret(string(trimmed), key), 160)
	}
	if e := errorFromRaw(out.Error); e != "" {
		return "", truncateRunes(redactSecret(e, key), liveMaxErrorChars)
	}
	if strings.TrimSpace(out.Text) != "" {
		return strings.TrimSpace(out.Text), ""
	}
	// OpenRouter and verbose_json providers may only return segments.
	var parts []string
	for _, seg := range out.Segments {
		if t := strings.TrimSpace(seg.Text); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " "), ""
}
