package providers

import (
	"strings"
)

// Default endpoints and models for the Phase 0 live provider harness. Model
// names are defaults only: every one can be overridden per run with the
// AINOTE_LIVE_<PROVIDER>_* environment variables (see LiveEnvHelp).
const (
	DefaultGroqBaseURL         = "https://api.groq.com/openai/v1"
	DefaultOpenRouterBaseURL   = "https://openrouter.ai/api/v1"
	DefaultNVIDIABaseURL       = "https://integrate.api.nvidia.com/v1"
	DefaultOpenAIBaseURL       = "https://api.openai.com/v1"
	DefaultGeminiOpenAIBaseURL = "https://generativelanguage.googleapis.com/v1beta/openai"
	DefaultAnthropicBaseURL    = "https://api.anthropic.com/v1"
	DefaultElevenLabsBaseURL   = "https://api.elevenlabs.io"
	DefaultDeepgramBaseURL     = "https://api.deepgram.com"

	// DefaultChatPrompt is intentionally tiny so chat latency is dominated by
	// network and provider queueing rather than generation length.
	DefaultChatPrompt = "Reply with the single word: pong"

	// DefaultTTSText is long enough (~10 s at normal speaking rate) to span
	// several 4 s chunks with 400 ms overlap, and doubles as the reference
	// transcript for the closed-loop TTS -> chunked STT test.
	DefaultTTSText = "Please transcribe this continuous sentence carefully, because it is used to measure the first text latency when AINote sends overlapping audio chunks to the speech recognition provider."

	LiveEnvPrefix = "AINOTE_LIVE_"
)

// LiveCapability names one provider capability exercised by the live harness.
type LiveCapability string

const (
	CapChat LiveCapability = "chat"
	CapSTT  LiveCapability = "stt"
	CapTTS  LiveCapability = "tts"
)

// LiveProvider is a resolved provider preset. Specs are templates: API keys
// are attached by RunLive per run and are never stored here.
type LiveProvider struct {
	Name   string
	Label  string
	KeyEnv []string
	Chat   *ChatSpec
	STT    *STTSpec
	TTS    *TTSSpec
}

// Capabilities lists the live checks this provider supports, in report order.
func (p LiveProvider) Capabilities() []LiveCapability {
	var caps []LiveCapability
	if p.Chat != nil {
		caps = append(caps, CapChat)
	}
	if p.STT != nil {
		caps = append(caps, CapSTT)
	}
	if p.TTS != nil {
		caps = append(caps, CapTTS)
	}
	return caps
}

func liveEnvName(provider, suffix string) string {
	return LiveEnvPrefix + strings.ToUpper(provider) + "_" + suffix
}

// LiveEnvHelp lists the optional environment variables that override base
// URLs, models, voices, and the TTS prompt for a live run.
func LiveEnvHelp() []string {
	return []string{
		"AINOTE_LIVE_<PROVIDER>_BASE_URL",
		"AINOTE_LIVE_<PROVIDER>_CHAT_MODEL",
		"AINOTE_LIVE_<PROVIDER>_STT_MODEL",
		"AINOTE_LIVE_<PROVIDER>_TTS_MODEL",
		"AINOTE_LIVE_<PROVIDER>_TTS_VOICE",
		"AINOTE_LIVE_TTS_TEXT",
		"AINOTE_LIVE_CHAT_PROMPT",
	}
}

// ResolveLiveProviders builds the provider presets, applying env overrides.
func ResolveLiveProviders(env func(string) string) []LiveProvider {
	if env == nil {
		env = func(string) string { return "" }
	}
	base := func(provider, def string) string {
		return strings.TrimRight(envOr(env, liveEnvName(provider, "BASE_URL"), def), "/")
	}
	model := func(provider, suffix, def string) string {
		return envOr(env, liveEnvName(provider, suffix), def)
	}

	return []LiveProvider{
		{
			Name: "groq", Label: "Groq", KeyEnv: []string{"GROQ_API_KEY"},
			Chat: &ChatSpec{Provider: "groq", BaseURL: base("groq", DefaultGroqBaseURL), Model: model("groq", "CHAT_MODEL", "llama-3.3-70b-versatile"), Style: ChatStyleOpenAI},
			STT:  &STTSpec{Provider: "groq", BaseURL: base("groq", DefaultGroqBaseURL), Model: model("groq", "STT_MODEL", "whisper-large-v3-turbo"), Transport: STTTransportOpenAIMultipart},
			TTS:  &TTSSpec{Provider: "groq", BaseURL: base("groq", DefaultGroqBaseURL), Model: model("groq", "TTS_MODEL", "playai-tts"), Voice: model("groq", "TTS_VOICE", "Fritz-PlayAI"), Format: "wav", Style: TTSStyleOpenAI},
		},
		{
			Name: "openrouter", Label: "OpenRouter", KeyEnv: []string{"OPENROUTER_API_KEY"},
			Chat: &ChatSpec{Provider: "openrouter", BaseURL: base("openrouter", DefaultOpenRouterBaseURL), Model: model("openrouter", "CHAT_MODEL", "openai/gpt-4o-mini"), Style: ChatStyleOpenAI},
			STT:  &STTSpec{Provider: "openrouter", BaseURL: base("openrouter", DefaultOpenRouterBaseURL), Model: model("openrouter", "STT_MODEL", "openai/whisper-large-v3-turbo"), Transport: STTTransportOpenRouterJSON},
			TTS:  &TTSSpec{Provider: "openrouter", BaseURL: base("openrouter", DefaultOpenRouterBaseURL), Model: model("openrouter", "TTS_MODEL", "google/gemini-2.5-flash-tts"), Voice: model("openrouter", "TTS_VOICE", "Kore"), Format: "wav", Style: TTSStyleOpenAI},
		},
		{
			Name: "nvidia", Label: "NVIDIA", KeyEnv: []string{"NVIDIA_API_KEY", "NGC_API_KEY"},
			Chat: &ChatSpec{Provider: "nvidia", BaseURL: base("nvidia", DefaultNVIDIABaseURL), Model: model("nvidia", "CHAT_MODEL", "meta/llama-3.3-70b-instruct"), Style: ChatStyleOpenAI},
		},
		{
			Name: "openai", Label: "OpenAI", KeyEnv: []string{"OPENAI_API_KEY"},
			Chat: &ChatSpec{Provider: "openai", BaseURL: base("openai", DefaultOpenAIBaseURL), Model: model("openai", "CHAT_MODEL", "gpt-4o-mini"), Style: ChatStyleOpenAI},
			STT:  &STTSpec{Provider: "openai", BaseURL: base("openai", DefaultOpenAIBaseURL), Model: model("openai", "STT_MODEL", "whisper-1"), Transport: STTTransportOpenAIMultipart},
			TTS:  &TTSSpec{Provider: "openai", BaseURL: base("openai", DefaultOpenAIBaseURL), Model: model("openai", "TTS_MODEL", "gpt-4o-mini-tts"), Voice: model("openai", "TTS_VOICE", "alloy"), Format: "wav", Style: TTSStyleOpenAI},
		},
		{
			Name: "gemini", Label: "Google Gemini", KeyEnv: []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"},
			Chat: &ChatSpec{Provider: "gemini", BaseURL: base("gemini", DefaultGeminiOpenAIBaseURL), Model: model("gemini", "CHAT_MODEL", "gemini-2.5-flash"), Style: ChatStyleOpenAI},
		},
		{
			Name: "anthropic", Label: "Anthropic Claude", KeyEnv: []string{"ANTHROPIC_API_KEY"},
			// Model is discovered from /v1/models when AINOTE_LIVE_ANTHROPIC_CHAT_MODEL is unset.
			Chat: &ChatSpec{Provider: "anthropic", BaseURL: base("anthropic", DefaultAnthropicBaseURL), Model: model("anthropic", "CHAT_MODEL", ""), Style: ChatStyleAnthropic},
		},
		{
			Name: "elevenlabs", Label: "ElevenLabs", KeyEnv: []string{"ELEVENLABS_API_KEY", "XI_API_KEY"},
			TTS: &TTSSpec{Provider: "elevenlabs", BaseURL: base("elevenlabs", DefaultElevenLabsBaseURL), Model: model("elevenlabs", "TTS_MODEL", "eleven_multilingual_v2"), Voice: model("elevenlabs", "TTS_VOICE", "21m00Tcm4TlvDq8ikWAM"), Format: "mp3_44100_128", Style: TTSStyleElevenLabs},
		},
		{
			Name: "deepgram", Label: "Deepgram", KeyEnv: []string{"DEEPGRAM_API_KEY"},
			STT: &STTSpec{Provider: "deepgram", BaseURL: base("deepgram", DefaultDeepgramBaseURL), Model: model("deepgram", "STT_MODEL", "nova-3"), Transport: STTTransportDeepgramRaw},
			TTS: &TTSSpec{Provider: "deepgram", BaseURL: base("deepgram", DefaultDeepgramBaseURL), Voice: model("deepgram", "TTS_VOICE", "aura-asteria-en"), Style: TTSStyleDeepgram},
		},
	}
}
