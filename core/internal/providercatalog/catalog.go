package providercatalog

import (
	"fmt"
	"net/url"
	"strings"
)

// Tier names for provider grouping.
const (
	TierPriority = "priority"
	TierPaid     = "paid"
	TierCustom   = "custom"
)

// Capability names for what a provider can do.
const (
	CapChat         = "chat"
	CapSTT          = "stt"
	CapTTS          = "tts"
	CapSTTStreaming = "stt_streaming"
)

// Preset is a built-in provider preset. All presets are HTTPS-only by default;
// only localhost/custom presets may use HTTP.
type Preset struct {
	ID           string   `json:"id"`                   // e.g. "groq", "openrouter", "custom"
	Name         string   `json:"name"`                 // human-readable label
	Tier         string   `json:"tier"`                 // priority, paid, custom
	BaseURL      string   `json:"baseUrl"`              // default base URL
	AuthHeader   string   `json:"authHeader"`           // e.g. "Authorization", "x-api-key", "xi-api-key"
	AuthScheme   string   `json:"authScheme"`           // e.g. "Bearer", "" for x-api-key style
	Capabilities []string `json:"capabilities"`         // chat, stt, tts, stt_streaming
	ChatModels   []string `json:"chatModels,omitempty"` // curated defaults (manual override allowed)
	STTModels    []string `json:"sttModels,omitempty"`
	TTSModels    []string `json:"ttsModels,omitempty"`
	TTSVoices    []string `json:"ttsVoices,omitempty"`
	KeyEnvVars   []string `json:"keyEnvVars,omitempty"` // env var names for live spikes
}

// Presets returns the built-in provider presets.
func Presets() []Preset {
	return []Preset{
		{
			ID:         "groq",
			Name:       "Groq",
			Tier:       TierPriority,
			BaseURL:    "https://api.groq.com/openai/v1",
			AuthHeader: "Authorization",
			AuthScheme: "Bearer",
			// TTS: Groq decommissioned the PlayAI TTS models; its /models
			// endpoint listed no TTS models when verified on 2026-12-30. The
			// TTS adapter still supports the Groq base URL if a model returns,
			// and manual model/voice IDs are always accepted.
			Capabilities: []string{CapChat, CapSTT},
			ChatModels:   []string{"openai/gpt-oss-20b", "qwen/qwen3.8-27b", "openai/gpt-oss-120b"},
			STTModels:    []string{"whisper-large-v3-turbo", "whisper-large-v3", "whisper-1"},
			KeyEnvVars:   []string{"GROQ_API_KEY"},
		},
		{
			ID:           "openrouter",
			Name:         "OpenRouter",
			Tier:         TierPriority,
			BaseURL:      "https://openrouter.ai/api/v1",
			AuthHeader:   "Authorization",
			AuthScheme:   "Bearer",
			Capabilities: []string{CapChat, CapSTT, CapTTS},
			ChatModels:   []string{"openai/gpt-4o-mini", "openai/gpt-4.1-mini", "google/gemini-2.5-flash"},
			STTModels:    []string{"openai/whisper-large-v3-turbo", "openai/whisper-large-v3", "nvidia/nemotron-3.5-transcribe"},
			TTSModels:    []string{"google/gemini-2.5-flash-tts"},
			TTSVoices:    []string{"Kore", "Zephyr", "Puck"},
			KeyEnvVars:   []string{"OPENROUTER_API_KEY"},
		},
		{
			ID:           "nvidia",
			Name:         "NVIDIA",
			Tier:         TierPriority,
			BaseURL:      "https://integrate.api.nvidia.com/v1",
			AuthHeader:   "Authorization",
			AuthScheme:   "Bearer",
			Capabilities: []string{CapChat},
			ChatModels:   []string{"meta/llama-3.3-70b-instruct", "meta/llama-3.1-405b-instruct"},
			KeyEnvVars:   []string{"NVIDIA_API_KEY", "NGC_API_KEY"},
		},
		{
			ID:           "openai",
			Name:         "OpenAI",
			Tier:         TierPaid,
			BaseURL:      "https://api.openai.com/v1",
			AuthHeader:   "Authorization",
			AuthScheme:   "Bearer",
			Capabilities: []string{CapChat, CapSTT, CapTTS},
			ChatModels:   []string{"gpt-4o-mini", "gpt-4.1-mini", "gpt-4o"},
			STTModels:    []string{"whisper-1", "gpt-4o-transcribe"},
			TTSModels:    []string{"gpt-4o-mini-tts", "tts-1", "tts-1-hd"},
			TTSVoices:    []string{"alloy", "echo", "fable", "onyx", "nova", "shimmer"},
			KeyEnvVars:   []string{"OPENAI_API_KEY"},
		},
		{
			ID:           "gemini",
			Name:         "Google Gemini",
			Tier:         TierPaid,
			BaseURL:      "https://generativelanguage.googleapis.com/v1beta/openai",
			AuthHeader:   "x-goog-api-key",
			AuthScheme:   "",
			Capabilities: []string{CapChat},
			ChatModels:   []string{"gemini-2.5-flash", "gemini-2.5-pro"},
			KeyEnvVars:   []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"},
		},
		{
			ID:           "anthropic",
			Name:         "Anthropic Claude",
			Tier:         TierPaid,
			BaseURL:      "https://api.anthropic.com/v1",
			AuthHeader:   "x-api-key",
			AuthScheme:   "",
			Capabilities: []string{CapChat},
			ChatModels:   []string{"claude-3-7-sonnet-20250219", "claude-3-5-haiku-20241022"},
			KeyEnvVars:   []string{"ANTHROPIC_API_KEY"},
		},
		{
			ID:           "elevenlabs",
			Name:         "ElevenLabs",
			Tier:         TierPaid,
			BaseURL:      "https://api.elevenlabs.io",
			AuthHeader:   "xi-api-key",
			AuthScheme:   "",
			Capabilities: []string{CapSTT, CapTTS},
			STTModels:    []string{"scribe_v1"},
			TTSModels:    []string{"eleven_multilingual_v2", "eleven_turbo_v2_5"},
			TTSVoices:    []string{"21m00Tcm4TlvDq8ikWAM", "EXAVITQu4vr4xnSDxMaL"},
			KeyEnvVars:   []string{"ELEVENLABS_API_KEY", "XI_API_KEY"},
		},
		{
			ID:           "deepgram",
			Name:         "Deepgram",
			Tier:         TierPaid,
			BaseURL:      "https://api.deepgram.com",
			AuthHeader:   "Authorization",
			AuthScheme:   "Token",
			Capabilities: []string{CapSTT, CapTTS},
			STTModels:    []string{"nova-3", "nova-2"},
			TTSModels:    []string{"aura-asteria-en", "aura-luna-en"},
			KeyEnvVars:   []string{"DEEPGRAM_API_KEY"},
		},
		{
			ID:           "custom",
			Name:         "Custom OpenAI-compatible",
			Tier:         TierCustom,
			BaseURL:      "",
			AuthHeader:   "Authorization",
			AuthScheme:   "Bearer",
			Capabilities: []string{CapChat, CapSTT, CapTTS},
			KeyEnvVars:   nil,
		},
	}
}

// ByID returns the preset with the given ID, or nil if not found.
func ByID(id string) *Preset {
	for i := range Presets() {
		if Presets()[i].ID == id {
			return &Presets()[i]
		}
	}
	return nil
}

// PresetsByTier returns presets filtered by tier, preserving preset order.
func PresetsByTier(tier string) []Preset {
	var out []Preset
	for _, p := range Presets() {
		if p.Tier == tier {
			out = append(out, p)
		}
	}
	return out
}

// ValidateBaseURL checks that a base URL is well-formed. HTTP is only allowed
// for localhost (custom local presets like Ollama/LM Studio/llama.cpp).
//
// A base URL may include a path prefix such as "/openai/v1", "/api/v1", or
// "/v1beta/openai"; adapters append their endpoint paths (e.g.
// "/chat/completions", "/models") to this base. Query strings and fragments
// are rejected because endpoint paths are appended to the base URL.
func ValidateBaseURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("base URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid base URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("base URL must use http or https scheme")
	}
	if u.Hostname() == "" {
		return fmt.Errorf("base URL must include a host name")
	}
	if u.User != nil {
		return fmt.Errorf("base URL must not include credentials; enter the API key separately")
	}
	if u.Scheme == "http" {
		host := strings.ToLower(u.Hostname())
		if host != "localhost" && host != "127.0.0.1" && !strings.HasSuffix(host, ".localhost") {
			return fmt.Errorf("http base URL is only allowed for localhost (use https for remote endpoints)")
		}
	}
	if u.RawQuery != "" || u.ForceQuery {
		return fmt.Errorf("base URL must not include a query string")
	}
	if u.Fragment != "" {
		return fmt.Errorf("base URL must not include a fragment")
	}
	return nil
}

// LocalPresets returns common local OpenAI-compatible presets for custom provider setup.
func LocalPresets() []Preset {
	return []Preset{
		{
			ID:           "ollama",
			Name:         "Ollama",
			Tier:         TierCustom,
			BaseURL:      "http://localhost:11434/v1",
			AuthHeader:   "Authorization",
			AuthScheme:   "Bearer",
			Capabilities: []string{CapChat},
		},
		{
			ID:           "lmstudio",
			Name:         "LM Studio",
			Tier:         TierCustom,
			BaseURL:      "http://localhost:1234/v1",
			AuthHeader:   "Authorization",
			AuthScheme:   "Bearer",
			Capabilities: []string{CapChat},
		},
		{
			ID:           "llamacpp",
			Name:         "llama.cpp",
			Tier:         TierCustom,
			BaseURL:      "http://localhost:8080/v1",
			AuthHeader:   "Authorization",
			AuthScheme:   "Bearer",
			Capabilities: []string{CapChat},
		},
	}
}

// HasCapability returns true if the preset supports the given capability.
func (p *Preset) HasCapability(cap string) bool {
	for _, c := range p.Capabilities {
		if c == cap {
			return true
		}
	}
	return false
}
