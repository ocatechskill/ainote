package providers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ainote/ainote/core/internal/audio"
)

const (
	TTSStyleOpenAI     = "openai"
	TTSStyleElevenLabs = "elevenlabs"
	TTSStyleDeepgram   = "deepgram"

	defaultTTSTimeout = 60 * time.Second
	maxTTSAudioBytes  = 24 << 20
)

// TTSResult is a single live text-to-speech call measurement. Audio bytes are
// kept out of the JSON report; only size, digest, and WAV metadata are shown.
type TTSResult struct {
	Provider    string         `json:"provider"`
	Model       string         `json:"model"`
	Voice       string         `json:"voice,omitempty"`
	Format      string         `json:"format,omitempty"`
	Endpoint    string         `json:"endpoint,omitempty"`
	OK          bool           `json:"ok"`
	HTTPStatus  int            `json:"httpStatus,omitempty"`
	LatencyMs   int64          `json:"latencyMs"`
	ContentType string         `json:"contentType,omitempty"`
	AudioBytes  int            `json:"audioBytes,omitempty"`
	AudioSHA256 string         `json:"audioSha256,omitempty"`
	WAVInfo     *audio.PCMInfo `json:"wavInfo,omitempty"`
	SavedPath   string         `json:"savedPath,omitempty"`
	Quirk       string         `json:"quirk,omitempty"`
	Error       string         `json:"error,omitempty"`
	Skipped     bool           `json:"skipped,omitempty"`
	SkipReason  string         `json:"skipReason,omitempty"`
	Audio       []byte         `json:"-"`
}

// TTSSpec configures one speech synthesis request.
type TTSSpec struct {
	Provider string
	BaseURL  string
	APIKey   string
	Model    string
	Voice    string
	Format   string // openai-style response_format; raw ElevenLabs output_format when Style=elevenlabs
	Style    string // openai (default), elevenlabs, deepgram
	Text     string
	Timeout  time.Duration
	Client   *http.Client
}

// Synthesize runs one text-to-speech call and returns the audio bytes.
func Synthesize(ctx context.Context, spec TTSSpec) TTSResult {
	style := spec.Style
	if style == "" {
		style = TTSStyleOpenAI
	}
	text := spec.Text
	if text == "" {
		text = DefaultTTSText
	}
	res := TTSResult{Provider: spec.Provider, Model: spec.Model, Voice: spec.Voice, Format: spec.Format}
	base := strings.TrimRight(spec.BaseURL, "/")

	var (
		urlStr     string
		payload    []byte
		authHeader string
		authValue  string
	)
	switch style {
	case TTSStyleOpenAI:
		res.Endpoint = "/audio/speech"
		urlStr = base + "/audio/speech"
		body := map[string]any{"model": spec.Model, "input": text}
		if spec.Voice != "" {
			body["voice"] = spec.Voice
		}
		if spec.Format != "" {
			body["response_format"] = spec.Format
		}
		raw, err := json.Marshal(body)
		if err != nil {
			res.Error = "encode request"
			return res
		}
		payload = raw
		authHeader, authValue = "Authorization", "Bearer "+spec.APIKey

	case TTSStyleElevenLabs:
		voice := spec.Voice
		if voice == "" {
			voice = "21m00Tcm4TlvDq8ikWAM"
		}
		res.Voice = voice
		outputFormat := spec.Format
		if outputFormat == "" || outputFormat == "mp3" {
			outputFormat = "mp3_44100_128"
		}
		res.Format = outputFormat
		res.Endpoint = "/v1/text-to-speech/{voice_id}"
		urlStr = base + "/v1/text-to-speech/" + url.PathEscape(voice) + "?output_format=" + url.QueryEscape(outputFormat)
		raw, err := json.Marshal(map[string]any{"text": text, "model_id": spec.Model})
		if err != nil {
			res.Error = "encode request"
			return res
		}
		payload = raw
		authHeader, authValue = "xi-api-key", spec.APIKey

	case TTSStyleDeepgram:
		modelVoice := spec.Voice
		if modelVoice == "" {
			modelVoice = "aura-asteria-en"
		}
		res.Voice = modelVoice
		res.Endpoint = "/v1/speak"
		urlStr = base + "/v1/speak?model=" + url.QueryEscape(modelVoice)
		raw, err := json.Marshal(map[string]any{"text": text})
		if err != nil {
			res.Error = "encode request"
			return res
		}
		payload = raw
		authHeader, authValue = "Authorization", "Token "+spec.APIKey

	default:
		res.Error = "unsupported TTS style: " + spec.Style
		return res
	}

	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = defaultTTSTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, bytes.NewReader(payload))
	if err != nil {
		res.Error = sanitizeNetworkError(err, spec.APIKey)
		return res
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "audio/*, application/json")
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
	res.ContentType = resp.Header.Get("Content-Type")
	res.LatencyMs = time.Since(start).Milliseconds()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
		res.Quirk = rateLimitQuirk(resp.StatusCode, resp.Header)
		res.Error = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, sanitizeErrorBody(body, res.ContentType, spec.APIKey))
		return res
	}

	audioBytes, rerr := readLimited(resp.Body, maxTTSAudioBytes)
	res.LatencyMs = time.Since(start).Milliseconds()
	if rerr != nil {
		res.Error = sanitizeNetworkError(rerr, spec.APIKey)
		return res
	}
	ct := strings.ToLower(res.ContentType)
	trimmed := bytes.TrimSpace(audioBytes)
	if strings.Contains(ct, "application/json") || strings.Contains(ct, "text/") ||
		(bytes.HasPrefix(trimmed, []byte("{")) && !bytes.HasPrefix(trimmed, []byte("RIFF"))) {
		res.Error = "expected audio but provider returned: " + sanitizeErrorBody(audioBytes, res.ContentType, spec.APIKey)
		return res
	}
	if len(audioBytes) == 0 {
		res.Error = "empty audio response"
		return res
	}

	sum := sha256.Sum256(audioBytes)
	res.Audio = audioBytes
	res.AudioBytes = len(audioBytes)
	res.AudioSHA256 = hex.EncodeToString(sum[:])
	res.OK = true

	if style == TTSStyleOpenAI && spec.Format != "" && !contentTypeMatchesFormat(res.ContentType, spec.Format) {
		res.Quirk = addQuirk(res.Quirk, fmt.Sprintf("requested %s but Content-Type is %q", spec.Format, res.ContentType))
	}
	if bytes.HasPrefix(trimmed, []byte("RIFF")) {
		if _, info, derr := audio.DecodePCM16WAV(audioBytes); derr != nil {
			res.Quirk = addQuirk(res.Quirk, "RIFF audio is not PCM16 WAV: "+derr.Error())
		} else {
			res.WAVInfo = &info
			if info.SampleRate == audio.SampleRate && info.Channels == audio.Channels && info.BitsPerSample == audio.BitsPerSample {
				res.Quirk = addQuirk(res.Quirk, "RIFF audio is already canonical 16 kHz mono PCM16")
			} else {
				res.Quirk = addQuirk(res.Quirk, fmt.Sprintf("RIFF audio is %d Hz, %d ch, %d-bit; resampled to canonical 16 kHz mono for chunk tests",
					info.SampleRate, info.Channels, info.BitsPerSample))
			}
		}
	} else if spec.Format == "wav" && style == TTSStyleOpenAI {
		res.Quirk = addQuirk(res.Quirk, fmt.Sprintf("requested wav but response is not RIFF (Content-Type %q)", res.ContentType))
	}
	return res
}

func contentTypeMatchesFormat(contentType, format string) bool {
	ct := strings.ToLower(contentType)
	switch strings.ToLower(format) {
	case "wav":
		return strings.Contains(ct, "wav") || strings.Contains(ct, "wave")
	case "mp3":
		return strings.Contains(ct, "mpeg") || strings.Contains(ct, "mp3")
	case "opus":
		return strings.Contains(ct, "opus") || strings.Contains(ct, "ogg")
	case "flac":
		return strings.Contains(ct, "flac")
	case "pcm":
		return strings.Contains(ct, "pcm") || strings.Contains(ct, "octet-stream")
	case "aac":
		return strings.Contains(ct, "aac") || strings.Contains(ct, "mp4")
	}
	return strings.Contains(ct, strings.ToLower(format))
}
