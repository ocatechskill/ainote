package audio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

// WAVInspection describes the recoverable audio payload of a canonical WAV.
// The recorder updates the header every second, so a crash can leave extra PCM
// bytes after the last header flush (or a header that declares fewer bytes).
type WAVInspection struct {
	DataBytes   int64 `json:"dataBytes"`
	DurationMs  int64 `json:"durationMs"`
	SizeBytes   int64 `json:"sizeBytes"`
	NeedsRepair bool  `json:"needsRepair"`
}

// InspectCanonicalWAV validates a canonical 16 kHz mono PCM16 WAV container
// without modifying it and computes the real payload size from the file
// length. NeedsRepair is true when stale RIFF/data sizes (or a trailing odd
// byte) mean ValidateWAV would reject the file until it is repaired.
func InspectCanonicalWAV(path string) (WAVInspection, error) {
	f, err := os.Open(path)
	if err != nil {
		return WAVInspection{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return WAVInspection{}, err
	}
	if info.Size() < 44 {
		return WAVInspection{}, errors.New("file too small to be WAV")
	}
	var h [44]byte
	if _, err := f.ReadAt(h[:], 0); err != nil {
		return WAVInspection{}, err
	}
	if err := checkCanonicalHeader(h[:]); err != nil {
		return WAVInspection{}, err
	}
	payload := info.Size() - 44
	actual := payload - payload%2
	if actual <= 0 {
		return WAVInspection{}, errors.New("WAV contains no audio data")
	}
	declaredData := int64(binary.LittleEndian.Uint32(h[40:44]))
	declaredRiff := int64(binary.LittleEndian.Uint32(h[4:8]))
	needsRepair := declaredData != actual || declaredRiff != 36+actual || payload != actual
	return WAVInspection{
		DataBytes:   actual,
		DurationMs:  canonicalDurationMs(actual),
		SizeBytes:   info.Size(),
		NeedsRepair: needsRepair,
	}, nil
}

// RepairCanonicalWAV rewrites stale RIFF/data sizes for a canonical WAV and
// trims any trailing odd byte so ValidateWAV passes. It returns the payload
// size and whether the file was modified. Non-canonical files are rejected.
func RepairCanonicalWAV(path string) (int64, bool, error) {
	insp, err := InspectCanonicalWAV(path)
	if err != nil {
		return 0, false, err
	}
	if !insp.NeedsRepair {
		if _, err := ValidateWAV(path); err != nil {
			return 0, false, err
		}
		return insp.DataBytes, false, nil
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return 0, false, err
	}
	defer f.Close()
	header, err := buildWAVHeader(insp.DataBytes)
	if err != nil {
		return 0, false, err
	}
	if _, err := f.WriteAt(header[:], 0); err != nil {
		return 0, false, err
	}
	if insp.SizeBytes > 44+insp.DataBytes {
		if err := f.Truncate(44 + insp.DataBytes); err != nil {
			return 0, false, err
		}
	}
	if err := f.Sync(); err != nil {
		return 0, false, err
	}
	if _, err := ValidateWAV(path); err != nil {
		return 0, false, err
	}
	return insp.DataBytes, true, nil
}

func checkCanonicalHeader(h []byte) error {
	if len(h) < 44 {
		return errors.New("short WAV header")
	}
	if string(h[0:4]) != "RIFF" || string(h[8:12]) != "WAVE" || string(h[12:16]) != "fmt " || string(h[36:40]) != "data" {
		return errors.New("unexpected WAV header layout")
	}
	if tag := binary.LittleEndian.Uint16(h[20:22]); tag != 1 {
		return fmt.Errorf("WAV is not PCM (format tag %d)", tag)
	}
	if fmtSize := binary.LittleEndian.Uint32(h[16:20]); fmtSize != 16 {
		return fmt.Errorf("unexpected fmt chunk size %d", fmtSize)
	}
	if ch := binary.LittleEndian.Uint16(h[22:24]); ch != Channels {
		return fmt.Errorf("unexpected channel count %d", ch)
	}
	if sr := binary.LittleEndian.Uint32(h[24:28]); sr != SampleRate {
		return fmt.Errorf("unexpected sample rate %d", sr)
	}
	if bits := binary.LittleEndian.Uint16(h[34:36]); bits != BitsPerSample {
		return fmt.Errorf("unexpected bit depth %d", bits)
	}
	return nil
}
