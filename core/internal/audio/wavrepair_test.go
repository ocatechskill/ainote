package audio

import (
	"os"
	"path/filepath"
	"testing"
)

func makeWAV(data []byte) []byte {
	h, err := buildWAVHeader(int64(len(data)))
	if err != nil {
		panic(err)
	}
	b := make([]byte, 0, 44+len(data))
	b = append(b, h[:]...)
	b = append(b, data...)
	return b
}

func TestInspectValidWAV(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "valid.wav")
	data := make([]byte, 4400)
	if err := os.WriteFile(path, makeWAV(data), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	insp, err := InspectCanonicalWAV(path)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if insp.NeedsRepair {
		t.Fatalf("expected no repair")
	}
	if insp.DataBytes != int64(len(data)) {
		t.Fatalf("dataBytes = %d, want %d", insp.DataBytes, len(data))
	}
	if got := insp.DurationMs; got != int64(len(data))*1000/BytesPerSec {
		t.Fatalf("durationMs = %d, want %d", got, int64(len(data))*1000/BytesPerSec)
	}
}

func TestInspectRejectsNonWAV(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "not.wav")
	if err := os.WriteFile(path, []byte("not-a-wav"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := InspectCanonicalWAV(path); err == nil {
		t.Fatal("expected error for non-WAV")
	}
	if _, err := InspectCanonicalWAV(filepath.Join(dir, "missing.wav")); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestInspectStaleHeaderNeedsRepair(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "stale.wav")
	realData := make([]byte, 8800) // 1100 ms
	staleHeader, err := buildWAVHeader(8800)
	if err != nil {
		t.Fatalf("buildWAVHeader: %v", err)
	}
	// Write fewer real bytes than the header declares (simulating a crash
	// before the last header flush).
	b := make([]byte, 0, 44+len(realData))
	b = append(b, staleHeader[:]...)
	b = append(b, realData[:4400]...)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	insp, err := InspectCanonicalWAV(path)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if !insp.NeedsRepair {
		t.Fatalf("expected NeedsRepair=true for stale header")
	}
	if got := insp.DataBytes; got != 4400 {
		t.Fatalf("dataBytes = %d, want 4400", got)
	}
}

func TestRepairWAVTruncatesAndValidates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "repair.wav")
	realData := make([]byte, 8800)
	staleHeader, err := buildWAVHeader(int64(len(realData)))
	if err != nil {
		t.Fatalf("buildWAVHeader: %v", err)
	}
	// Stale header plus extra trailing odd byte.
	b := make([]byte, 0, 44+len(realData)+1)
	b = append(b, staleHeader[:]...)
	b = append(b, realData...)
	b = append(b, 0x00) // odd trailing byte
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	dataBytes, repaired, err := RepairCanonicalWAV(path)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if !repaired {
		t.Fatalf("expected repaired=true")
	}
	if dataBytes != int64(len(realData)) {
		t.Fatalf("dataBytes = %d, want %d", dataBytes, len(realData))
	}
	if _, err := ValidateWAV(path); err != nil {
		t.Fatalf("validated repaired WAV: %v", err)
	}
}

func TestRepairValidWAVIsNoop(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ok.wav")
	data := make([]byte, 6600)
	if err := os.WriteFile(path, makeWAV(data), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	dataBytes, repaired, err := RepairCanonicalWAV(path)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if repaired {
		t.Fatalf("expected repaired=false for valid WAV")
	}
	if dataBytes != int64(len(data)) {
		t.Fatalf("dataBytes = %d, want %d", dataBytes, len(data))
	}
}

func TestRepairMissingFileFails(t *testing.T) {
	if _, _, err := RepairCanonicalWAV("C:\\nonexistent\\missing.wav"); err == nil {
		t.Fatal("expected error for missing file")
	}
}
