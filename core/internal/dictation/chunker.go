// Package dictation contains the streaming dictation pipeline that sits between
// microphone capture and batch speech-to-text adapters:
//
//   - Chunker: an energy-based voice activity detector that turns a continuous
//     16 kHz mono PCM16 stream into utterance-sized canonical WAV chunks.
//   - Scheduler: an ordered, bounded-concurrency transcription queue with
//     retries for transient provider errors, overlap word dedupe and prompt
//     chaining.
package dictation

import (
	"encoding/binary"
	"errors"
	"math"
	"sort"

	"github.com/ainote/ainote/core/internal/audio"
)

// ChunkReason explains why a chunk ended.
type ChunkReason string

const (
	// ChunkReasonSilence: the VAD closed the utterance after enough silence.
	ChunkReasonSilence ChunkReason = "silence"
	// ChunkReasonMaxDuration: the chunk hit MaxChunkMs and was cut with overlap.
	ChunkReasonMaxDuration ChunkReason = "max_duration"
	// ChunkReasonFlush: the recorder stopped and the pending utterance was flushed.
	ChunkReasonFlush ChunkReason = "flush"
)

const (
	// FrameMs is the VAD frame duration (20 ms), matching the capture frame size.
	FrameMs = 20
	// FrameBytes is 20 ms of 16 kHz mono PCM16 (320 samples * 2 bytes).
	FrameBytes = audio.SampleRate * FrameMs / 1000 * (audio.BitsPerSample / 8)
)

// Default tuning values. They are tuned for 16 kHz mono PCM16 dictation in
// quiet-to-moderate background noise.
const (
	DefaultPreRollMs     = 200
	DefaultTailPadMs     = 200
	DefaultSilenceMs     = 700
	DefaultMinSpeechMs   = 160
	DefaultMaxChunkMs    = 8000
	DefaultOverlapMs     = 400
	DefaultCalibrationMs = 300
	DefaultSpeechFactor  = 3.0
	DefaultMinSpeechRMS  = 0.015
	DefaultMaxThreshold  = 0.06
	DefaultNoiseFloor    = 0.003
	DefaultNoiseAlpha    = 0.05

	// holdThresholdFactor is how much of the start threshold is required to
	// keep an active utterance going (hysteresis for softer speech tails).
	holdThresholdFactor = 0.6
	minNoiseFloor       = 0.0005
	maxNoiseFloor       = 0.05
)

// ChunkerConfig configures the streaming VAD chunker. Zero (or negative)
// numeric fields take the documented defaults.
type ChunkerConfig struct {
	// PreRollMs of audio before speech onset is kept at the start of a chunk.
	PreRollMs int64 // default 200
	// TailPadMs of audio after the last voiced frame is kept at the end.
	TailPadMs int64 // default 200
	// SilenceMs of silence after speech closes the utterance.
	SilenceMs int64 // default 700
	// MinSpeechMs of voiced audio is required before an utterance is accepted
	// (shorter bursts such as clicks are treated as noise).
	MinSpeechMs int64 // default 160
	// MaxChunkMs is the forced-cut length for a long utterance.
	MaxChunkMs int64 // default 8000
	// OverlapMs is the audio shared with the next chunk after a forced cut.
	OverlapMs int64 // default 400
	// CalibrationMs is the initial window used to estimate the noise floor.
	// Audio during calibration is not classified but is kept in the pre-roll.
	CalibrationMs int64 // default 300
	// SpeechFactor sets the voiced threshold as noiseFloor * SpeechFactor.
	SpeechFactor float64 // default 3.0
	// MinSpeechRMS is the absolute voiced threshold (fraction of full scale).
	MinSpeechRMS float64 // default 0.015
	// MaxThresholdRMS caps the voiced threshold so a loud start during
	// calibration or a noisy room cannot make the detector deaf.
	MaxThresholdRMS float64 // default 0.06
	// NoiseFloor is the initial noise estimate; CalibrationMs replaces it.
	NoiseFloor float64 // default 0.003
	// NoiseAlpha is the EMA weight for unvoiced frames (noise tracking).
	NoiseAlpha float64 // default 0.05
}

// DefaultChunkerConfig returns the default configuration.
func DefaultChunkerConfig() ChunkerConfig {
	return ChunkerConfig{
		PreRollMs:       DefaultPreRollMs,
		TailPadMs:       DefaultTailPadMs,
		SilenceMs:       DefaultSilenceMs,
		MinSpeechMs:     DefaultMinSpeechMs,
		MaxChunkMs:      DefaultMaxChunkMs,
		OverlapMs:       DefaultOverlapMs,
		CalibrationMs:   DefaultCalibrationMs,
		SpeechFactor:    DefaultSpeechFactor,
		MinSpeechRMS:    DefaultMinSpeechRMS,
		MaxThresholdRMS: DefaultMaxThreshold,
		NoiseFloor:      DefaultNoiseFloor,
		NoiseAlpha:      DefaultNoiseAlpha,
	}
}

// Chunk is one utterance slice ready for batch transcription.
type Chunk struct {
	Index         int         `json:"index"`
	StartMs       int64       `json:"startMs"`
	EndMs         int64       `json:"endMs"`
	SpeechStartMs int64       `json:"speechStartMs"`
	SpeechEndMs   int64       `json:"speechEndMs"`
	OverlapMs     int64       `json:"overlapMs,omitempty"`
	Reason        ChunkReason `json:"reason"`
	PCMBytes      int         `json:"pcmBytes"`
	WAVBytes      int         `json:"wavBytes"`
	// PCM is canonical 16 kHz mono PCM16 payload (no WAV header).
	PCM []byte `json:"-"`
	// WAV is the canonical canonical WAV file sent to the STT provider.
	WAV []byte `json:"-"`
}

// chunkerFrames is the resolved, frame-quantized configuration.
type chunkerFrames struct {
	preRollFrames     int64
	tailPadFrames     int64
	silenceFrames     int64
	minSpeechFrames   int64
	maxChunkFrames    int64
	overlapFrames     int64
	calibrationFrames int64
	speechFactor      float64
	minSpeechRMS      float64
	maxThresholdRMS   float64
	noiseFloor        float64
	noiseAlpha        float64
}

type chunkState int

const (
	stateIdle chunkState = iota
	stateCandidate
	stateActive
)

// Chunker converts a stream of PCM16 frames into utterance chunks. It is not
// safe for concurrent use; the capture loop calls Write sequentially.
type Chunker struct {
	cfg chunkerFrames

	calibrating bool
	calibRMS    []float64
	noiseFloor  float64

	state          chunkState
	ring           [][]byte // history frames not part of a chunk yet
	ringCap        int64
	buffered       [][]byte // frames of the current candidate/chunk
	chunkStart     int64    // frame index of buffered[0]
	firstSpeech    int64    // frame index of the first voiced frame of the candidate
	lastSpeech     int64    // frame index of the last voiced frame of chunk/candidate
	voiced         int      // voiced frames counted toward confirmation
	silenceRun     int      // consecutive unvoiced frames
	candidateSumSq float64  // sum of rms^2 for noise adaptation on rejection

	nextFrame    int64
	nextChunkIdx int
	remainder    []byte
}

func msToFrames(ms int64) int64 {
	if ms <= 0 {
		return 0
	}
	f := (ms + FrameMs/2) / FrameMs
	if f < 1 {
		f = 1
	}
	return f
}

func framesToMs(frames int64) int64 { return frames * FrameMs }

func normalizeChunkerConfig(cfg ChunkerConfig) (chunkerFrames, ChunkerConfig, error) {
	d := DefaultChunkerConfig()
	pickI := func(v, def int64) int64 {
		if v <= 0 {
			return def
		}
		return v
	}
	pickF := func(v, def float64) float64 {
		if v <= 0 {
			return def
		}
		return v
	}
	cfg.PreRollMs = pickI(cfg.PreRollMs, d.PreRollMs)
	cfg.TailPadMs = pickI(cfg.TailPadMs, d.TailPadMs)
	cfg.SilenceMs = pickI(cfg.SilenceMs, d.SilenceMs)
	cfg.MinSpeechMs = pickI(cfg.MinSpeechMs, d.MinSpeechMs)
	cfg.MaxChunkMs = pickI(cfg.MaxChunkMs, d.MaxChunkMs)
	cfg.OverlapMs = pickI(cfg.OverlapMs, d.OverlapMs)
	cfg.CalibrationMs = pickI(cfg.CalibrationMs, d.CalibrationMs)
	cfg.SpeechFactor = pickF(cfg.SpeechFactor, d.SpeechFactor)
	cfg.MinSpeechRMS = pickF(cfg.MinSpeechRMS, d.MinSpeechRMS)
	cfg.MaxThresholdRMS = pickF(cfg.MaxThresholdRMS, d.MaxThresholdRMS)
	cfg.NoiseFloor = pickF(cfg.NoiseFloor, d.NoiseFloor)
	cfg.NoiseAlpha = pickF(cfg.NoiseAlpha, d.NoiseAlpha)

	frames := chunkerFrames{
		preRollFrames:     msToFrames(cfg.PreRollMs),
		tailPadFrames:     msToFrames(cfg.TailPadMs),
		silenceFrames:     msToFrames(cfg.SilenceMs),
		minSpeechFrames:   msToFrames(cfg.MinSpeechMs),
		maxChunkFrames:    msToFrames(cfg.MaxChunkMs),
		overlapFrames:     msToFrames(cfg.OverlapMs),
		calibrationFrames: msToFrames(cfg.CalibrationMs),
		speechFactor:      cfg.SpeechFactor,
		minSpeechRMS:      cfg.MinSpeechRMS,
		maxThresholdRMS:   cfg.MaxThresholdRMS,
		noiseFloor:        cfg.NoiseFloor,
		noiseAlpha:        cfg.NoiseAlpha,
	}

	// Round-trip the frame-quantized values so Config() reports what is used.
	cfg.PreRollMs = framesToMs(frames.preRollFrames)
	cfg.TailPadMs = framesToMs(frames.tailPadFrames)
	cfg.SilenceMs = framesToMs(frames.silenceFrames)
	cfg.MinSpeechMs = framesToMs(frames.minSpeechFrames)
	cfg.MaxChunkMs = framesToMs(frames.maxChunkFrames)
	cfg.OverlapMs = framesToMs(frames.overlapFrames)
	cfg.CalibrationMs = framesToMs(frames.calibrationFrames)

	switch {
	case cfg.SpeechFactor < 1.0:
		return frames, cfg, errors.New("chunker: SpeechFactor must be at least 1.0")
	case cfg.NoiseAlpha > 1.0:
		return frames, cfg, errors.New("chunker: NoiseAlpha must be in (0, 1]")
	case cfg.MinSpeechRMS >= cfg.MaxThresholdRMS:
		return frames, cfg, errors.New("chunker: MinSpeechRMS must be below MaxThresholdRMS")
	case cfg.NoiseFloor > cfg.MaxThresholdRMS:
		return frames, cfg, errors.New("chunker: NoiseFloor must not exceed MaxThresholdRMS")
	case frames.silenceFrames < 2:
		return frames, cfg, errors.New("chunker: SilenceMs must be at least 40 ms")
	case frames.overlapFrames >= frames.maxChunkFrames:
		return frames, cfg, errors.New("chunker: OverlapMs must be smaller than MaxChunkMs")
	case frames.minSpeechFrames > frames.maxChunkFrames:
		return frames, cfg, errors.New("chunker: MinSpeechMs must not exceed MaxChunkMs")
	case frames.preRollFrames >= frames.maxChunkFrames:
		return frames, cfg, errors.New("chunker: PreRollMs must be smaller than MaxChunkMs")
	}
	return frames, cfg, nil
}

// NewChunker validates cfg and creates a chunker. A zero ChunkerConfig uses
// the defaults.
func NewChunker(cfg ChunkerConfig) (*Chunker, error) {
	frames, _, err := normalizeChunkerConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &Chunker{
		cfg:         frames,
		calibrating: true,
		noiseFloor:  frames.noiseFloor,
		ringCap:     frames.preRollFrames,
		firstSpeech: -1,
		lastSpeech:  -1,
	}, nil
}

// Config returns the resolved configuration (durations quantized to 20 ms frames).
func (c *Chunker) Config() ChunkerConfig {
	_, cfg, _ := normalizeChunkerConfig(ChunkerConfig{
		PreRollMs:       framesToMs(c.cfg.preRollFrames),
		TailPadMs:       framesToMs(c.cfg.tailPadFrames),
		SilenceMs:       framesToMs(c.cfg.silenceFrames),
		MinSpeechMs:     framesToMs(c.cfg.minSpeechFrames),
		MaxChunkMs:      framesToMs(c.cfg.maxChunkFrames),
		OverlapMs:       framesToMs(c.cfg.overlapFrames),
		CalibrationMs:   framesToMs(c.cfg.calibrationFrames),
		SpeechFactor:    c.cfg.speechFactor,
		MinSpeechRMS:    c.cfg.minSpeechRMS,
		MaxThresholdRMS: c.cfg.maxThresholdRMS,
		NoiseFloor:      c.cfg.noiseFloor,
		NoiseAlpha:      c.cfg.noiseAlpha,
	})
	return cfg
}

// NoiseFloor returns the current background RMS estimate.
func (c *Chunker) NoiseFloor() float64 { return c.noiseFloor }

// Threshold returns the current start-of-speech RMS threshold.
func (c *Chunker) Threshold() float64 { return c.startThreshold() }

func (c *Chunker) startThreshold() float64 {
	t := c.noiseFloor * c.cfg.speechFactor
	if t < c.cfg.minSpeechRMS {
		t = c.cfg.minSpeechRMS
	}
	if t > c.cfg.maxThresholdRMS {
		t = c.cfg.maxThresholdRMS
	}
	return t
}

func (c *Chunker) holdThreshold() float64 { return c.startThreshold() * holdThresholdFactor }

func (c *Chunker) flushMinFrames() int64 {
	m := c.cfg.minSpeechFrames / 2
	if m < 2 {
		m = 2
	}
	if m > c.cfg.minSpeechFrames {
		m = c.cfg.minSpeechFrames
	}
	return m
}

func frameRMS(frame []byte) float64 {
	n := len(frame) / 2
	if n == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < n; i++ {
		v := float64(int16(binary.LittleEndian.Uint16(frame[i*2:]))) / 32768.0
		sum += v * v
	}
	return math.Sqrt(sum / float64(n))
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (c *Chunker) pushRing(frame []byte) {
	c.ring = append(c.ring, frame)
	if extra := int64(len(c.ring)) - c.ringCap; extra > 0 {
		c.ring = append([][]byte(nil), c.ring[extra:]...)
	}
}

func (c *Chunker) resetActive() {
	c.state = stateIdle
	c.buffered = nil
	c.voiced = 0
	c.silenceRun = 0
	c.candidateSumSq = 0
	c.firstSpeech = -1
	c.lastSpeech = -1
}

func (c *Chunker) finishCalibration() {
	sorted := append([]float64(nil), c.calibRMS...)
	sort.Float64s(sorted)
	half := len(sorted) / 2
	if half < 1 {
		half = 1
	}
	var sum float64
	for _, v := range sorted[:half] {
		sum += v
	}
	// The lower half of the calibration window is background: if the user
	// starts talking immediately, the louder frames do not poison the estimate.
	c.noiseFloor = clampFloat(sum/float64(half), minNoiseFloor, maxNoiseFloor)
	c.calibrating = false
	c.calibRMS = nil
}

func (c *Chunker) adaptNoise(rms float64) {
	a := c.cfg.noiseAlpha
	c.noiseFloor = clampFloat(c.noiseFloor*(1-a)+rms*a, minNoiseFloor, maxNoiseFloor)
}

// Write feeds PCM bytes (any length; frames may split across calls) and returns
// any chunks completed by this write.
func (c *Chunker) Write(pcm []byte) []Chunk {
	if len(pcm) == 0 {
		return nil
	}
	c.remainder = append(c.remainder, pcm...)
	var out []Chunk
	for len(c.remainder) >= FrameBytes {
		frame := c.remainder[:FrameBytes]
		if ch, ok := c.processFrame(frame); ok {
			out = append(out, ch)
		}
		c.remainder = c.remainder[FrameBytes:]
	}
	if len(c.remainder) == 0 {
		c.remainder = nil
	} else {
		// Do not pin a large caller buffer for a sub-frame remainder.
		c.remainder = append([]byte(nil), c.remainder...)
	}
	return out
}

func (c *Chunker) processFrame(frame []byte) (Chunk, bool) {
	idx := c.nextFrame
	c.nextFrame++
	rms := frameRMS(frame)
	cp := append([]byte(nil), frame...)

	if c.calibrating {
		c.calibRMS = append(c.calibRMS, rms)
		c.pushRing(cp)
		if int64(len(c.calibRMS)) >= c.cfg.calibrationFrames {
			c.finishCalibration()
		}
		return Chunk{}, false
	}

	switch c.state {
	case stateIdle:
		if rms < c.startThreshold() {
			// A forced cut seeds the ring with the overlap so immediately
			// continuing speech keeps it. Once a silent frame arrives, the seed
			// is no longer a valid overlap: fall back to the normal pre-roll.
			if c.ringCap > c.cfg.preRollFrames {
				c.ringCap = c.cfg.preRollFrames
				if extra := int64(len(c.ring)) - c.ringCap; extra > 0 {
					c.ring = append([][]byte(nil), c.ring[extra:]...)
				}
			}
			c.pushRing(cp)
			c.adaptNoise(rms)
			return Chunk{}, false
		}
		// Speech onset: the chunk starts with the pre-roll currently in the ring.
		c.state = stateCandidate
		c.buffered = append(c.buffered, c.ring...)
		c.ring = nil
		c.chunkStart = idx - int64(len(c.buffered))
		c.buffered = append(c.buffered, cp)
		c.firstSpeech = idx
		c.lastSpeech = idx
		c.voiced = 1
		c.silenceRun = 0
		c.candidateSumSq = rms * rms
		if int64(c.voiced) >= c.cfg.minSpeechFrames {
			c.state = stateActive
		}
		return Chunk{}, false

	case stateCandidate:
		c.buffered = append(c.buffered, cp)
		c.candidateSumSq += rms * rms
		if rms >= c.startThreshold() {
			c.lastSpeech = idx
			c.voiced++
			c.silenceRun = 0
			if int64(c.voiced) >= c.cfg.minSpeechFrames {
				c.state = stateActive
			}
			return Chunk{}, false
		}
		c.silenceRun++
		if c.silenceRun >= int(c.cfg.silenceFrames) || int64(len(c.buffered)) >= c.cfg.maxChunkFrames {
			// Never reached MinSpeechMs (a click, tap, or fragmented noise):
			// reject the candidate and keep its tail as history.
			c.rejectCandidate()
		}
		return Chunk{}, false

	case stateActive:
		c.buffered = append(c.buffered, cp)
		if rms >= c.holdThreshold() {
			c.lastSpeech = idx
			c.silenceRun = 0
			// Only cut for max duration while speech is ongoing. Trailing
			// silence is trimmed by cutSilence instead of inflating a chunk to
			// MaxChunkMs just because silence has not reached SilenceMs yet.
			if int64(len(c.buffered)) >= c.cfg.maxChunkFrames {
				return c.cutForced(), true
			}
		} else {
			c.silenceRun++
			c.adaptNoise(rms)
			if c.silenceRun >= int(c.cfg.silenceFrames) {
				return c.cutSilence(idx), true
			}
		}
	}
	return Chunk{}, false
}

// buildChunk copies buffered[startFrame..endFrame] into a canonical WAV chunk.
func (c *Chunker) buildChunk(startFrame, endFrame int64, reason ChunkReason, overlapFrames int64) Chunk {
	first := startFrame - c.chunkStart
	last := endFrame - c.chunkStart
	pcm := make([]byte, 0, int(last-first+1)*FrameBytes)
	for _, f := range c.buffered[first : last+1] {
		pcm = append(pcm, f...)
	}
	wav := audio.BuildCanonicalWAV(pcm)
	ch := Chunk{
		Index:         c.nextChunkIdx,
		StartMs:       framesToMs(startFrame),
		EndMs:         framesToMs(endFrame + 1),
		SpeechStartMs: framesToMs(c.firstSpeech),
		SpeechEndMs:   framesToMs(c.lastSpeech + 1),
		OverlapMs:     framesToMs(overlapFrames),
		Reason:        reason,
		PCMBytes:      len(pcm),
		WAVBytes:      len(wav),
		PCM:           pcm,
		WAV:           wav,
	}
	c.nextChunkIdx++
	return ch
}

// cutSilence ends the active chunk after trailing silence. Frames after
// lastSpeech+TailPad are not part of the chunk and become history for the next
// pre-roll, so the next chunk's timestamp starts where this one ended.
func (c *Chunker) cutSilence(idx int64) Chunk {
	endFrame := c.lastSpeech + c.cfg.tailPadFrames
	if endFrame > idx {
		endFrame = idx
	}
	ch := c.buildChunk(c.chunkStart, endFrame, ChunkReasonSilence, 0)

	leftoverStart := int(endFrame - c.chunkStart + 1)
	var leftover [][]byte
	if leftoverStart < len(c.buffered) {
		leftover = c.buffered[leftoverStart:]
	}
	c.buffered = nil
	c.ringCap = c.cfg.preRollFrames
	c.ring = nil
	for _, f := range leftover {
		c.pushRing(f)
	}
	c.resetActive()
	return ch
}

// cutForced ends the active chunk at MaxChunkMs and seeds the next chunk's
// history with the last OverlapMs of audio so a cut mid-word is still heard by
// the next request (the scheduler dedupes the repeated words).
func (c *Chunker) cutForced() Chunk {
	endFrame := c.chunkStart + int64(len(c.buffered)) - 1
	overlap := c.cfg.overlapFrames
	if overlap > int64(len(c.buffered)) {
		overlap = int64(len(c.buffered))
	}
	ch := c.buildChunk(c.chunkStart, endFrame, ChunkReasonMaxDuration, overlap)

	seed := c.buffered[int64(len(c.buffered))-overlap:]
	c.buffered = nil
	c.ringCap = overlap
	c.ring = nil
	for _, f := range seed {
		c.pushRing(f)
	}
	c.resetActive()
	return ch
}

// rejectCandidate discards an unconfirmed utterance as noise. Its tail is kept
// as history and the noise floor is nudged upward (bounded) toward it so
// repeated clicks do not keep opening candidates.
func (c *Chunker) rejectCandidate() {
	if n := int64(len(c.buffered)); n > 0 {
		meanRMS := math.Sqrt(c.candidateSumSq / float64(n))
		target := math.Min(meanRMS, c.noiseFloor*1.5)
		c.noiseFloor = clampFloat(c.noiseFloor*0.75+target*0.25, minNoiseFloor, maxNoiseFloor)
	}
	keep := c.cfg.preRollFrames
	if n := int64(len(c.buffered)); keep > n {
		keep = n
	}
	var tail [][]byte
	if keep > 0 {
		tail = c.buffered[int64(len(c.buffered))-keep:]
	}
	c.buffered = nil
	c.ringCap = c.cfg.preRollFrames
	c.ring = nil
	for _, f := range tail {
		c.pushRing(f)
	}
	c.resetActive()
}

// Flush ends the stream: any confirmed or nearly-confirmed utterance still
// pending is emitted as a ChunkReasonFlush chunk (trailing silence is trimmed
// to TailPadMs). It returns nil when there is nothing worth transcribing.
func (c *Chunker) Flush() []Chunk {
	c.remainder = nil
	c.ring = nil
	if len(c.buffered) == 0 {
		c.resetActive()
		return nil
	}
	minVoiced := c.cfg.minSpeechFrames
	if c.state == stateCandidate {
		minVoiced = c.flushMinFrames()
	}
	if int64(c.voiced) < minVoiced || c.lastSpeech < 0 {
		c.resetActive()
		return nil
	}
	idx := c.chunkStart + int64(len(c.buffered)) - 1
	endFrame := c.lastSpeech + c.cfg.tailPadFrames
	if endFrame > idx {
		endFrame = idx
	}
	ch := c.buildChunk(c.chunkStart, endFrame, ChunkReasonFlush, 0)
	c.buffered = nil
	c.ringCap = c.cfg.preRollFrames
	c.resetActive()
	return []Chunk{ch}
}
