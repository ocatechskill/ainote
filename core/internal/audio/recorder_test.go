package audio

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBackend feeds a deterministic PCM16 ramp so tests never touch a real
// microphone. Each Read yields 20 ms of audio (640 bytes) after a short pause.
type fakeBackend struct {
	mu      sync.Mutex
	closed  bool
	sample  int16
	reads   int
	discont int
}

type fakeCapture struct{ b *fakeBackend }

func (c *fakeCapture) Read(p []byte) (int, error) {
	time.Sleep(5 * time.Millisecond)
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	if c.b.closed {
		return 0, ErrCaptureClosed
	}
	n := readFrameBytes
	if n > len(p) {
		n = len(p)
	}
	for i := 0; i+1 < n; i += 2 {
		binary.LittleEndian.PutUint16(p[i:i+2], uint16(c.b.sample))
	}
	c.b.reads++
	return n, nil
}

func (c *fakeCapture) Discontinuities() int { return c.b.discont }

func (c *fakeCapture) Close() error {
	c.b.mu.Lock()
	c.b.closed = true
	c.b.mu.Unlock()
	return nil
}

func (b *fakeBackend) ListDevices() ([]DeviceInfo, error) {
	return []DeviceInfo{{ID: "fake-1", Name: "Fake Mic", IsDefault: true, State: "active"}}, nil
}

func (b *fakeBackend) DefaultDeviceName() string { return "Fake Mic" }

func (b *fakeBackend) Open(deviceID string) (Capture, string, error) {
	if deviceID == "missing" {
		return nil, "", errors.New("no such device")
	}
	name := "Fake Mic"
	if deviceID != "" {
		name = "Fake Mic (" + deviceID + ")"
	}
	return &fakeCapture{b: b}, name, nil
}

func withFakeBackend(t *testing.T, sample int16) *fakeBackend {
	t.Helper()
	prev := defaultBackend
	fb := &fakeBackend{sample: sample}
	defaultBackend = fb
	t.Cleanup(func() { defaultBackend = prev })
	return fb
}

func TestRecorderProducesValidWAV(t *testing.T) {
	withFakeBackend(t, 16384) // constant +0.5 full scale
	dir := t.TempDir()

	var levelEvents int
	rec := NewRecorder(dir, Callbacks{
		OnLevel: func(Level) { levelEvents++ },
	})
	start, err := rec.Start(0)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if start.Device != "Fake Mic" || start.SampleRate != 16000 || start.Channels != 1 {
		t.Fatalf("unexpected start result: %+v", start)
	}

	time.Sleep(180 * time.Millisecond)
	summary, err := rec.Stop()
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}

	if !summary.WAVValid {
		t.Fatalf("summary reports invalid WAV: %s", summary.WAVError)
	}
	if summary.AutoStopped {
		t.Fatalf("manual stop must not be flagged as auto-stopped")
	}
	if summary.DataBytes < readFrameBytes {
		t.Fatalf("expected captured audio, got %d bytes", summary.DataBytes)
	}
	if summary.DataBytes%2 != 0 {
		t.Fatalf("PCM16 payload must be even, got %d", summary.DataBytes)
	}
	if summary.DurationMs != summary.DataBytes*1000/BytesPerSec {
		t.Fatalf("duration %d ms does not match %d bytes", summary.DurationMs, summary.DataBytes)
	}
	if math.Abs(summary.RMSAverage-0.5) > 0.01 {
		t.Fatalf("expected RMS ≈ 0.5, got %f", summary.RMSAverage)
	}
	if math.Abs(summary.RMSPeak-0.5) > 0.001 {
		t.Fatalf("expected peak ≈ 0.5, got %f", summary.RMSPeak)
	}
	if levelEvents == 0 {
		t.Fatalf("expected at least one level event")
	}

	info, err := os.Stat(summary.Path)
	if err != nil {
		t.Fatalf("stat recording: %v", err)
	}
	if info.Size() != 44+summary.DataBytes {
		t.Fatalf("file size %d != 44 + %d payload bytes", info.Size(), summary.DataBytes)
	}
	dataBytes, err := ValidateWAV(summary.Path)
	if err != nil {
		t.Fatalf("ValidateWAV: %v", err)
	}
	if dataBytes != summary.DataBytes {
		t.Fatalf("ValidateWAV returned %d bytes, summary has %d", dataBytes, summary.DataBytes)
	}

	raw, err := os.ReadFile(summary.Path)
	if err != nil {
		t.Fatalf("read recording: %v", err)
	}
	if string(raw[:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		t.Fatalf("missing RIFF/WAVE magic")
	}
	if got := int64(binary.LittleEndian.Uint32(raw[40:44])); got != summary.DataBytes {
		t.Fatalf("data chunk size %d != %d", got, summary.DataBytes)
	}
	if got := int64(binary.LittleEndian.Uint32(raw[4:8])); got != 36+summary.DataBytes {
		t.Fatalf("RIFF size %d != %d", got, 36+summary.DataBytes)
	}
	// The first two payload bytes must be the first captured sample, proving
	// audio starts at offset 44 and did not overwrite the header.
	if got := int16(binary.LittleEndian.Uint16(raw[44:46])); got != 16384 {
		t.Fatalf("first PCM sample %d != 16384", got)
	}

	if _, err := rec.Stop(); !errors.Is(err, ErrNotRecording) {
		t.Fatalf("second Stop should return ErrNotRecording, got %v", err)
	}
}

func TestRecorderAutoStopFinalizesWAV(t *testing.T) {
	withFakeBackend(t, -8192) // constant -0.25 full scale
	dir := t.TempDir()

	done := make(chan Summary, 1)
	var errText string
	var errMu sync.Mutex
	rec := NewRecorder(dir, Callbacks{
		OnDone: func(s Summary) { done <- s },
		OnError: func(_ Summary, msg string) {
			errMu.Lock()
			errText = msg
			errMu.Unlock()
		},
	})

	if _, err := rec.Start(120 * time.Millisecond); err != nil {
		t.Fatalf("Start: %v", err)
	}

	var emitted Summary
	select {
	case emitted = <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("auto-stop did not finish in time")
	}

	if !emitted.AutoStopped {
		t.Fatalf("expected AutoStopped=true")
	}
	if !emitted.WAVValid {
		t.Fatalf("auto-stopped WAV invalid: %s", emitted.WAVError)
	}
	if emitted.DurationMs < 100 {
		t.Fatalf("auto-stop fired too early: %d ms", emitted.DurationMs)
	}
	if math.Abs(emitted.RMSAverage-0.25) > 0.01 {
		t.Fatalf("expected RMS ≈ 0.25, got %f", emitted.RMSAverage)
	}
	if _, err := ValidateWAV(emitted.Path); err != nil {
		t.Fatalf("ValidateWAV after auto-stop: %v", err)
	}

	errMu.Lock()
	defer errMu.Unlock()
	if errText != "" {
		t.Fatalf("unexpected recorder error callback: %s", errText)
	}

	// Stop after auto-stop returns the same finalized summary and clears state.
	summary, err := rec.Stop()
	if err != nil {
		t.Fatalf("Stop after auto-stop: %v", err)
	}
	if summary.SessionID != emitted.SessionID || summary.DataBytes != emitted.DataBytes {
		t.Fatalf("Stop summary mismatch: %+v vs %+v", summary, emitted)
	}
	if rec.ActiveSessionID() != "" {
		t.Fatalf("recorder should be idle after Stop")
	}
}

func TestRecorderDeviceSelectionAndErrors(t *testing.T) {
	withFakeBackend(t, 0)
	dir := t.TempDir()
	rec := NewRecorder(dir, Callbacks{})

	if _, err := rec.StartOn("missing", 0); err == nil {
		t.Fatalf("expected error for unknown device")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("failed start must remove its placeholder file, found %d", len(entries))
	}

	start, err := rec.StartOn("dev-2", 0)
	if err != nil {
		t.Fatalf("StartOn: %v", err)
	}
	if start.Device != "Fake Mic (dev-2)" {
		t.Fatalf("unexpected device name %q", start.Device)
	}
	if _, err := rec.Start(0); !errors.Is(err, ErrAlreadyRecording) {
		t.Fatalf("second Start should return ErrAlreadyRecording, got %v", err)
	}
	if _, err := rec.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestRecorderStartWithOptions(t *testing.T) {
	withFakeBackend(t, 8192)
	dir := t.TempDir()

	done := make(chan Summary, 1)
	rec := NewRecorder(filepath.Join(dir, "unused"), Callbacks{
		OnDone: func(s Summary) { done <- s },
	})

	// Explicit id + nested output path: the parent directories are created and
	// the session id equals the supplied recording id.
	const id = "11111111-2222-3333-4444-555555555555"
	path := filepath.Join(dir, "2026", "12", id+".wav")
	start, err := rec.StartWithOptions(StartOptions{ID: id, Path: path, DeviceID: "dev-9", MaxDuration: 120 * time.Millisecond})
	if err != nil {
		t.Fatalf("StartWithOptions: %v", err)
	}
	if start.SessionID != id || start.Path != path || start.Device != "Fake Mic (dev-9)" {
		t.Fatalf("unexpected start result: %+v", start)
	}
	if rec.ActiveSessionID() != id {
		t.Fatalf("ActiveSessionID = %q, want %q", rec.ActiveSessionID(), id)
	}

	var summary Summary
	select {
	case summary = <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("auto-stop did not finish in time")
	}
	if summary.SessionID != id || summary.Path != path || !summary.AutoStopped || !summary.WAVValid {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if _, err := ValidateWAV(path); err != nil {
		t.Fatalf("ValidateWAV: %v", err)
	}
	// The default outDir must not have been touched when an explicit path is used.
	if _, err := os.Stat(filepath.Join(dir, "unused")); !os.IsNotExist(err) {
		t.Fatalf("default outDir should not be created for explicit paths, stat err=%v", err)
	}

	// Explicit id without a path still uses the default spike naming scheme.
	start2, err := rec.StartWithOptions(StartOptions{ID: "abcdefgh-0000-0000-0000-000000000000"})
	if err != nil {
		t.Fatalf("StartWithOptions default path: %v", err)
	}
	if filepath.Dir(start2.Path) != filepath.Join(dir, "unused") {
		t.Fatalf("default path dir = %q", filepath.Dir(start2.Path))
	}
	if base := filepath.Base(start2.Path); !strings.HasPrefix(base, "spike-") || !strings.HasSuffix(base, "abcdefgh.wav") {
		t.Fatalf("default path base = %q", base)
	}
	if start2.SessionID != "abcdefgh-0000-0000-0000-000000000000" {
		t.Fatalf("session id = %q", start2.SessionID)
	}
	if _, err := rec.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := ValidateWAV(start2.Path); err != nil {
		t.Fatalf("ValidateWAV default path: %v", err)
	}
}

func TestValidateWAVRejectsBadFiles(t *testing.T) {
	dir := t.TempDir()
	good, err := os.CreateTemp(dir, "good-*.wav")
	if err != nil {
		t.Fatal(err)
	}
	goodPath := good.Name()
	if err := writeWAVHeader(good, 640); err != nil {
		t.Fatal(err)
	}
	if _, err := good.WriteAt(make([]byte, 640), 44); err != nil {
		t.Fatal(err)
	}
	_ = good.Close()
	if _, err := ValidateWAV(goodPath); err != nil {
		t.Fatalf("valid file rejected: %v", err)
	}

	raw, err := os.ReadFile(goodPath)
	if err != nil {
		t.Fatal(err)
	}

	// Truncated payload.
	truncPath := filepath.Join(dir, "trunc.wav")
	if err := os.WriteFile(truncPath, raw[:len(raw)-2], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateWAV(truncPath); err == nil {
		t.Fatalf("truncated WAV was accepted")
	}

	// Non-PCM format tag.
	badTag := append([]byte(nil), raw...)
	binary.LittleEndian.PutUint16(badTag[20:22], 3)
	badTagPath := filepath.Join(dir, "floattag.wav")
	if err := os.WriteFile(badTagPath, badTag, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateWAV(badTagPath); err == nil {
		t.Fatalf("non-PCM WAV was accepted")
	}

	// Too small.
	tinyPath := filepath.Join(dir, "tiny.wav")
	if err := os.WriteFile(tinyPath, []byte("RIFF"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateWAV(tinyPath); err == nil {
		t.Fatalf("tiny file was accepted")
	}
}
