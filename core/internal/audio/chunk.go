package audio

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// ChunkOptions controls SplitWAV.
type ChunkOptions struct {
	ChunkDuration time.Duration // target duration of each chunk (planned: 4-8 s)
	Overlap       time.Duration // shared audio between consecutive chunks (planned: 400 ms)
	OutDir        string
	Prefix        string // file name prefix; defaults to the source file's base name
}

// Chunk describes one WAV chunk written by SplitWAV.
type Chunk struct {
	Index             int    `json:"index"`
	Path              string `json:"path"`
	StartMs           int64  `json:"startMs"`
	EndMs             int64  `json:"endMs"`
	DurationMs        int64  `json:"durationMs"`
	DataBytes         int64  `json:"dataBytes"`
	OverlapWithPrevMs int64  `json:"overlapWithPrevMs,omitempty"`
	WAVValid          bool   `json:"wavValid"`
}

type chunkWindow struct {
	start int64 // first frame (inclusive)
	end   int64 // last frame (exclusive)
}

const tailMergeThreshold = 250 * time.Millisecond

func durationToFrames(d time.Duration) int64 {
	return (int64(d)*int64(SampleRate) + int64(time.Second)/2) / int64(time.Second)
}

// SplitWAV splits a canonical 16 kHz mono PCM16 WAV into fixed-duration chunks
// with an optional overlap. Every chunk is written with a correct 44-byte WAV
// header and validated before SplitWAV returns. A trailing fragment shorter
// than 250 ms is folded into the previous chunk.
func SplitWAV(srcPath string, opts ChunkOptions) ([]Chunk, error) {
	if _, err := ValidateWAV(srcPath); err != nil {
		return nil, fmt.Errorf("source WAV: %w", err)
	}
	if opts.ChunkDuration < 250*time.Millisecond || opts.ChunkDuration > 60*time.Second {
		return nil, errors.New("chunk duration must be between 250 ms and 60 s")
	}
	if opts.Overlap < 0 || opts.Overlap >= opts.ChunkDuration {
		return nil, errors.New("overlap must be non-negative and smaller than the chunk duration")
	}
	if opts.Overlap > 2*time.Second {
		return nil, errors.New("overlap must not exceed 2 s")
	}
	if strings.TrimSpace(opts.OutDir) == "" {
		return nil, errors.New("output directory is required")
	}

	chunkFrames := durationToFrames(opts.ChunkDuration)
	overlapFrames := durationToFrames(opts.Overlap)
	strideFrames := chunkFrames - overlapFrames
	if chunkFrames <= 0 || strideFrames <= 0 {
		return nil, errors.New("overlap leaves no forward progress")
	}

	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, err
	}
	pcm := raw[44:]
	totalFrames := int64(len(pcm) / 2)
	if totalFrames == 0 {
		return nil, errors.New("source WAV has no audio frames")
	}

	var windows []chunkWindow
	for start := int64(0); start < totalFrames; start += strideFrames {
		end := start + chunkFrames
		if end >= totalFrames {
			windows = append(windows, chunkWindow{start: start, end: totalFrames})
			break
		}
		windows = append(windows, chunkWindow{start: start, end: end})
	}
	tailThreshold := durationToFrames(tailMergeThreshold)
	if len(windows) > 1 {
		last := windows[len(windows)-1]
		if last.end-last.start < tailThreshold {
			windows = windows[:len(windows)-1]
			windows[len(windows)-1].end = totalFrames
		}
	}

	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return nil, fmt.Errorf("create chunk dir: %w", err)
	}
	prefix := strings.TrimSpace(opts.Prefix)
	if prefix == "" {
		prefix = strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath))
	}
	prefix = filepath.Base(prefix)
	if prefix == "" || prefix == "." || prefix == string(filepath.Separator) {
		prefix = "chunk"
	}

	chunks := make([]Chunk, 0, len(windows))
	var prevEnd int64
	for i, w := range windows {
		data := pcm[w.start*2 : w.end*2]
		path := filepath.Join(opts.OutDir, fmt.Sprintf("%s-chunk-%02d.wav", prefix, i+1))
		if err := writeWAVFile(path, data); err != nil {
			return nil, fmt.Errorf("write chunk %d: %w", i+1, err)
		}
		verified, err := ValidateWAV(path)
		if err != nil {
			return nil, fmt.Errorf("chunk %d failed validation: %w", i+1, err)
		}
		if verified != int64(len(data)) {
			return nil, fmt.Errorf("chunk %d size mismatch: header %d, payload %d", i+1, verified, len(data))
		}
		c := Chunk{
			Index:      i,
			Path:       path,
			StartMs:    w.start * 1000 / int64(SampleRate),
			EndMs:      w.end * 1000 / int64(SampleRate),
			DurationMs: (w.end - w.start) * 1000 / int64(SampleRate),
			DataBytes:  int64(len(data)),
			WAVValid:   true,
		}
		if i > 0 && prevEnd > w.start {
			c.OverlapWithPrevMs = (prevEnd - w.start) * 1000 / int64(SampleRate)
		}
		prevEnd = w.end
		chunks = append(chunks, c)
	}
	return chunks, nil
}

func writeWAVFile(path string, pcm []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := writeWAVHeader(f, int64(len(pcm))); err != nil {
		_ = f.Close()
		return err
	}
	// WriteAt inside writeWAVHeader leaves the write offset at 0; move past the
	// header before writing PCM so it does not overwrite the RIFF header.
	if _, err := f.Seek(44, io.SeekStart); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(pcm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

type wordToken struct {
	raw  string
	norm string
}

func tokenizeWords(s string) []wordToken {
	fields := strings.Fields(s)
	out := make([]wordToken, 0, len(fields))
	for _, f := range fields {
		out = append(out, wordToken{raw: f, norm: normalizeWord(f)})
	}
	return out
}

func normalizeWord(w string) string {
	w = strings.ToLower(strings.TrimSpace(w))
	return strings.TrimFunc(w, func(r rune) bool {
		return unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.IsSpace(r)
	})
}

// MergeOverlap joins the transcript of one chunk with the next chunk's
// transcript, dropping words repeated at the boundary because of the audio
// overlap (forced cuts share 400 ms). Matching ignores case and surrounding
// punctuation and looks for the longest suffix/prefix word run (up to 12
// words). This is the Phase 0 prototype for the Phase 1A overlap dedupe.
func MergeOverlap(prev, next string) string {
	prev = strings.TrimSpace(prev)
	next = strings.TrimSpace(next)
	if prev == "" {
		return next
	}
	if next == "" {
		return prev
	}
	pt := tokenizeWords(prev)
	nt := tokenizeWords(next)
	maxK := len(pt)
	if len(nt) < maxK {
		maxK = len(nt)
	}
	if maxK > 12 {
		maxK = 12
	}
	overlap := 0
	for cand := maxK; cand >= 1; cand-- {
		match := true
		for i := 0; i < cand; i++ {
			a := pt[len(pt)-cand+i].norm
			b := nt[i].norm
			if a == "" || a != b {
				match = false
				break
			}
		}
		if match {
			overlap = cand
			break
		}
	}
	if overlap == 0 {
		return prev + " " + next
	}
	if overlap >= len(nt) {
		return prev
	}
	rest := make([]string, 0, len(nt)-overlap)
	for _, t := range nt[overlap:] {
		rest = append(rest, t.raw)
	}
	return prev + " " + strings.Join(rest, " ")
}

// MergeOverlaps folds chunk transcripts in order with MergeOverlap.
func MergeOverlaps(texts []string) string {
	out := ""
	for _, t := range texts {
		out = MergeOverlap(out, t)
	}
	return out
}
