package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ainote/ainote/core/internal/audio"
	"github.com/ainote/ainote/core/internal/paths"
	"github.com/ainote/ainote/core/internal/providers"
)

func cmdLive(args []string) int {
	fs := flag.NewFlagSet("live", flag.ContinueOnError)
	providersFlag := fs.String("providers", "", "comma-separated providers to test (default: all)")
	wavPath := fs.String("wav", "", "PCM16 WAV file to use for STT and chunk tests (any rate/channels are converted to 16 kHz mono)")
	recordSecs := fs.Float64("record", 0, "record N seconds from the microphone and use it as the test audio")
	deviceID := fs.String("device", "", "capture endpoint ID for -record/-long-capture (default: system microphone)")
	longSecs := fs.Float64("long-capture", 0, "record N seconds (30-60 recommended) to validate long WAV capture and forced-cut chunking without keys")
	chunkSecs := fs.Float64("chunk-seconds", 4, "chunk duration in seconds (planned dictation range is 4-8 s)")
	overlapMs := fs.Int("overlap-ms", 400, "overlap between consecutive chunks in milliseconds (0 = none)")
	maxChunks := fs.Int("max-chunks", 0, "maximum chunks per provider in the chunked test (0 = all)")
	workDir := fs.String("work-dir", "", "directory for TTS clips, the canonical source WAV, and chunks (default: <recordings>/spikes/live)")
	skipChat := fs.Bool("skip-chat", false, "skip chat checks")
	skipSTT := fs.Bool("skip-stt", false, "skip full-file STT checks")
	skipChunked := fs.Bool("skip-chunked", false, "skip the chunked STT latency prototype")
	skipTTS := fs.Bool("skip-tts", false, "skip TTS checks (no TTS clip can seed STT audio)")
	chatPrompt := fs.String("chat-prompt", "", "chat prompt (default: "+providers.DefaultChatPrompt+")")
	ttsText := fs.String("tts-text", "", "text synthesized by TTS checks (default: built-in ~10 s sentence)")
	language := fs.String("language", "en", "language code passed to STT when the provider supports it")
	reference := fs.String("reference", "", "expected transcript for -wav audio (enables WER comparison)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	fail := func(format string, a ...any) int {
		fmt.Fprintf(os.Stderr, "live: "+format+"\n", a...)
		return 2
	}
	if *wavPath != "" && *recordSecs > 0 {
		return fail("-wav and -record are mutually exclusive")
	}
	if *recordSecs < 0 || *recordSecs > 60 {
		return fail("-record must be between 0 and 60 seconds")
	}
	if *longSecs < 0 || *longSecs > 120 {
		return fail("-long-capture must be between 0 and 120 seconds")
	}
	if *maxChunks < 0 {
		return fail("-max-chunks must be 0 or positive")
	}
	chunkDur, overlap, liveOverlap, err := resolveChunkOptions(*chunkSecs, *overlapMs)
	if err != nil {
		return fail("%v", err)
	}

	recDir, err := paths.SpikeRecordingsDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "live: resolve recordings dir:", err)
		return 1
	}
	if err := paths.EnsureDir(recDir); err != nil {
		fmt.Fprintln(os.Stderr, "live:", err)
		return 1
	}
	wd := strings.TrimSpace(*workDir)
	if wd == "" {
		wd = filepath.Join(recDir, "live")
	}
	if err := paths.EnsureDir(wd); err != nil {
		fmt.Fprintln(os.Stderr, "live:", err)
		return 1
	}

	exit := 0

	// Offline 30-60 s capture + forced-cut chunk validation (P0-08).
	var longReport *providers.LongCaptureReport
	if *longSecs > 0 {
		fmt.Fprintf(os.Stderr, "long capture: recording %.1fs (speak normally or play audio)...\n", *longSecs)
		longReport = runLongCapture(recDir, wd, *longSecs, *deviceID, chunkDur, overlap)
		if longReport.Error != "" {
			fmt.Fprintln(os.Stderr, "live: long capture failed:", longReport.Error)
			exit = 1
		} else if longReport.ChunkError != "" {
			fmt.Fprintln(os.Stderr, "live: long capture chunking failed:", longReport.ChunkError)
			exit = 1
		} else {
			fmt.Fprintf(os.Stderr, "long capture: %.2fs valid=%v -> %d chunks (%.1fs source covered)\n",
				float64(longReport.DurationMs)/1000, longReport.WAVValid, longReport.ChunkCount, float64(longReport.SourceCoveredMs)/1000)
		}
	}

	// Pick the audio used for STT and chunk tests.
	var audioWAV []byte
	var audioSource, refText string
	switch {
	case *wavPath != "":
		data, rerr := os.ReadFile(*wavPath)
		if rerr != nil {
			fmt.Fprintln(os.Stderr, "live: read -wav:", rerr)
			return 1
		}
		audioWAV = data
		audioSource = "file:" + filepath.Base(*wavPath)
		refText = *reference
	case *recordSecs > 0:
		fmt.Fprintf(os.Stderr, "recording %.1fs of test speech; read a clear sentence now...\n", *recordSecs)
		path, _, rerr := recordWAV(recDir, *recordSecs, *deviceID, "test audio recording")
		if rerr != nil {
			fmt.Fprintln(os.Stderr, "live: test recording failed:", rerr)
			return 1
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			fmt.Fprintln(os.Stderr, "live: read test recording:", rerr)
			return 1
		}
		audioWAV = data
		audioSource = "recorded"
		refText = *reference
	case longReport != nil && longReport.Error == "" && longReport.WAVValid:
		if data, rerr := os.ReadFile(longReport.WAVPath); rerr == nil {
			audioWAV = data
			audioSource = "recorded-long"
			refText = *reference
		}
	}

	var filter []string
	for _, n := range strings.Split(*providersFlag, ",") {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
			filter = append(filter, n)
		}
	}
	opts := providers.LiveOptions{
		Providers:     filter,
		ChatPrompt:    *chatPrompt,
		TTSText:       *ttsText,
		SkipChat:      *skipChat,
		SkipSTT:       *skipSTT,
		SkipTTS:       *skipTTS,
		SkipChunked:   *skipChunked,
		ChunkDuration: chunkDur,
		Overlap:       liveOverlap,
		MaxChunks:     *maxChunks,
		Language:      *language,
		WorkDir:       wd,
		AudioWAV:      audioWAV,
		AudioSource:   audioSource,
		ReferenceText: refText,
	}

	fmt.Fprintln(os.Stderr, "running live provider checks (providers without API keys are skipped)...")
	report := providers.RunLive(context.Background(), opts)
	report.LongCapture = longReport
	if report.Summary.Failed > 0 {
		exit = 1
	}
	if report.Audio != nil && strings.HasPrefix(report.Audio.Error, "supplied audio") {
		exit = 1
	}

	printJSON(report)
	// Persist the report as a timestamped artifact (keys are never included).
	if ts := time.Now().UTC().Format("20060102-150405"); ts != "" {
		outDir := filepath.Join("artifacts", "phase0")
		_ = os.MkdirAll(outDir, 0o700)
		path := filepath.Join(outDir, fmt.Sprintf("live-%s.json", ts))
		if data, jerr := json.MarshalIndent(report, "", "  "); jerr == nil {
			if werr := os.WriteFile(path, data, 0o600); werr == nil {
				fmt.Fprintf(os.Stderr, "wrote %s\n", path)
			}
		}
	}
	printLiveSummary(&report, os.Stderr)
	return exit
}

// resolveChunkOptions validates chunk flags and returns the chunk duration, the
// overlap for audio.SplitWAV (0 allowed), and the value for
// providers.LiveOptions.Overlap (0 there means "use the 400 ms default", so an
// explicit zero is passed as -1).
func resolveChunkOptions(seconds float64, overlapMs int) (chunk, overlap, liveOverlap time.Duration, err error) {
	if seconds < 0.25 || seconds > 60 {
		return 0, 0, 0, errors.New("-chunk-seconds must be between 0.25 and 60")
	}
	if overlapMs < 0 || overlapMs > 2000 {
		return 0, 0, 0, errors.New("-overlap-ms must be between 0 and 2000")
	}
	chunk = time.Duration(seconds*1000) * time.Millisecond
	overlap = time.Duration(overlapMs) * time.Millisecond
	if overlap >= chunk {
		return 0, 0, 0, errors.New("-overlap-ms must be smaller than the chunk duration")
	}
	liveOverlap = overlap
	if liveOverlap == 0 {
		liveOverlap = -1
	}
	return chunk, overlap, liveOverlap, nil
}

func recordWAV(dir string, seconds float64, deviceID, label string) (string, audio.Summary, error) {
	if err := paths.EnsureDir(dir); err != nil {
		return "", audio.Summary{}, err
	}
	rec := audio.NewRecorder(dir, audio.Callbacks{})
	start, err := rec.StartOn(deviceID, time.Duration(seconds*1000)*time.Millisecond+500*time.Millisecond)
	if err != nil {
		return "", audio.Summary{}, err
	}
	fmt.Fprintf(os.Stderr, "%s %.2fs on %q...\n", label, seconds, start.Device)
	time.Sleep(time.Duration(seconds * float64(time.Second)))
	summary, stopErr := rec.Stop()
	if _, verr := audio.ValidateWAV(summary.Path); verr != nil {
		if stopErr == nil {
			stopErr = fmt.Errorf("WAV validation failed: %w", verr)
		}
	}
	return summary.Path, summary, stopErr
}

func runLongCapture(recDir, workDir string, seconds float64, deviceID string, chunk, overlap time.Duration) *providers.LongCaptureReport {
	rep := &providers.LongCaptureReport{
		Seconds:         seconds,
		ChunkDurationMs: chunk.Milliseconds(),
		OverlapMs:       overlap.Milliseconds(),
	}
	path, summary, err := recordWAV(recDir, seconds, deviceID, "long capture recording")
	rep.WAVPath = path
	rep.WAVValid = summary.WAVValid
	rep.WAVError = summary.WAVError
	rep.DurationMs = summary.DurationMs
	rep.DataBytes = summary.DataBytes
	rep.RMSAverage = summary.RMSAverage
	rep.RMSPeak = summary.RMSPeak
	rep.Discontinuities = summary.Discontinuities
	rep.AutoStopped = summary.AutoStopped
	if err != nil {
		rep.Error = err.Error()
		return rep
	}
	chunkDir := filepath.Join(workDir, "long-chunks")
	_ = os.RemoveAll(chunkDir)
	chunks, cerr := audio.SplitWAV(path, audio.ChunkOptions{
		ChunkDuration: chunk,
		Overlap:       overlap,
		OutDir:        chunkDir,
		Prefix:        "long",
	})
	if cerr != nil {
		rep.ChunkError = cerr.Error()
		return rep
	}
	rep.Chunks = chunks
	rep.ChunkCount = len(chunks)
	for _, c := range chunks {
		rep.ReassembledMs += c.DurationMs
	}
	if len(chunks) > 0 {
		rep.SourceCoveredMs = chunks[len(chunks)-1].EndMs
	}
	return rep
}

func printLiveSummary(r *providers.LiveReport, w *os.File) {
	s := r.Summary
	fmt.Fprintln(w)
	fmt.Fprintln(w, "=== live provider summary ===")
	fmt.Fprintf(w, "providers with keys: %s\n", joinOrNone(s.ProvidersWithKeys))
	fmt.Fprintf(w, "providers missing keys: %s\n", joinOrNone(s.ProvidersMissingKeys))
	fmt.Fprintf(w, "live calls: %d, failed: %d, ok: %v\n", s.LiveCalls, s.Failed, s.OK)
	if s.Note != "" {
		fmt.Fprintln(w, "note:", s.Note)
	}
	for _, c := range r.Chat {
		if c.Skipped {
			fmt.Fprintf(w, "chat  %-10s SKIPPED (%s)\n", c.Provider, c.SkipReason)
			continue
		}
		fmt.Fprintf(w, "chat  %-10s %-28s ok=%-5v total=%5dms firstText=%5dms text=%q %s%s\n",
			c.Provider, c.Model, c.OK, c.LatencyMs, c.FirstTextMs, c.Text, quirkText(c.Quirk), errText(c.Error))
	}
	for _, t := range r.TTS {
		if t.Skipped {
			fmt.Fprintf(w, "tts   %-10s SKIPPED (%s)\n", t.Provider, t.SkipReason)
			continue
		}
		fmt.Fprintf(w, "tts   %-10s %-28s ok=%-5v total=%5dms bytes=%d ct=%q %s%s\n",
			t.Provider, t.Model, t.OK, t.LatencyMs, t.AudioBytes, t.ContentType, quirkText(t.Quirk), errText(t.Error))
	}
	for _, t := range r.STT {
		if t.Skipped {
			fmt.Fprintf(w, "stt   %-10s SKIPPED (%s)\n", t.Provider, t.SkipReason)
			continue
		}
		fmt.Fprintf(w, "stt   %-10s %-28s ok=%-5v total=%5dms audio=%dms text=%q %s%s\n",
			t.Provider, t.Model, t.OK, t.LatencyMs, t.AudioMs, t.Text, quirkText(t.Quirk), errText(t.Error))
	}
	for _, c := range r.Chunked {
		if c.Skipped {
			fmt.Fprintf(w, "chunk %-10s SKIPPED (%s)\n", c.Provider, c.SkipReason)
			continue
		}
		wer := ""
		if c.WERMerged != nil {
			wer = fmt.Sprintf(" wer=%.3f", *c.WERMerged)
			if c.WERRaw != nil {
				wer += fmt.Sprintf(" (raw concat %.3f)", *c.WERRaw)
			}
		}
		fmt.Fprintf(w, "chunk %-10s %-28s ok=%-5v chunks=%d chunkMs=%d overlapMs=%d firstText=%dms (audio %d + rt %d) totalRT=%dms%s %s%s\n",
			c.Provider, c.Model, c.OK, c.ChunksTested, c.ChunkDurationMs, c.OverlapMs,
			c.FirstTextMs, c.FirstChunkAudioMs, c.FirstChunkRTMs, c.TotalRoundTripMs, wer, quirkText(""), errText(c.Error))
	}
	if lc := r.LongCapture; lc != nil {
		fmt.Fprintf(w, "long capture: %.2fs valid=%v chunks=%d covered=%dms%s%s\n",
			float64(lc.DurationMs)/1000, lc.WAVValid, lc.ChunkCount, lc.SourceCoveredMs, quirkText(lc.ChunkError), errText(lc.Error))
	}
}

func quirkText(q string) string {
	if q == "" {
		return ""
	}
	return "quirk=" + q
}

func errText(e string) string {
	if e == "" {
		return ""
	}
	return " error=" + e
}

func joinOrNone(items []string) string {
	if len(items) == 0 {
		return "(none)"
	}
	return strings.Join(items, ", ")
}
