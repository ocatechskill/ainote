package audio

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTestWAV(t *testing.T, dir string, frames int) string {
	t.Helper()
	path := filepath.Join(dir, "source.wav")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create source wav: %v", err)
	}
	defer f.Close()
	if err := writeWAVHeader(f, int64(frames*2)); err != nil {
		t.Fatalf("write header: %v", err)
	}
	pcm := make([]byte, frames*2)
	for i := 0; i < frames; i++ {
		// A frame-index ramp makes every sample position identifiable.
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(i&0x7fff))
	}
	if _, err := f.WriteAt(pcm, 44); err != nil {
		t.Fatalf("write pcm: %v", err)
	}
	return path
}

func readChunkPCM(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read chunk: %v", err)
	}
	return raw[44:]
}

func TestSplitWAVChunksWithOverlap(t *testing.T) {
	dir := t.TempDir()
	// 10 s at 16 kHz = 160000 frames.
	src := writeTestWAV(t, dir, SampleRate*10)
	outDir := filepath.Join(dir, "chunks")

	chunks, err := SplitWAV(src, ChunkOptions{
		ChunkDuration: 4 * time.Second,
		Overlap:       400 * time.Millisecond,
		OutDir:        outDir,
		Prefix:        "demo",
	})
	if err != nil {
		t.Fatalf("SplitWAV: %v", err)
	}
	if len(chunks) != 3 {
		t.Fatalf("expected 3 chunks, got %d: %+v", len(chunks), chunks)
	}
	want := []struct {
		index               int
		startMs, endMs, dur int64
		overlapMs           int64
	}{
		{0, 0, 4000, 4000, 0},
		{1, 3600, 7600, 4000, 400},
		{2, 7200, 10000, 2800, 400},
	}
	for i, w := range want {
		c := chunks[i]
		if c.Index != w.index || c.StartMs != w.startMs || c.EndMs != w.endMs || c.DurationMs != w.dur || c.OverlapWithPrevMs != w.overlapMs {
			t.Errorf("chunk %d = %+v, want %+v", i, c, w)
		}
		if !c.WAVValid {
			t.Errorf("chunk %d not marked valid", i)
		}
		if _, err := ValidateWAV(c.Path); err != nil {
			t.Errorf("chunk %d invalid WAV: %v", i, err)
		}
		if filepath.Base(c.Path) != filepath.Join("demo-chunk-0"+string(rune('1'+i))+".wav") {
			// filepath.Join is not needed for checking the base name; keep simple:
			t.Errorf("chunk %d name = %s", i, filepath.Base(c.Path))
		}
	}

	// The first frame of each chunk must match the source at its StartMs so
	// the audio sliced into each WAV lines up with the reported timestamps.
	for _, c := range chunks {
		pcm := readChunkPCM(t, c.Path)
		first := int(binary.LittleEndian.Uint16(pcm[:2]))
		wantFrame := int(c.StartMs * SampleRate / 1000)
		if first != wantFrame&0x7fff {
			t.Errorf("chunk %d first frame = %d, want %d", c.Index, first, wantFrame&0x7fff)
		}
		last := int(binary.LittleEndian.Uint16(pcm[len(pcm)-2:]))
		wantLast := int(c.EndMs*SampleRate/1000-1) & 0x7fff
		if last != wantLast {
			t.Errorf("chunk %d last frame = %d, want %d", c.Index, last, wantLast)
		}
	}

	// The overlapping region of chunk 1 must equal the tail of chunk 0.
	c0 := readChunkPCM(t, chunks[0].Path)
	c1 := readChunkPCM(t, chunks[1].Path)
	overlapBytes := int(durationToFrames(400*time.Millisecond)) * 2
	if got, want := string(c1[:overlapBytes]), string(c0[len(c0)-overlapBytes:]); got != want {
		t.Errorf("overlap bytes differ between chunk 0 tail and chunk 1 head")
	}
}

func TestSplitWAVMergesTinyTailWithoutOverlap(t *testing.T) {
	dir := t.TempDir()
	// 8.1 s with no overlap: windows would be 0-4 s, 4-8 s, 8-8.1 s. The
	// 100 ms tail must be folded into the second chunk.
	src := writeTestWAV(t, dir, int(8.1*SampleRate))
	chunks, err := SplitWAV(src, ChunkOptions{
		ChunkDuration: 4 * time.Second,
		OutDir:        filepath.Join(dir, "chunks"),
	})
	if err != nil {
		t.Fatalf("SplitWAV: %v", err)
	}
	if len(chunks) != 2 {
		t.Fatalf("expected 2 chunks after tail merge, got %d: %+v", len(chunks), chunks)
	}
	if chunks[1].DurationMs != 4100 || chunks[1].EndMs != 8100 {
		t.Fatalf("second chunk = %+v, want duration 4100 ms ending at 8100 ms", chunks[1])
	}
}

func TestSplitWAVRejectsBadOptions(t *testing.T) {
	dir := t.TempDir()
	src := writeTestWAV(t, dir, SampleRate*2)
	outDir := filepath.Join(dir, "out")

	cases := []struct {
		name string
		opts ChunkOptions
	}{
		{"overlap equals duration", ChunkOptions{ChunkDuration: 2 * time.Second, Overlap: 2 * time.Second, OutDir: outDir}},
		{"overlap larger than duration", ChunkOptions{ChunkDuration: 2 * time.Second, Overlap: 3 * time.Second, OutDir: outDir}},
		{"negative overlap", ChunkOptions{ChunkDuration: 2 * time.Second, Overlap: -time.Millisecond, OutDir: outDir}},
		{"chunk too short", ChunkOptions{ChunkDuration: 100 * time.Millisecond, OutDir: outDir}},
		{"chunk too long", ChunkOptions{ChunkDuration: 61 * time.Second, OutDir: outDir}},
		{"overlap over 2s", ChunkOptions{ChunkDuration: 5 * time.Second, Overlap: 3 * time.Second, OutDir: outDir}},
		{"missing out dir", ChunkOptions{ChunkDuration: 2 * time.Second}},
	}
	for _, tc := range cases {
		if _, err := SplitWAV(src, tc.opts); err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}

	if _, err := SplitWAV(filepath.Join(dir, "missing.wav"), ChunkOptions{ChunkDuration: time.Second, OutDir: outDir}); err == nil {
		t.Errorf("missing source: expected error")
	}

	bad := filepath.Join(dir, "bad.wav")
	if err := os.WriteFile(bad, []byte("not a wav file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SplitWAV(bad, ChunkOptions{ChunkDuration: time.Second, OutDir: outDir}); err == nil {
		t.Errorf("invalid source: expected error")
	}
	entries, _ := os.ReadDir(outDir)
	if len(entries) != 0 {
		t.Errorf("failed splits must not leave chunk files behind, found %d", len(entries))
	}
}

func TestSplitWAVSingleShortRecording(t *testing.T) {
	dir := t.TempDir()
	src := writeTestWAV(t, dir, int(1.5*SampleRate))
	chunks, err := SplitWAV(src, ChunkOptions{
		ChunkDuration: 6 * time.Second,
		Overlap:       400 * time.Millisecond,
		OutDir:        filepath.Join(dir, "chunks"),
	})
	if err != nil {
		t.Fatalf("SplitWAV: %v", err)
	}
	if len(chunks) != 1 || chunks[0].StartMs != 0 || chunks[0].EndMs != 1500 || chunks[0].DurationMs != 1500 {
		t.Fatalf("unexpected chunks for 1.5 s source: %+v", chunks)
	}
}

func TestMergeOverlap(t *testing.T) {
	cases := []struct {
		name, prev, next, want string
	}{
		{"no overlap", "hello world", "this is new", "hello world this is new"},
		{"two-word overlap", "hello world this is a test", "is a test of dictation", "hello world this is a test of dictation"},
		{"single word overlap", "the quick brown fox", "fox jumps over", "the quick brown fox jumps over"},
		{"case and punctuation", "Hello, world! This is AINote.", "ainote brings voice notes", "Hello, world! This is AINote. brings voice notes"},
		{"next fully contained", "one two three four", "two three four", "one two three four"},
		{"empty prev", "", "fresh text", "fresh text"},
		{"empty next", "kept text", "", "kept text"},
		{"whitespace only", "  ", "  next  ", "next"},
		{"prefers longest overlap", "we test the new model today", "new model today and tomorrow", "we test the new model today and tomorrow"},
		{"no false single-word reuse", "this is good", "is this good", "this is good is this good"},
	}
	for _, tc := range cases {
		if got := MergeOverlap(tc.prev, tc.next); got != tc.want {
			t.Errorf("%s: MergeOverlap(%q, %q) = %q, want %q", tc.name, tc.prev, tc.next, got, tc.want)
		}
	}

	merged := MergeOverlaps([]string{
		"Please transcribe this continuous sentence",
		"continuous sentence with a forced cut in the middle",
		"in the middle and keep going to the end",
	})
	want := "Please transcribe this continuous sentence with a forced cut in the middle and keep going to the end"
	if merged != want {
		t.Errorf("MergeOverlaps = %q, want %q", merged, want)
	}
}
