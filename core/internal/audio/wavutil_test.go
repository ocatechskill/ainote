package audio

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// encodePCM16WAV builds a RIFF/WAVE file with extra chunks and odd-sized padding
// so tests exercise the generic parser rather than the canonical fast path.
func encodePCM16WAV(pcm []byte, sampleRate, channels int) []byte {
	writeChunk := func(dst []byte, id string, body []byte) []byte {
		dst = append(dst, id...)
		var sz [4]byte
		binary.LittleEndian.PutUint32(sz[:], uint32(len(body)))
		dst = append(dst, sz[:]...)
		dst = append(dst, body...)
		if len(body)%2 == 1 {
			dst = append(dst, 0)
		}
		return dst
	}
	var fmtBody [16]byte
	binary.LittleEndian.PutUint16(fmtBody[0:2], 1)
	binary.LittleEndian.PutUint16(fmtBody[2:4], uint16(channels))
	binary.LittleEndian.PutUint32(fmtBody[4:8], uint32(sampleRate))
	binary.LittleEndian.PutUint32(fmtBody[8:12], uint32(sampleRate*channels*2))
	binary.LittleEndian.PutUint16(fmtBody[12:14], uint16(channels*2))
	binary.LittleEndian.PutUint16(fmtBody[14:16], 16)

	var body []byte
	body = append(body, "WAVE"...)
	body = writeChunk(body, "JUNK", []byte{1, 2, 3}) // odd-sized chunk before fmt
	body = writeChunk(body, "fmt ", fmtBody[:])
	body = writeChunk(body, "LIST", []byte("INFOtest"))
	body = writeChunk(body, "data", pcm)

	out := make([]byte, 0, 12+len(body))
	out = append(out, "RIFF"...)
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], uint32(len(body)))
	out = append(out, sz[:]...)
	return append(out, body...)
}

func monoPCM16(frames int, fn func(i int) int16) []byte {
	out := make([]byte, frames*2)
	for i := 0; i < frames; i++ {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(fn(i)))
	}
	return out
}

func TestBuildCanonicalWAVRoundTrip(t *testing.T) {
	pcm := monoPCM16(16000, func(i int) int16 { return int16(i % 1000) })
	wav := BuildCanonicalWAV(pcm)
	if got := len(wav); got != 44+len(pcm) {
		t.Fatalf("len = %d, want %d", got, 44+len(pcm))
	}
	path := filepath.Join(t.TempDir(), "canonical.wav")
	if err := os.WriteFile(path, wav, 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := ValidateWAV(path)
	if err != nil {
		t.Fatalf("ValidateWAV: %v", err)
	}
	if data != int64(len(pcm)) {
		t.Fatalf("data bytes = %d, want %d", data, len(pcm))
	}
	_, info, err := DecodePCM16WAV(wav)
	if err != nil {
		t.Fatalf("DecodePCM16WAV: %v", err)
	}
	if info.SampleRate != 16000 || info.Channels != 1 || info.DurationMs != 1000 {
		t.Fatalf("unexpected info: %+v", info)
	}
}

func TestCanonicalizeResamplesAndDownmixes(t *testing.T) {
	// 24 kHz mono, 1 second of a constant half-scale signal.
	pcm24k := monoPCM16(24000, func(int) int16 { return 16384 })
	wav, src, err := CanonicalizePCM16WAV(encodePCM16WAV(pcm24k, 24000, 1))
	if err != nil {
		t.Fatalf("Canonicalize 24k mono: %v", err)
	}
	if src.SampleRate != 24000 || src.Channels != 1 || src.DurationMs != 1000 {
		t.Fatalf("src info = %+v", src)
	}
	path := filepath.Join(t.TempDir(), "out.wav")
	if err := os.WriteFile(path, wav, 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := ValidateWAV(path)
	if err != nil {
		t.Fatalf("canonical output invalid: %v", err)
	}
	if want := int64(16000 * 2); data != want {
		t.Fatalf("data bytes = %d, want %d", data, want)
	}
	_, info, err := DecodePCM16WAV(wav)
	if err != nil || info.SampleRate != 16000 || info.Channels != 1 || info.DurationMs != 1000 {
		t.Fatalf("unexpected canonical info %+v err=%v", info, err)
	}
	decoded, _, _ := DecodePCM16WAV(wav)
	for _, off := range []int{0, len(decoded) / 2, len(decoded) - 2} {
		if v := int16(binary.LittleEndian.Uint16(decoded[off:])); v != 16384 {
			t.Errorf("sample at %d = %d, want 16384", off, v)
		}
	}

	// 48 kHz stereo: left channel +16384, right channel -16384 -> mono ~0.
	stereo := make([]byte, 2*48000*2)
	for i := 0; i < 48000; i++ {
		binary.LittleEndian.PutUint16(stereo[i*4:], uint16(int16(16384)))
		binary.LittleEndian.PutUint16(stereo[i*4+2:], 0xC000) // -16384 as int16
	}
	wavS, srcS, err := CanonicalizePCM16WAV(encodePCM16WAV(stereo, 48000, 2))
	if err != nil {
		t.Fatalf("Canonicalize 48k stereo: %v", err)
	}
	if srcS.Channels != 2 || srcS.SampleRate != 48000 {
		t.Fatalf("src stereo info = %+v", srcS)
	}
	decS, infoS, err := DecodePCM16WAV(wavS)
	if err != nil || infoS.SampleRate != 16000 || infoS.Channels != 1 || infoS.DurationMs != 1000 {
		t.Fatalf("unexpected stereo canonical info %+v err=%v", infoS, err)
	}
	for i := 0; i < len(decS); i += 2 {
		if v := int16(binary.LittleEndian.Uint16(decS[i:])); v != 0 {
			t.Fatalf("stereo downmix sample %d = %d, want 0", i/2, v)
		}
	}
}

func TestCanonicalizeRejectsUnsupported(t *testing.T) {
	if _, _, err := CanonicalizePCM16WAV([]byte("not a wav")); err == nil {
		t.Error("garbage input: expected error")
	}
	// 8-bit PCM must be rejected (not PCM16).
	// Layout: RIFF(12) + JUNK(8+4 padded) + fmt id/size(8) -> fmt body at 32.
	const fmtBody = 32
	wav8 := encodePCM16WAV([]byte{1, 2, 3, 4}, 16000, 1)
	binary.LittleEndian.PutUint16(wav8[fmtBody+14:], 8) // bits per sample
	if _, _, err := CanonicalizePCM16WAV(wav8); err == nil {
		t.Error("8-bit PCM: expected error")
	}
	// 3 channels unsupported.
	wav3 := encodePCM16WAV(make([]byte, 12), 16000, 3)
	binary.LittleEndian.PutUint16(wav3[fmtBody+2:], 3)
	if _, _, err := CanonicalizePCM16WAV(wav3); err == nil {
		t.Error("3 channels: expected error")
	}
}
