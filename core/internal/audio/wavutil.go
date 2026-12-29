package audio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// PCMInfo describes the audio inside a PCM16 WAV payload.
type PCMInfo struct {
	SampleRate    int   `json:"sampleRate"`
	Channels      int   `json:"channels"`
	BitsPerSample int   `json:"bitsPerSample"`
	DataBytes     int   `json:"dataBytes"`
	DurationMs    int64 `json:"durationMs"`
}

// canonicalDurationMs converts a canonical (16 kHz mono PCM16) payload size to ms.
func canonicalDurationMs(dataBytes int64) int64 {
	return dataBytes * 1000 / BytesPerSec
}

// BuildCanonicalWAV wraps canonical 16 kHz mono PCM16 bytes in a 44-byte WAV header.
func BuildCanonicalWAV(pcm []byte) []byte {
	out := make([]byte, 44+len(pcm))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+len(pcm)))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], Channels)
	binary.LittleEndian.PutUint32(out[24:28], SampleRate)
	binary.LittleEndian.PutUint32(out[28:32], BytesPerSec)
	binary.LittleEndian.PutUint16(out[32:34], Channels*(BitsPerSample/8))
	binary.LittleEndian.PutUint16(out[34:36], BitsPerSample)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(len(pcm)))
	copy(out[44:], pcm)
	return out
}

// DecodePCM16WAV parses a RIFF/WAVE byte slice and returns its PCM16 payload.
// Unlike ValidateWAV it tolerates non-canonical formats (chunk padding, extra
// chunks, 8/16/24/32/48 kHz, mono/stereo) because provider TTS output arrives
// in those shapes. Only uncompressed PCM (format tag 1) at 16 bits is accepted.
func DecodePCM16WAV(raw []byte) (pcm []byte, info PCMInfo, err error) {
	if len(raw) < 12 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return nil, info, errors.New("not a RIFF/WAVE file")
	}
	pos := 12
	var haveFmt, haveData bool
	for pos+8 <= len(raw) {
		id := string(raw[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		pos += 8
		if size < 0 || pos+size > len(raw) {
			if id == "data" && pos <= len(raw) {
				// Streaming writers sometimes declare a placeholder size; accept the rest.
				size = len(raw) - pos
			} else {
				return nil, info, fmt.Errorf("WAV chunk %q size %d exceeds file", id, size)
			}
		}
		body := raw[pos : pos+size]
		switch id {
		case "fmt ":
			if len(body) < 16 {
				return nil, info, errors.New("WAV fmt chunk too small")
			}
			tag := binary.LittleEndian.Uint16(body[0:2])
			if tag != 1 {
				return nil, info, fmt.Errorf("WAV is not PCM (format tag %d)", tag)
			}
			info.Channels = int(binary.LittleEndian.Uint16(body[2:4]))
			info.SampleRate = int(binary.LittleEndian.Uint32(body[4:8]))
			info.BitsPerSample = int(binary.LittleEndian.Uint16(body[14:16]))
			haveFmt = true
		case "data":
			pcm = body
			haveData = true
		}
		pos += size
		if size%2 == 1 {
			pos++ // RIFF chunks are word-aligned
		}
		if haveFmt && haveData {
			break
		}
	}
	if !haveFmt || !haveData {
		return nil, info, errors.New("WAV is missing fmt or data chunk")
	}
	if info.BitsPerSample != 16 {
		return nil, info, fmt.Errorf("unsupported WAV bit depth %d (need 16)", info.BitsPerSample)
	}
	if info.Channels < 1 || info.Channels > 2 {
		return nil, info, fmt.Errorf("unsupported WAV channel count %d", info.Channels)
	}
	if info.SampleRate < 8000 || info.SampleRate > 96000 {
		return nil, info, fmt.Errorf("unsupported WAV sample rate %d", info.SampleRate)
	}
	frame := info.Channels * 2
	pcm = pcm[:len(pcm)/frame*frame]
	info.DataBytes = len(pcm)
	info.DurationMs = int64(len(pcm)/frame) * 1000 / int64(info.SampleRate)
	return pcm, info, nil
}

// CanonicalizePCM16WAV converts any supported PCM16 WAV to the app's canonical
// 16 kHz mono PCM16 WAV. Source audio already in canonical form is returned
// unchanged (aside from header normalization).
func CanonicalizePCM16WAV(raw []byte) (wav []byte, src PCMInfo, err error) {
	pcm, info, err := DecodePCM16WAV(raw)
	if err != nil {
		return nil, info, err
	}
	if info.SampleRate == SampleRate && info.Channels == Channels {
		return BuildCanonicalWAV(pcm), info, nil
	}

	frames := len(pcm) / (info.Channels * 2)
	mono := make([]float64, frames)
	for i := 0; i < frames; i++ {
		var sum float64
		for c := 0; c < info.Channels; c++ {
			off := (i*info.Channels + c) * 2
			sum += float64(int16(binary.LittleEndian.Uint16(pcm[off:])))
		}
		mono[i] = sum / float64(info.Channels)
	}

	outFrames := int(math.Round(float64(frames) * float64(SampleRate) / float64(info.SampleRate)))
	if outFrames < 1 {
		return nil, info, errors.New("audio too short to resample")
	}
	out := make([]byte, outFrames*2)
	for i := 0; i < outFrames; i++ {
		pos := float64(i) * float64(info.SampleRate) / float64(SampleRate)
		i0 := int(pos)
		if i0 >= frames-1 {
			v := clampInt16(mono[frames-1])
			binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
			continue
		}
		frac := pos - float64(i0)
		v := mono[i0]*(1-frac) + mono[i0+1]*frac
		binary.LittleEndian.PutUint16(out[i*2:], uint16(clampInt16(v)))
	}
	return BuildCanonicalWAV(out), info, nil
}

func clampInt16(v float64) int16 {
	if v > 32767 {
		return 32767
	}
	if v < -32768 {
		return -32768
	}
	return int16(math.Round(v))
}
