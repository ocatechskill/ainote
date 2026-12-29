package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ainote/ainote/core/internal/audio"
)

// LiveOptions configures RunLive. Env and Client are injectable for tests.
type LiveOptions struct {
	Env           func(string) string
	Providers     []string // lower-case provider names; empty = all
	Client        *http.Client
	ChatPrompt    string
	TTSText       string
	SkipChat      bool
	SkipSTT       bool
	SkipTTS       bool
	SkipChunked   bool
	ChunkDuration time.Duration // default 4 s
	Overlap       time.Duration // default 400 ms; negative = no overlap
	MaxChunks     int           // 0 = all chunks
	Language      string        // default "en"
	WorkDir       string        // TTS clips, canonical source WAV, and chunk WAVs
	AudioWAV      []byte        // optional user-supplied PCM16 WAV for STT/chunk tests
	AudioSource   string        // label for AudioWAV, e.g. "file:..." or "recorded"
	ReferenceText string        // optional expected transcript for AudioWAV
}

// LiveProviderStatus reports key presence (never the key) and chosen models.
type LiveProviderStatus struct {
	Provider     string   `json:"provider"`
	Label        string   `json:"label"`
	KeyEnv       string   `json:"keyEnv"`
	KeyPresent   bool     `json:"keyPresent"`
	Capabilities []string `json:"capabilities"`
	ChatModel    string   `json:"chatModel,omitempty"`
	STTModel     string   `json:"sttModel,omitempty"`
	TTSModel     string   `json:"ttsModel,omitempty"`
	TTSVoice     string   `json:"ttsVoice,omitempty"`
}

// LiveAudioSource describes the audio used for STT and chunked tests.
type LiveAudioSource struct {
	Source        string         `json:"source"`
	Path          string         `json:"path,omitempty"`
	SampleRate    int            `json:"sampleRate,omitempty"`
	Channels      int            `json:"channels,omitempty"`
	BitsPerSample int            `json:"bitsPerSample,omitempty"`
	DurationMs    int64          `json:"durationMs,omitempty"`
	DataBytes     int            `json:"dataBytes,omitempty"`
	SourceFormat  *audio.PCMInfo `json:"sourceFormat,omitempty"`
	ReferenceText string         `json:"referenceText,omitempty"`
	Chunks        []audio.Chunk  `json:"chunks,omitempty"`
	Error         string         `json:"error,omitempty"`
}

// ChunkedResult is the near-real-time dictation prototype for one provider:
// the source WAV is cut into fixed chunks with overlap, each chunk is sent to
// the provider's batch STT endpoint, and transcripts are merged with
// audio.MergeOverlaps.
type ChunkedResult struct {
	Provider          string      `json:"provider"`
	Model             string      `json:"model"`
	Transport         string      `json:"transport"`
	ChunkDurationMs   int64       `json:"chunkDurationMs"`
	OverlapMs         int64       `json:"overlapMs"`
	ChunkCount        int         `json:"chunkCount"`
	ChunksTested      int         `json:"chunksTested"`
	FirstChunkAudioMs int64       `json:"firstChunkAudioMs,omitempty"`
	FirstChunkRTMs    int64       `json:"firstChunkRoundTripMs,omitempty"`
	FirstTextMs       int64       `json:"firstTextMs,omitempty"`
	TotalRoundTripMs  int64       `json:"totalRoundTripMs,omitempty"`
	OK                bool        `json:"ok"`
	Chunks            []STTResult `json:"chunks,omitempty"`
	MergedText        string      `json:"mergedText,omitempty"`
	RawConcatText     string      `json:"rawConcatText,omitempty"`
	ReferenceText     string      `json:"referenceText,omitempty"`
	WERMerged         *float64    `json:"werMerged,omitempty"`
	WERRaw            *float64    `json:"werRaw,omitempty"`
	Error             string      `json:"error,omitempty"`
	Skipped           bool        `json:"skipped,omitempty"`
	SkipReason        string      `json:"skipReason,omitempty"`
}

// LiveSummary aggregates the run. LiveCalls counts top-level executed calls
// (a chunked run counts once; per-chunk calls are in ChunkedResult.Chunks).
type LiveSummary struct {
	Note                 string   `json:"note,omitempty"`
	ProvidersWithKeys    []string `json:"providersWithKeys"`
	ProvidersMissingKeys []string `json:"providersMissingKeys"`
	ChatOK               int      `json:"chatOk"`
	ChatFailed           int      `json:"chatFailed"`
	ChatSkipped          int      `json:"chatSkipped"`
	TTSOK                int      `json:"ttsOk"`
	TTSFailed            int      `json:"ttsFailed"`
	TTSSkipped           int      `json:"ttsSkipped"`
	STTOK                int      `json:"sttOk"`
	STTFailed            int      `json:"sttFailed"`
	STTSkipped           int      `json:"sttSkipped"`
	ChunkedOK            int      `json:"chunkedOk"`
	ChunkedFailed        int      `json:"chunkedFailed"`
	ChunkedSkipped       int      `json:"chunkedSkipped"`
	ChunkCalls           int      `json:"chunkCalls"`
	LiveCalls            int      `json:"liveCalls"`
	Failed               int      `json:"failed"`
	OK                   bool     `json:"ok"`
}

// LongCaptureReport is the offline 30-60 s capture + forced-cut chunk check
// (P0-08). It needs no provider keys.
type LongCaptureReport struct {
	Seconds         float64       `json:"seconds"`
	WAVPath         string        `json:"wavPath,omitempty"`
	WAVValid        bool          `json:"wavValid"`
	DurationMs      int64         `json:"durationMs"`
	DataBytes       int64         `json:"dataBytes"`
	RMSAverage      float64       `json:"rmsAverage"`
	RMSPeak         float64       `json:"rmsPeak"`
	Discontinuities int           `json:"discontinuities"`
	AutoStopped     bool          `json:"autoStopped"`
	WAVError        string        `json:"wavError,omitempty"`
	ChunkDurationMs int64         `json:"chunkDurationMs"`
	OverlapMs       int64         `json:"overlapMs"`
	ChunkCount      int           `json:"chunkCount"`
	Chunks          []audio.Chunk `json:"chunks,omitempty"`
	ChunkError      string        `json:"chunkError,omitempty"`
	ReassembledMs   int64         `json:"reassembledMs"`   // sum of chunk durations; overlaps counted per chunk
	SourceCoveredMs int64         `json:"sourceCoveredMs"` // end of last chunk in source time
	Error           string        `json:"error,omitempty"`
}

// LiveReport is the JSON document printed by `ainote-spike live`.
type LiveReport struct {
	GeneratedAt string               `json:"generatedAt"`
	DurationMs  int64                `json:"durationMs"`
	Providers   []LiveProviderStatus `json:"providers"`
	Audio       *LiveAudioSource     `json:"audio,omitempty"`
	Chat        []ChatResult         `json:"chat"`
	TTS         []TTSResult          `json:"tts"`
	STT         []STTResult          `json:"stt"`
	Chunked     []ChunkedResult      `json:"chunked"`
	LongCapture *LongCaptureReport   `json:"longCapture,omitempty"`
	Summary     LiveSummary          `json:"summary"`
}

// RunLive executes the env-gated live harness. Missing keys skip the affected
// checks instead of failing; keys are never included in the returned report.
func RunLive(ctx context.Context, opts LiveOptions) LiveReport {
	started := time.Now()
	env := opts.Env
	if env == nil {
		env = os.Getenv
	}
	client := opts.Client
	if client == nil {
		client = &http.Client{}
	}
	report := LiveReport{
		GeneratedAt: started.UTC().Format(time.RFC3339Nano),
		Chat:        []ChatResult{},
		TTS:         []TTSResult{},
		STT:         []STTResult{},
		Chunked:     []ChunkedResult{},
	}
	chatPrompt := opts.ChatPrompt
	if chatPrompt == "" {
		chatPrompt = envOr(env, "AINOTE_LIVE_CHAT_PROMPT", DefaultChatPrompt)
	}
	ttsText := opts.TTSText
	if ttsText == "" {
		ttsText = envOr(env, "AINOTE_LIVE_TTS_TEXT", DefaultTTSText)
	}
	chunkDur := opts.ChunkDuration
	if chunkDur == 0 {
		chunkDur = 4 * time.Second
	}
	overlap := opts.Overlap
	if overlap == 0 {
		overlap = 400 * time.Millisecond
	}
	if overlap < 0 {
		overlap = 0
	}
	language := opts.Language
	if language == "" {
		language = "en"
	}

	// Provider selection.
	known := map[string]bool{}
	wanted := map[string]bool{}
	for _, n := range opts.Providers {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
			wanted[n] = true
		}
	}
	var selected []LiveProvider
	for _, p := range ResolveLiveProviders(env) {
		known[p.Name] = true
		if len(wanted) == 0 || wanted[p.Name] {
			selected = append(selected, p)
		}
	}
	var notes []string
	for n := range wanted {
		if !known[n] {
			notes = append(notes, "unknown provider filter ignored: "+n)
		}
	}

	// Key presence and provider status.
	keys := map[string]string{}
	for _, p := range selected {
		key, _ := envLookup(env, p.KeyEnv...)
		keys[p.Name] = key
		st := LiveProviderStatus{
			Provider: p.Name, Label: p.Label,
			KeyEnv: strings.Join(p.KeyEnv, " or "), KeyPresent: key != "",
		}
		for _, c := range p.Capabilities() {
			st.Capabilities = append(st.Capabilities, string(c))
		}
		if p.Chat != nil {
			st.ChatModel = p.Chat.Model
		}
		if p.STT != nil {
			st.STTModel = p.STT.Model
		}
		if p.TTS != nil {
			st.TTSModel = p.TTS.Model
			st.TTSVoice = p.TTS.Voice
		}
		report.Providers = append(report.Providers, st)
		if key != "" {
			report.Summary.ProvidersWithKeys = append(report.Summary.ProvidersWithKeys, p.Name)
		} else {
			report.Summary.ProvidersMissingKeys = append(report.Summary.ProvidersMissingKeys, p.Name)
		}
	}

	// 1. TTS first: a WAV-capable TTS result can seed the STT/chunk audio.
	if !opts.SkipTTS {
		for _, p := range selected {
			if p.TTS == nil {
				continue
			}
			base := TTSResult{Provider: p.Name, Model: p.TTS.Model, Voice: p.TTS.Voice, Format: p.TTS.Format}
			key := keys[p.Name]
			if key == "" {
				base.Skipped = true
				base.SkipReason = strings.Join(p.KeyEnv, " or ") + " not set"
				report.TTS = append(report.TTS, base)
				continue
			}
			spec := *p.TTS
			spec.APIKey = key
			spec.Text = ttsText
			spec.Client = client
			res := Synthesize(ctx, spec)
			if res.OK && opts.WorkDir != "" {
				if err := os.MkdirAll(opts.WorkDir, 0o700); err == nil {
					path := filepath.Join(opts.WorkDir, "live-tts-"+p.Name+"."+audioExt(res.WAVInfo, res.ContentType, res.Format))
					if werr := os.WriteFile(path, res.Audio, 0o600); werr != nil {
						res.Quirk = addQuirk(res.Quirk, "could not save audio: "+werr.Error())
					} else {
						res.SavedPath = path
					}
				} else {
					res.Quirk = addQuirk(res.Quirk, "could not create work dir: "+err.Error())
				}
			}
			report.TTS = append(report.TTS, res)
		}
	}

	// 2. Choose the audio source for STT and chunk tests.
	audioReport := &LiveAudioSource{}
	var sourceWAV []byte
	var sourceRef, audioReason string
	audioReport.SourceFormat = nil
	if len(opts.AudioWAV) > 0 {
		wav, srcInfo, err := audio.CanonicalizePCM16WAV(opts.AudioWAV)
		if err != nil {
			audioReason = "supplied audio is not usable PCM16 WAV: " + err.Error()
			audioReport.Error = audioReason
		} else {
			sourceWAV = wav
			sourceRef = opts.ReferenceText
			audioReport.Source = opts.AudioSource
			if audioReport.Source == "" {
				audioReport.Source = "supplied"
			}
			audioReport.SourceFormat = &srcInfo
		}
	} else {
		for i := range report.TTS {
			r := &report.TTS[i]
			if !r.OK || len(r.Audio) < 12 || !bytes.HasPrefix(r.Audio, []byte("RIFF")) {
				continue
			}
			wav, srcInfo, err := audio.CanonicalizePCM16WAV(r.Audio)
			if err != nil {
				continue
			}
			sourceWAV = wav
			sourceRef = ttsText
			audioReport.Source = "tts:" + r.Provider
			audioReport.SourceFormat = &srcInfo
			break
		}
		if len(sourceWAV) == 0 && audioReason == "" {
			audioReason = "no test audio: pass -wav or -record, or configure a WAV-capable TTS key (Groq, OpenAI, or OpenRouter)"
		}
	}

	var chunkErr string
	var durationMs int64
	if len(sourceWAV) > 0 {
		audioReport.ReferenceText = sourceRef
		if _, info, err := audio.DecodePCM16WAV(sourceWAV); err == nil {
			audioReport.SampleRate = info.SampleRate
			audioReport.Channels = info.Channels
			audioReport.BitsPerSample = info.BitsPerSample
			audioReport.DurationMs = info.DurationMs
			audioReport.DataBytes = info.DataBytes
			durationMs = info.DurationMs
		}
		if opts.WorkDir != "" {
			if err := os.MkdirAll(opts.WorkDir, 0o700); err != nil {
				chunkErr = "create work dir: " + err.Error()
			} else {
				srcPath := filepath.Join(opts.WorkDir, "live-source.wav")
				if err := os.WriteFile(srcPath, sourceWAV, 0o600); err != nil {
					chunkErr = "write source WAV: " + err.Error()
				} else {
					audioReport.Path = srcPath
					if !opts.SkipChunked {
						chunkDir := filepath.Join(opts.WorkDir, "live-chunks")
						_ = os.RemoveAll(chunkDir)
						chunks, err := audio.SplitWAV(srcPath, audio.ChunkOptions{
							ChunkDuration: chunkDur,
							Overlap:       overlap,
							OutDir:        chunkDir,
							Prefix:        "live",
						})
						if err != nil {
							chunkErr = "split chunks: " + err.Error()
						} else {
							audioReport.Chunks = chunks
						}
					}
				}
			}
			if chunkErr != "" {
				audioReport.Error = addQuirk(audioReport.Error, chunkErr)
			}
		} else if !opts.SkipChunked {
			chunkErr = "work directory is required to write chunks"
		}
	}
	if audioReport.Source != "" || audioReport.Error != "" || len(audioReport.Chunks) > 0 {
		report.Audio = audioReport
	}

	// 3. Chat.
	if !opts.SkipChat {
		for _, p := range selected {
			if p.Chat == nil {
				continue
			}
			base := ChatResult{Provider: p.Name, Model: p.Chat.Model, Endpoint: chatEndpoint(p.Chat.Style)}
			key := keys[p.Name]
			if key == "" {
				base.Skipped = true
				base.SkipReason = strings.Join(p.KeyEnv, " or ") + " not set"
				report.Chat = append(report.Chat, base)
				continue
			}
			spec := *p.Chat
			spec.APIKey = key
			spec.Prompt = chatPrompt
			spec.Stream = true
			spec.Client = client
			if p.Name == "anthropic" && spec.Model == "" {
				model, derr := discoverAnthropicModel(ctx, client, spec.BaseURL, key)
				if derr != nil {
					base.Error = "model discovery via /models failed: " + sanitizeNetworkError(derr, key) + " (set AINOTE_LIVE_ANTHROPIC_CHAT_MODEL)"
					report.Chat = append(report.Chat, base)
					continue
				}
				spec.Model = model
			}
			report.Chat = append(report.Chat, Chat(ctx, spec))
		}
	}

	// 4. Full-file STT.
	if !opts.SkipSTT {
		for _, p := range selected {
			if p.STT == nil {
				continue
			}
			base := STTResult{Provider: p.Name, Model: p.STT.Model, Transport: p.STT.Transport}
			if keys[p.Name] == "" {
				base.Skipped = true
				base.SkipReason = strings.Join(p.KeyEnv, " or ") + " not set"
				report.STT = append(report.STT, base)
				continue
			}
			if len(sourceWAV) == 0 {
				base.Skipped = true
				base.SkipReason = audioReason
				report.STT = append(report.STT, base)
				continue
			}
			spec := *p.STT
			spec.APIKey = keys[p.Name]
			spec.Client = client
			spec.Audio = sourceWAV
			spec.AudioMs = durationMs
			spec.Filename = "live-source.wav"
			spec.Language = language
			report.STT = append(report.STT, Transcribe(ctx, spec))
		}
	}

	// 5. Chunked STT prototype (forced cuts + overlap + dedupe).
	if !opts.SkipChunked {
		for _, p := range selected {
			if p.STT == nil {
				continue
			}
			cr := ChunkedResult{
				Provider: p.Name, Model: p.STT.Model, Transport: p.STT.Transport,
				ChunkDurationMs: chunkDur.Milliseconds(), OverlapMs: overlap.Milliseconds(),
				ReferenceText: sourceRef,
			}
			switch {
			case keys[p.Name] == "":
				cr.Skipped, cr.SkipReason = true, strings.Join(p.KeyEnv, " or ")+" not set"
			case len(sourceWAV) == 0:
				cr.Skipped, cr.SkipReason = true, audioReason
			case chunkErr != "":
				cr.Skipped, cr.SkipReason = true, chunkErr
			}
			chunks := audioReport.Chunks
			if !cr.Skipped {
				if opts.MaxChunks > 0 && len(chunks) > opts.MaxChunks {
					chunks = chunks[:opts.MaxChunks]
				}
				if len(chunks) == 0 {
					cr.Skipped, cr.SkipReason = true, "no chunks available"
				}
			}
			if cr.Skipped {
				report.Chunked = append(report.Chunked, cr)
				continue
			}
			cr.ChunkCount = len(chunks)
			allOK := true
			var texts []string
			for i, ch := range chunks {
				data, rerr := os.ReadFile(ch.Path)
				if rerr != nil {
					r := STTResult{
						Provider: p.Name, Model: p.STT.Model, Transport: p.STT.Transport,
						AudioMs: ch.DurationMs, Error: "read chunk: " + rerr.Error(),
					}
					cr.Chunks = append(cr.Chunks, r)
					allOK = false
					if cr.Error == "" {
						cr.Error = fmt.Sprintf("chunk %d: %s", i+1, r.Error)
					}
					continue
				}
				spec := *p.STT
				spec.APIKey = keys[p.Name]
				spec.Client = client
				spec.Audio = data
				spec.AudioMs = ch.DurationMs
				spec.Filename = filepath.Base(ch.Path)
				spec.Language = language
				r := Transcribe(ctx, spec)
				cr.Chunks = append(cr.Chunks, r)
				cr.TotalRoundTripMs += r.LatencyMs
				if i == 0 {
					cr.FirstChunkAudioMs = ch.DurationMs
					cr.FirstChunkRTMs = r.LatencyMs
				}
				if r.OK {
					texts = append(texts, r.Text)
				} else {
					allOK = false
					if cr.Error == "" {
						cr.Error = fmt.Sprintf("chunk %d: %s", i+1, r.Error)
					}
				}
			}
			cr.ChunksTested = len(cr.Chunks)
			cr.OK = allOK && len(cr.Chunks) > 0
			if cr.OK {
				// In live dictation the first chunk only finishes uploading after
				// its audio duration has elapsed (plus overlap before the next cut).
				cr.FirstTextMs = cr.FirstChunkAudioMs + cr.FirstChunkRTMs
			}
			cr.RawConcatText = strings.Join(texts, " ")
			cr.MergedText = audio.MergeOverlaps(texts)
			if sourceRef != "" && len(texts) > 0 {
				if wer, ok := wordErrorRate(sourceRef, cr.MergedText); ok {
					cr.WERMerged = &wer
				}
				if wer, ok := wordErrorRate(sourceRef, cr.RawConcatText); ok {
					cr.WERRaw = &wer
				}
			}
			report.Chunked = append(report.Chunked, cr)
		}
	}

	// Summary + cleanup of raw audio buffers.
	for i := range report.TTS {
		report.TTS[i].Audio = nil
	}
	sum := &report.Summary
	for _, r := range report.Chat {
		switch {
		case r.Skipped:
			sum.ChatSkipped++
		case r.OK:
			sum.ChatOK++
		default:
			sum.ChatFailed++
		}
	}
	for _, r := range report.TTS {
		switch {
		case r.Skipped:
			sum.TTSSkipped++
		case r.OK:
			sum.TTSOK++
		default:
			sum.TTSFailed++
		}
	}
	for _, r := range report.STT {
		switch {
		case r.Skipped:
			sum.STTSkipped++
		case r.OK:
			sum.STTOK++
		default:
			sum.STTFailed++
		}
	}
	for _, r := range report.Chunked {
		switch {
		case r.Skipped:
			sum.ChunkedSkipped++
		case r.OK:
			sum.ChunkedOK++
		default:
			sum.ChunkedFailed++
		}
		sum.ChunkCalls += r.ChunksTested
	}
	sum.LiveCalls = sum.ChatOK + sum.ChatFailed + sum.TTSOK + sum.TTSFailed + sum.STTOK + sum.STTFailed + sum.ChunkedOK + sum.ChunkedFailed
	sum.Failed = sum.ChatFailed + sum.TTSFailed + sum.STTFailed + sum.ChunkedFailed
	sum.OK = sum.Failed == 0
	if sum.LiveCalls == 0 {
		notes = append(notes, "no live provider calls executed (missing API keys and/or no test audio available)")
	}
	if sum.OK {
		sum.OK = sum.LiveCalls > 0
	}
	sum.Note = strings.Join(notes, "; ")
	report.DurationMs = time.Since(started).Milliseconds()
	return report
}

func chatEndpoint(style string) string {
	if style == ChatStyleAnthropic {
		return "/messages"
	}
	return "/chat/completions"
}

func audioExt(info *audio.PCMInfo, contentType, format string) string {
	ct := strings.ToLower(contentType)
	switch {
	case info != nil || strings.Contains(ct, "wav") || strings.HasPrefix(strings.ToLower(format), "wav"):
		return "wav"
	case strings.Contains(ct, "mpeg"), strings.Contains(ct, "mp3"), strings.Contains(strings.ToLower(format), "mp3"):
		return "mp3"
	case strings.Contains(ct, "ogg"), strings.Contains(ct, "opus"):
		return "ogg"
	case strings.Contains(ct, "flac"):
		return "flac"
	case strings.Contains(ct, "pcm"), strings.Contains(ct, "octet-stream"):
		return "pcm"
	case strings.Contains(ct, "mp4"), strings.Contains(ct, "aac"):
		return "m4a"
	}
	return "bin"
}

// discoverAnthropicModel picks the first model from GET /v1/models so the
// optional Claude check keeps working as Anthropic retires model IDs.
func discoverAnthropicModel(ctx context.Context, client *http.Client, baseURL, key string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/models?limit=20", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", liveUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("invalid /models response")
	}
	if len(out.Data) == 0 || strings.TrimSpace(out.Data[0].ID) == "" {
		return "", fmt.Errorf("no models returned")
	}
	return out.Data[0].ID, nil
}
