package dictation

import (
	"encoding/binary"
	"math"
	"reflect"
	"testing"

	"github.com/ainote/ainote/core/internal/audio"
)

const bytesPerMs = audio.BytesPerSec / 1000

// tonePCM builds 16 kHz mono PCM16 audio at the given RMS level. A 220 Hz sine
// wave has a well-defined frame RMS, which keeps VAD tests deterministic.
func tonePCM(ms int64, rms float64) []byte {
	n := int(ms) * audio.SampleRate / 1000
	pcm := make([]byte, n*2)
	amp := rms * math.Sqrt2 * 32767.0
	if amp > 32767 {
		amp = 32767
	}
	for i := 0; i < n; i++ {
		v := amp * math.Sin(2*math.Pi*220*float64(i)/float64(audio.SampleRate))
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(int16(math.Round(v))))
	}
	return pcm
}

func silencePCM(ms int64) []byte {
	return make([]byte, int(ms)*bytesPerMs)
}

func feed(c *Chunker, pcm []byte, step int) []Chunk {
	var out []Chunk
	if step <= 0 {
		return append(out, c.Write(pcm)...)
	}
	for off := 0; off < len(pcm); off += step {
		end := off + step
		if end > len(pcm) {
			end = len(pcm)
		}
		out = append(out, c.Write(pcm[off:end])...)
	}
	return out
}

func mustChunker(t *testing.T, cfg ChunkerConfig) *Chunker {
	t.Helper()
	c, err := NewChunker(cfg)
	if err != nil {
		t.Fatalf("NewChunker: %v", err)
	}
	return c
}

func decodeChunk(t *testing.T, ch Chunk) ([]byte, audio.PCMInfo) {
	t.Helper()
	pcm, info, err := audio.DecodePCM16WAV(ch.WAV)
	if err != nil {
		t.Fatalf("chunk %d WAV invalid: %v", ch.Index, err)
	}
	if info.SampleRate != audio.SampleRate || info.Channels != 1 || info.BitsPerSample != 16 {
		t.Fatalf("chunk %d format = %+v", ch.Index, info)
	}
	if len(pcm) != ch.PCMBytes || len(ch.WAV) != ch.WAVBytes || len(pcm) != len(ch.PCM) {
		t.Fatalf("chunk %d sizes: pcm=%d wav=%d fields=%d/%d", ch.Index, len(pcm), len(ch.WAV), ch.PCMBytes, ch.WAVBytes)
	}
	if !reflect.DeepEqual(pcm, ch.PCM) {
		t.Fatalf("chunk %d WAV payload differs from PCM", ch.Index)
	}
	return pcm, info
}

func TestChunkerDefaultsAndConfigQuantization(t *testing.T) {
	c := mustChunker(t, ChunkerConfig{})
	if got, want := c.Config(), DefaultChunkerConfig(); got != want {
		t.Fatalf("default Config = %+v, want %+v", got, want)
	}

	c = mustChunker(t, ChunkerConfig{
		PreRollMs: 211, TailPadMs: 150, SilenceMs: 690, MinSpeechMs: 150,
		MaxChunkMs: 4010, OverlapMs: 415, CalibrationMs: 290,
		SpeechFactor: 2.5, MinSpeechRMS: 0.02, MaxThresholdRMS: 0.08,
		NoiseFloor: 0.005, NoiseAlpha: 0.1,
	})
	cfg := c.Config()
	if cfg.PreRollMs != 220 || cfg.TailPadMs != 160 || cfg.SilenceMs != 700 || cfg.MinSpeechMs != 160 ||
		cfg.MaxChunkMs != 4020 || cfg.OverlapMs != 420 || cfg.CalibrationMs != 300 {
		t.Fatalf("quantized durations = %+v", cfg)
	}
	if cfg.SpeechFactor != 2.5 || cfg.MinSpeechRMS != 0.02 || cfg.MaxThresholdRMS != 0.08 || cfg.NoiseFloor != 0.005 || cfg.NoiseAlpha != 0.1 {
		t.Fatalf("non-duration config mutated: %+v", cfg)
	}
	if c.Threshold() < cfg.MinSpeechRMS || c.Threshold() > cfg.MaxThresholdRMS {
		t.Fatalf("threshold %v outside [%v, %v]", c.Threshold(), cfg.MinSpeechRMS, cfg.MaxThresholdRMS)
	}
}

func TestChunkerRejectsInvalidConfig(t *testing.T) {
	cases := map[string]ChunkerConfig{
		"speech factor too low": {SpeechFactor: 0.5},
		"noise alpha too high":  {NoiseAlpha: 1.5},
		"min rms >= max":        {MinSpeechRMS: 0.06, MaxThresholdRMS: 0.06},
		"noise floor too high":  {NoiseFloor: 0.07, MaxThresholdRMS: 0.06},
		"silence too short":     {SilenceMs: 20},
		"overlap >= max":        {OverlapMs: 8000, MaxChunkMs: 8000},
		"min speech > max":      {MinSpeechMs: 8020, MaxChunkMs: 8000},
		"pre-roll >= max":       {PreRollMs: 8000, MaxChunkMs: 8000},
	}
	for name, cfg := range cases {
		if c, err := NewChunker(cfg); err == nil || c != nil {
			t.Errorf("%s: expected error, got chunker=%v err=%v", name, c, err)
		}
	}
}

func TestChunkerCalibratesNoiseFloor(t *testing.T) {
	c := mustChunker(t, ChunkerConfig{})
	if got := c.NoiseFloor(); got != DefaultNoiseFloor {
		t.Fatalf("initial noise floor = %v, want %v", got, DefaultNoiseFloor)
	}

	// 300 ms of background noise at RMS 0.01 during calibration.
	if chunks := c.Write(tonePCM(300, 0.01)); len(chunks) != 0 {
		t.Fatalf("calibration emitted %d chunks", len(chunks))
	}
	if got := c.NoiseFloor(); math.Abs(got-0.01) > 0.002 {
		t.Fatalf("calibrated noise floor = %v, want ~0.01", got)
	}
	// Threshold = noiseFloor * 3, clamped to [0.015, 0.06].
	if got := c.Threshold(); math.Abs(got-0.03) > 0.004 {
		t.Fatalf("threshold = %v, want ~0.03", got)
	}

	// Speech at RMS 0.02 is below the 0.03 threshold and must not trigger.
	if chunks := feed(c, tonePCM(200, 0.02), FrameBytes); len(chunks) != 0 {
		t.Fatalf("sub-threshold audio emitted %d chunks", len(chunks))
	}
	// Sustained 0.1 RMS speech triggers and eventually closes.
	if chunks := feed(c, tonePCM(400, 0.1), FrameBytes); len(chunks) != 0 {
		t.Fatalf("speech should stay open without trailing silence, got %d chunks", len(chunks))
	}
	var got []Chunk
	got = append(got, feed(c, silencePCM(900), FrameBytes)...)
	got = append(got, c.Flush()...)
	if len(got) != 1 || got[0].Reason != ChunkReasonSilence {
		t.Fatalf("expected one silence-closed chunk, got %+v", got)
	}
}

func TestChunkerCalibrationIgnoresSpeechStartingImmediately(t *testing.T) {
	c := mustChunker(t, ChunkerConfig{})
	c.Write(tonePCM(180, 0.001)) // 9 quiet frames
	c.Write(tonePCM(120, 0.25))  // 6 loud frames inside the calibration window
	if got := c.NoiseFloor(); got > 0.01 {
		t.Fatalf("noise floor poisoned by loud frames: %v", got)
	}
	if got := c.Threshold(); got > 0.02 {
		t.Fatalf("threshold poisoned by loud frames: %v", got)
	}
	// The loud speech continues and must be detected right away.
	feed(c, tonePCM(400, 0.25), FrameBytes)
	chunks := feed(c, silencePCM(900), FrameBytes)
	if len(chunks) != 1 {
		t.Fatalf("expected speech continuing from calibration to be detected, got %d chunks", len(chunks))
	}
	if chunks[0].SpeechStartMs != 300 {
		t.Fatalf("SpeechStartMs = %d, want 300", chunks[0].SpeechStartMs)
	}
}

func TestChunkerDetectsUtterancesWithPreRollAndTailPad(t *testing.T) {
	c := mustChunker(t, ChunkerConfig{})

	var got []Chunk
	got = append(got, feed(c, silencePCM(300), FrameBytes)...) // calibration
	got = append(got, feed(c, silencePCM(200), FrameBytes)...)
	got = append(got, feed(c, tonePCM(500, 0.15), FrameBytes)...)
	if len(got) != 0 {
		t.Fatalf("utterance closed without trailing silence: %d chunks", len(got))
	}

	// The chunk closes 700 ms into the trailing silence; feeding the silence in
	// one block must also work and must not emit the chunk twice.
	got = append(got, feed(c, silencePCM(900), FrameBytes)...)
	if len(got) != 1 {
		t.Fatalf("got %d chunks, want 1", len(got))
	}
	ch := got[0]
	if ch.Index != 0 || ch.Reason != ChunkReasonSilence {
		t.Fatalf("chunk header = index %d reason %q", ch.Index, ch.Reason)
	}
	// 300ms calibration + 200ms silence = speech starts at 500ms; 500ms speech
	// ends at 1000ms. Pre-roll 200ms -> start 300ms; tail pad 200ms -> end 1200ms.
	if ch.StartMs != 300 || ch.SpeechStartMs != 500 || ch.SpeechEndMs != 1000 || ch.EndMs != 1200 {
		t.Fatalf("timestamps = start %d speech %d..%d end %d, want 300/500..1000/1200",
			ch.StartMs, ch.SpeechStartMs, ch.SpeechEndMs, ch.EndMs)
	}
	if ch.PCMBytes != 900*bytesPerMs || ch.WAVBytes != 44+900*bytesPerMs || ch.OverlapMs != 0 {
		t.Fatalf("sizes = pcm %d wav %d overlap %d", ch.PCMBytes, ch.WAVBytes, ch.OverlapMs)
	}
	pcm, info := decodeChunk(t, ch)
	if info.DurationMs != 900 || info.DataBytes != ch.PCMBytes {
		t.Fatalf("decoded info = %+v", info)
	}
	// Pre-roll (first 200ms) and tail pad (last 200ms) are silence; the speech
	// region carries the tone at ~0.15 RMS.
	if r := frameRMS(pcm[0 : 200*bytesPerMs]); r > 0.002 {
		t.Fatalf("pre-roll RMS = %v, want silence", r)
	}
	if r := frameRMS(pcm[200*bytesPerMs : 700*bytesPerMs]); math.Abs(r-0.15) > 0.01 {
		t.Fatalf("speech RMS = %v, want ~0.15", r)
	}
	if r := frameRMS(pcm[700*bytesPerMs:]); r > 0.002 {
		t.Fatalf("tail pad RMS = %v, want silence", r)
	}
	if extra := c.Flush(); len(extra) != 0 {
		t.Fatalf("Flush after silence cut returned %d chunks", len(extra))
	}

	// Second utterance: leftover silence beyond the tail pad becomes pre-roll.
	got = append(got, feed(c, silencePCM(300), FrameBytes)...)
	got = append(got, feed(c, tonePCM(300, 0.15), FrameBytes)...)
	got = append(got, feed(c, silencePCM(900), FrameBytes)...)
	if len(got) != 2 {
		t.Fatalf("got %d chunks after second utterance, want 2", len(got))
	}
	second := got[1]
	if second.Index != 1 || second.Reason != ChunkReasonSilence {
		t.Fatalf("second chunk header = index %d reason %q", second.Index, second.Reason)
	}
	// Timeline: frames 0..14 calibration (0..300ms), 15..24 silence (300..500ms),
	// 25..49 speech (500..1000ms), 50..94 silence (1000..1900ms). The first cut
	// happens at frame 74, leaving history frames 60..84 once the remaining
	// trailing silence is consumed. Then 300ms more silence (frames 95..109)
	// and speech at frames 110..124 (2200..2500ms): pre-roll starts at frame 100
	// (2000ms), and the 200ms tail pad ends the chunk at 2700ms.
	if second.StartMs != 2000 || second.SpeechStartMs != 2200 || second.SpeechEndMs != 2500 || second.EndMs != 2700 {
		t.Fatalf("second timestamps = start %d speech %d..%d end %d, want 2000/2200..2500/2700",
			second.StartMs, second.SpeechStartMs, second.SpeechEndMs, second.EndMs)
	}
	if second.PCMBytes != 700*bytesPerMs {
		t.Fatalf("second PCMBytes = %d, want %d", second.PCMBytes, 700*bytesPerMs)
	}
	if _, _ = decodeChunk(t, second); second.WAVBytes != 44+second.PCMBytes {
		t.Fatalf("second WAVBytes = %d", second.WAVBytes)
	}
}

func TestChunkerRejectsShortBursts(t *testing.T) {
	c := mustChunker(t, ChunkerConfig{})
	feed(c, silencePCM(300), FrameBytes) // calibration
	// 100ms burst (< 160ms MinSpeechMs) followed by enough silence to reject it.
	feed(c, tonePCM(100, 0.2), FrameBytes)
	if chunks := feed(c, silencePCM(900), FrameBytes); len(chunks) != 0 {
		t.Fatalf("short burst produced %d chunks", len(chunks))
	}
	if extra := c.Flush(); len(extra) != 0 {
		t.Fatalf("Flush after rejected burst returned %d chunks", len(extra))
	}

	// Rejection does not consume a chunk index: the next real utterance is 0.
	feed(c, tonePCM(300, 0.2), FrameBytes)
	chunks := feed(c, silencePCM(900), FrameBytes)
	if len(chunks) != 1 || chunks[0].Index != 0 {
		t.Fatalf("chunks after rejected burst = %+v", chunks)
	}
}

func TestChunkerForcedCutWithOverlap(t *testing.T) {
	c := mustChunker(t, ChunkerConfig{MaxChunkMs: 1000, OverlapMs: 400, SilenceMs: 700})
	var got []Chunk
	got = append(got, feed(c, silencePCM(300), FrameBytes)...)     // calibration
	got = append(got, feed(c, tonePCM(2600, 0.15), FrameBytes)...) // 130 frames, unbroken speech
	got = append(got, feed(c, silencePCM(900), FrameBytes)...)
	got = append(got, c.Flush()...)

	// Speech frames 15..144. Chunk starts at frames 5, 35, 65, 95 (30 frames =
	// 600ms stride = 1000ms max chunk - 400ms overlap).
	if len(got) != 4 {
		t.Fatalf("got %d chunks, want 4: %+v", len(got), chunkSummaries(got))
	}
	wantStarts := []int64{100, 700, 1300, 1900}
	wantEnds := []int64{1100, 1700, 2300, 2900}
	for i, ch := range got {
		if ch.Index != i || ch.Reason != ChunkReasonMaxDuration {
			t.Fatalf("chunk %d: index=%d reason=%q", i, ch.Index, ch.Reason)
		}
		if ch.StartMs != wantStarts[i] || ch.EndMs != wantEnds[i] {
			t.Fatalf("chunk %d range = %d..%d, want %d..%d", i, ch.StartMs, ch.EndMs, wantStarts[i], wantEnds[i])
		}
		if ch.OverlapMs != 400 || ch.PCMBytes != 1000*bytesPerMs || ch.WAVBytes != 44+ch.PCMBytes {
			t.Fatalf("chunk %d overlap/sizes = %d/%d/%d", i, ch.OverlapMs, ch.PCMBytes, ch.WAVBytes)
		}
		if ch.SpeechStartMs < ch.StartMs || ch.SpeechStartMs > ch.EndMs || ch.SpeechEndMs != ch.EndMs {
			t.Fatalf("chunk %d speech range = %d..%d outside chunk %d..%d", i, ch.SpeechStartMs, ch.SpeechEndMs, ch.StartMs, ch.EndMs)
		}
		pcm, _ := decodeChunk(t, ch)
		speechFrom := (ch.SpeechStartMs - ch.StartMs) * bytesPerMs
		speechTo := (ch.SpeechEndMs - ch.StartMs) * bytesPerMs
		if r := frameRMS(pcm[speechFrom:speechTo]); math.Abs(r-0.15) > 0.01 {
			t.Fatalf("chunk %d speech RMS = %v, want ~0.15", i, r)
		}
	}
	for i := 1; i < len(got); i++ {
		if overlap := got[i-1].EndMs - got[i].StartMs; overlap != 400 {
			t.Fatalf("chunks %d/%d overlap = %d ms, want 400", i-1, i, overlap)
		}
	}
	// The next chunk reuses the last 400ms (20 frames) of the previous chunk.
	a := got[1].PCM[:400*bytesPerMs]
	b := got[0].PCM[600*bytesPerMs:]
	if !reflect.DeepEqual(a, b) {
		t.Fatal("overlap payload of chunk 1 does not match tail of chunk 0")
	}
}

func TestChunkerFlushPendsAndTrims(t *testing.T) {
	t.Run("active utterance", func(t *testing.T) {
		c := mustChunker(t, ChunkerConfig{})
		feed(c, silencePCM(300), FrameBytes)
		feed(c, tonePCM(500, 0.15), FrameBytes)
		got := c.Flush()
		if len(got) != 1 {
			t.Fatalf("Flush returned %d chunks, want 1", len(got))
		}
		ch := got[0]
		if ch.Index != 0 || ch.Reason != ChunkReasonFlush {
			t.Fatalf("chunk = index %d reason %q", ch.Index, ch.Reason)
		}
		// Speech 300..800ms with pre-roll 200ms: chunk 100..800ms.
		if ch.StartMs != 100 || ch.SpeechStartMs != 300 || ch.SpeechEndMs != 800 || ch.EndMs != 800 {
			t.Fatalf("timestamps = %d/%d..%d/%d", ch.StartMs, ch.SpeechStartMs, ch.SpeechEndMs, ch.EndMs)
		}
		if ch.PCMBytes != 700*bytesPerMs {
			t.Fatalf("PCMBytes = %d, want %d", ch.PCMBytes, 700*bytesPerMs)
		}
		decodeChunk(t, ch)
		if again := c.Flush(); len(again) != 0 {
			t.Fatalf("second Flush returned %d chunks", len(again))
		}
	})

	t.Run("candidate above half min speech", func(t *testing.T) {
		c := mustChunker(t, ChunkerConfig{})
		feed(c, silencePCM(300), FrameBytes)
		feed(c, tonePCM(100, 0.15), FrameBytes) // 5 frames; min is 8, flush min is 4
		got := c.Flush()
		if len(got) != 1 || got[0].Reason != ChunkReasonFlush {
			t.Fatalf("Flush returned %+v", chunkSummaries(got))
		}
		if got[0].SpeechStartMs != 300 || got[0].SpeechEndMs != 400 || got[0].EndMs != 400 {
			t.Fatalf("candidate timestamps = %+v", got[0])
		}
		decodeChunk(t, got[0])
	})

	t.Run("candidate too short", func(t *testing.T) {
		c := mustChunker(t, ChunkerConfig{})
		feed(c, silencePCM(300), FrameBytes)
		feed(c, tonePCM(60, 0.15), FrameBytes) // 3 frames < flush min 4
		if got := c.Flush(); len(got) != 0 {
			t.Fatalf("short candidate Flush returned %d chunks", len(got))
		}
	})

	t.Run("silence only", func(t *testing.T) {
		c := mustChunker(t, ChunkerConfig{})
		feed(c, silencePCM(300), FrameBytes)
		feed(c, silencePCM(1000), FrameBytes)
		if got := c.Flush(); len(got) != 0 {
			t.Fatalf("silence-only Flush returned %d chunks", len(got))
		}
	})

	t.Run("flush trims trailing silence to tail pad", func(t *testing.T) {
		c := mustChunker(t, ChunkerConfig{})
		feed(c, silencePCM(300), FrameBytes)
		feed(c, tonePCM(400, 0.15), FrameBytes)
		feed(c, silencePCM(100), FrameBytes) // less than the 700ms silence threshold
		got := c.Flush()
		if len(got) != 1 {
			t.Fatalf("Flush returned %d chunks, want 1", len(got))
		}
		// Speech 300..700ms + 100ms silence available; tail pad 200ms is capped
		// at the end of the stream (800ms).
		if got[0].EndMs != 800 || got[0].SpeechEndMs != 700 {
			t.Fatalf("flush timestamps = end %d speechEnd %d, want 800/700", got[0].EndMs, got[0].SpeechEndMs)
		}
	})
}

func TestChunkerHandlesArbitraryWriteBoundaries(t *testing.T) {
	audioBytes := append(append(silencePCM(300), tonePCM(500, 0.15)...), silencePCM(900)...)

	aligned := mustChunker(t, ChunkerConfig{})
	want := append(feed(aligned, audioBytes, FrameBytes), aligned.Flush()...)

	for _, step := range []int{1, 7, 137, 319, 321, 1000, len(audioBytes)} {
		c := mustChunker(t, ChunkerConfig{})
		got := append(feed(c, audioBytes, step), c.Flush()...)
		if len(got) != len(want) {
			t.Fatalf("step %d: got %d chunks, want %d", step, len(got), len(want))
		}
		for i := range want {
			if !reflect.DeepEqual(got[i], want[i]) {
				t.Fatalf("step %d: chunk %d differs: got %+v, want %+v", step, i, got[i], want[i])
			}
		}
	}

	// Empty writes and sub-frame remainders are harmless.
	c := mustChunker(t, ChunkerConfig{})
	if got := c.Write(nil); len(got) != 0 {
		t.Fatalf("nil write returned %d chunks", len(got))
	}
	if got := c.Write(make([]byte, FrameBytes-1)); len(got) != 0 {
		t.Fatalf("sub-frame write returned %d chunks", len(got))
	}
}

func TestChunkerConfigReportsDefaults(t *testing.T) {
	cfg := DefaultChunkerConfig()
	if cfg.PreRollMs != 200 || cfg.TailPadMs != 200 || cfg.SilenceMs != 700 || cfg.MinSpeechMs != 160 ||
		cfg.MaxChunkMs != 8000 || cfg.OverlapMs != 400 || cfg.CalibrationMs != 300 {
		t.Fatalf("default durations = %+v", cfg)
	}
	if FrameBytes != 640 || FrameMs != 20 {
		t.Fatalf("frame constants: bytes=%d ms=%d", FrameBytes, FrameMs)
	}
}

type chunkSummary struct {
	Index  int         `json:"index"`
	Start  int64       `json:"start"`
	End    int64       `json:"end"`
	Reason ChunkReason `json:"reason"`
}

func chunkSummaries(chunks []Chunk) []chunkSummary {
	out := make([]chunkSummary, len(chunks))
	for i, ch := range chunks {
		out[i] = chunkSummary{Index: ch.Index, Start: ch.StartMs, End: ch.EndMs, Reason: ch.Reason}
	}
	return out
}
