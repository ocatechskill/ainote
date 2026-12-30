package audio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ainote/ainote/core/internal/paths"
)

// ErrCaptureClosed indicates the capture stream ended normally (for example the
// device was removed). The recorder still finalizes a valid WAV in that case.
var ErrCaptureClosed = errors.New("capture stream closed")

// Capture is an open PCM16 microphone stream at SampleRate/Channels.
type Capture interface {
	Read(p []byte) (int, error)
	Discontinuities() int
	Close() error
}

// Backend abstracts the OS microphone implementation so the recorder and WAV
// writer stay independent of the audio library (wasapi today, malgo if needed).
type Backend interface {
	ListDevices() ([]DeviceInfo, error)
	DefaultDeviceName() string
	// Open opens a capture stream on the given endpoint ID, or on the system
	// default endpoint when deviceID is empty. It returns the stream and the
	// resolved device name.
	Open(deviceID string) (Capture, string, error)
}

var defaultBackend Backend

const (
	SampleRate    = 16000
	Channels      = 1
	BitsPerSample = 16
	BytesPerSec   = SampleRate * Channels * (BitsPerSample / 8)

	levelInterval  = 65 * time.Millisecond
	headerInterval = 1 * time.Second
	readFrameBytes = 640 // 20 ms of 16 kHz mono PCM16
)

var (
	ErrAlreadyRecording = errors.New("recording already in progress")
	ErrNotRecording     = errors.New("no active recording")
)

type DeviceInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"isDefault"`
	State     string `json:"state"`
}

type Level struct {
	SessionID  string  `json:"sessionId"`
	RMS        float64 `json:"rms"`
	DurationMs int64   `json:"durationMs"`
}

type StartResult struct {
	SessionID  string `json:"sessionId"`
	Path       string `json:"path"`
	Device     string `json:"device"`
	SampleRate int    `json:"sampleRate"`
	Channels   int    `json:"channels"`
}

type Summary struct {
	SessionID       string  `json:"sessionId"`
	Path            string  `json:"path"`
	Device          string  `json:"device"`
	SampleRate      int     `json:"sampleRate"`
	Channels        int     `json:"channels"`
	BitsPerSample   int     `json:"bitsPerSample"`
	DurationMs      int64   `json:"durationMs"`
	DataBytes       int64   `json:"dataBytes"`
	RMSAverage      float64 `json:"rmsAverage"`
	RMSPeak         float64 `json:"rmsPeak"`
	Discontinuities int     `json:"discontinuities"`
	AutoStopped     bool    `json:"autoStopped"`
	WAVValid        bool    `json:"wavValid"`
	WAVError        string  `json:"wavError,omitempty"`
	StartedAt       string  `json:"startedAt"`
	EndedAt         string  `json:"endedAt"`
	// Error is set when the capture stream failed mid-session. The partial WAV
	// is still finalized and validated so callers can preserve/retry it.
	Error string `json:"error,omitempty"`
}

type Callbacks struct {
	OnLevel func(Level)
	OnDone  func(Summary)
	OnError func(Summary, string)
	// OnPCM receives each captured PCM16 slice right after it is written to the
	// WAV file. The slice is reused by the capture loop; callers must copy it
	// before retaining. It runs on the capture goroutine, so it must not block.
	OnPCM func(sessionID string, pcm []byte)
}

type Recorder struct {
	mu     sync.Mutex
	outDir string
	cbs    Callbacks
	active *session
}

func NewRecorder(outDir string, cbs Callbacks) *Recorder {
	return &Recorder{outDir: outDir, cbs: cbs}
}

// ListDevices returns active capture endpoints. The default endpoint is marked.
func ListDevices() ([]DeviceInfo, error) {
	if defaultBackend == nil {
		return nil, errors.New("no audio backend configured")
	}
	return defaultBackend.ListDevices()
}

type session struct {
	id          string
	rec         *Recorder
	path        string
	device      string
	stream      Capture
	file        *os.File
	stopCh      chan struct{}
	stopOnce    sync.Once
	doneCh      chan struct{}
	startedAt   time.Time
	maxDuration time.Duration

	dataBytes   int64
	totalSumSq  float64
	totalFrames int64
	rmsPeak     float64

	summary Summary
	err     error
}

// StartOptions configures a recording session.
type StartOptions struct {
	// ID is the recording id and is used as the session id. Empty generates a UUID.
	ID string
	// Path is the output WAV path. Empty writes <outDir>/spike-<timestamp>-<id8>.wav.
	Path string
	// DeviceID selects the capture endpoint. Empty selects the system default.
	DeviceID string
	// MaxDuration stops the recording automatically; 0 means no automatic stop.
	MaxDuration time.Duration
}

// Start begins a recording on the default capture device, writing 16 kHz mono PCM16 WAV.
// maxDuration of 0 means no automatic stop.
func (r *Recorder) Start(maxDuration time.Duration) (StartResult, error) {
	return r.StartOn("", maxDuration)
}

// StartOn begins a recording on the capture endpoint with the given device ID.
// An empty deviceID selects the system default endpoint.
func (r *Recorder) StartOn(deviceID string, maxDuration time.Duration) (StartResult, error) {
	return r.StartWithOptions(StartOptions{DeviceID: deviceID, MaxDuration: maxDuration})
}

// StartWithOptions begins a recording with an explicit id, output path, device
// and duration cap. It is the entry point used by the recording service.
func (r *Recorder) StartWithOptions(opts StartOptions) (StartResult, error) {
	r.mu.Lock()
	if r.active != nil {
		select {
		case <-r.active.doneCh:
			r.active = nil
		default:
			r.mu.Unlock()
			return StartResult{}, ErrAlreadyRecording
		}
	}
	r.mu.Unlock()

	id := strings.TrimSpace(opts.ID)
	if id == "" {
		id = uuid.NewString()
	}
	path := strings.TrimSpace(opts.Path)
	if path == "" {
		if err := paths.EnsureDir(r.outDir); err != nil {
			return StartResult{}, err
		}
		name := fmt.Sprintf("spike-%s-%s.wav", time.Now().Format("20060102-150405"), shortID(id))
		path = filepath.Join(r.outDir, name)
	} else {
		if err := paths.EnsureDir(filepath.Dir(path)); err != nil {
			return StartResult{}, err
		}
	}
	maxDuration := opts.MaxDuration

	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return StartResult{}, fmt.Errorf("create recording file: %w", err)
	}
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(path)
	}

	if err := writeWAVHeader(f, 0); err != nil {
		cleanup()
		return StartResult{}, fmt.Errorf("write WAV header: %w", err)
	}
	// WriteAt leaves the file offset at 0; move past the placeholder header so
	// the first PCM bytes land at offset 44 instead of overwriting the header.
	if _, err := f.Seek(44, io.SeekStart); err != nil {
		cleanup()
		return StartResult{}, fmt.Errorf("seek past WAV header: %w", err)
	}

	if defaultBackend == nil {
		cleanup()
		return StartResult{}, errors.New("no audio backend configured")
	}
	stream, device, err := defaultBackend.Open(opts.DeviceID)
	if err != nil {
		cleanup()
		return StartResult{}, fmt.Errorf("open microphone: %w", err)
	}
	if device == "" {
		device = "Default capture device"
	}

	s := &session{
		id:          id,
		rec:         r,
		path:        path,
		device:      device,
		stream:      stream,
		file:        f,
		stopCh:      make(chan struct{}),
		doneCh:      make(chan struct{}),
		startedAt:   time.Now(),
		maxDuration: maxDuration,
	}

	r.mu.Lock()
	r.active = s
	r.mu.Unlock()

	go s.run()

	return StartResult{
		SessionID:  id,
		Path:       path,
		Device:     device,
		SampleRate: SampleRate,
		Channels:   Channels,
	}, nil
}

// Stop signals an active recording to finish and waits for the finalized WAV summary.
func (r *Recorder) Stop() (Summary, error) {
	r.mu.Lock()
	s := r.active
	r.mu.Unlock()
	if s == nil {
		return Summary{}, ErrNotRecording
	}

	s.stopOnce.Do(func() { close(s.stopCh) })
	<-s.doneCh

	r.mu.Lock()
	if r.active == s {
		r.active = nil
	}
	r.mu.Unlock()
	return s.summary, s.err
}

// shortID returns up to the first 8 characters of id for default file names.
func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// ActiveSessionID returns the current session id, or "" when idle.
func (r *Recorder) ActiveSessionID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active == nil {
		return ""
	}
	select {
	case <-r.active.doneCh:
		return ""
	default:
		return r.active.id
	}
}

func (s *session) run() {
	var runErr error
	var autoStopped bool
	buf := make([]byte, readFrameBytes)
	lastLevel := time.Time{}
	lastHeader := s.startedAt

loop:
	for {
		select {
		case <-s.stopCh:
			break loop
		default:
		}

		n, err := s.stream.Read(buf)
		if n > 0 && n%2 == 0 {
			if _, werr := s.file.Write(buf[:n]); werr != nil {
				runErr = fmt.Errorf("write WAV data: %w", werr)
				break loop
			}
			s.dataBytes += int64(n)
			if s.rec.cbs.OnPCM != nil {
				s.rec.cbs.OnPCM(s.id, buf[:n])
			}

			chunkSumSq, chunkPeak, frames := pcmStats(buf[:n])
			s.totalSumSq += chunkSumSq
			s.totalFrames += int64(frames)
			if chunkPeak > s.rmsPeak {
				s.rmsPeak = chunkPeak
			}

			now := time.Now()
			if now.Sub(lastLevel) >= levelInterval {
				lastLevel = now
				if s.rec.cbs.OnLevel != nil {
					s.rec.cbs.OnLevel(Level{
						SessionID:  s.id,
						RMS:        chunkRMS(chunkSumSq, frames),
						DurationMs: s.dataBytes * 1000 / BytesPerSec,
					})
				}
			}
			if now.Sub(lastHeader) >= headerInterval {
				lastHeader = now
				_ = writeWAVHeader(s.file, s.dataBytes)
			}
			if s.maxDuration > 0 && now.Sub(s.startedAt) >= s.maxDuration {
				autoStopped = true
				break loop
			}
		}

		if err != nil {
			if errors.Is(err, ErrCaptureClosed) {
				break loop
			}
			runErr = fmt.Errorf("microphone read failed: %w", err)
			break loop
		}
	}

	// Always finalize a valid WAV, even after a capture error.
	if err := writeWAVHeader(s.file, s.dataBytes); err != nil && runErr == nil {
		runErr = fmt.Errorf("finalize WAV header: %w", err)
	}
	_ = s.file.Sync()
	_ = s.file.Close()
	discontinuities := s.stream.Discontinuities()
	_ = s.stream.Close()

	// Re-open the finished file and verify the header matches the payload so the
	// UI can report WAV validity even for auto-stopped or errored sessions.
	wavValid := false
	wavErrText := ""
	if _, verr := ValidateWAV(s.path); verr != nil {
		wavErrText = verr.Error()
		if runErr == nil {
			runErr = fmt.Errorf("WAV validation failed: %w", verr)
		}
	} else {
		wavValid = true
	}

	ended := time.Now()
	avg := 0.0
	if s.totalFrames > 0 {
		avg = math.Sqrt(s.totalSumSq / float64(s.totalFrames))
	}
	s.summary = Summary{
		SessionID:       s.id,
		Path:            s.path,
		Device:          s.device,
		SampleRate:      SampleRate,
		Channels:        Channels,
		BitsPerSample:   BitsPerSample,
		DurationMs:      s.dataBytes * 1000 / BytesPerSec,
		DataBytes:       s.dataBytes,
		RMSAverage:      clamp01(avg),
		RMSPeak:         clamp01(s.rmsPeak),
		Discontinuities: discontinuities,
		AutoStopped:     autoStopped,
		WAVValid:        wavValid,
		WAVError:        wavErrText,
		StartedAt:       s.startedAt.UTC().Format(time.RFC3339Nano),
		EndedAt:         ended.UTC().Format(time.RFC3339Nano),
	}
	if runErr != nil {
		s.summary.Error = runErr.Error()
	}
	s.err = runErr

	// Invoke callbacks before closing doneCh so Stop() only returns after
	// event consumers (and metadata persistence) have observed the summary.
	if s.rec.cbs.OnDone != nil {
		s.rec.cbs.OnDone(s.summary)
	}
	if runErr != nil && s.rec.cbs.OnError != nil {
		s.rec.cbs.OnError(s.summary, runErr.Error())
	}
	close(s.doneCh)
}

func pcmStats(b []byte) (sumSq float64, peak float64, frames int) {
	frames = len(b) / 2
	for i := 0; i < frames; i++ {
		v := int16(binary.LittleEndian.Uint16(b[i*2:]))
		f := float64(v) / 32768.0
		sumSq += f * f
		if a := math.Abs(f); a > peak {
			peak = a
		}
	}
	return sumSq, peak, frames
}

func chunkRMS(sumSq float64, frames int) float64 {
	if frames <= 0 {
		return 0
	}
	return clamp01(math.Sqrt(sumSq / float64(frames)))
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// buildWAVHeader returns a canonical 44-byte PCM16 WAV header for dataBytes.
func buildWAVHeader(dataBytes int64) ([44]byte, error) {
	var h [44]byte
	if dataBytes < 0 || dataBytes > math.MaxUint32-36 {
		return h, errors.New("recording exceeds WAV size limit")
	}
	copy(h[0:4], "RIFF")
	binary.LittleEndian.PutUint32(h[4:8], uint32(36+dataBytes))
	copy(h[8:12], "WAVE")
	copy(h[12:16], "fmt ")
	binary.LittleEndian.PutUint32(h[16:20], 16) // PCM fmt chunk size
	binary.LittleEndian.PutUint16(h[20:22], 1)  // PCM format
	binary.LittleEndian.PutUint16(h[22:24], Channels)
	binary.LittleEndian.PutUint32(h[24:28], SampleRate)
	binary.LittleEndian.PutUint32(h[28:32], BytesPerSec)
	binary.LittleEndian.PutUint16(h[32:34], Channels*(BitsPerSample/8)) // block align
	binary.LittleEndian.PutUint16(h[34:36], BitsPerSample)
	copy(h[36:40], "data")
	binary.LittleEndian.PutUint32(h[40:44], uint32(dataBytes))
	return h, nil
}

// writeWAVHeader writes a canonical 44-byte PCM WAV header at offset 0.
// WriteAt does not change the file's current write offset.
func writeWAVHeader(f *os.File, dataBytes int64) error {
	h, err := buildWAVHeader(dataBytes)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(h[:], 0)
	return err
}

// ValidateWAV checks a file for a canonical PCM16 header and returns its data size.
func ValidateWAV(path string) (dataBytes int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if info.Size() < 44 {
		return 0, errors.New("file too small to be WAV")
	}
	var h [44]byte
	if _, err := f.ReadAt(h[:], 0); err != nil {
		return 0, err
	}
	if string(h[0:4]) != "RIFF" || string(h[8:12]) != "WAVE" || string(h[12:16]) != "fmt " || string(h[36:40]) != "data" {
		return 0, errors.New("unexpected WAV header")
	}
	if tag := binary.LittleEndian.Uint16(h[20:22]); tag != 1 {
		return 0, fmt.Errorf("WAV is not PCM (format tag %d)", tag)
	}
	if fmtSize := binary.LittleEndian.Uint32(h[16:20]); fmtSize != 16 {
		return 0, fmt.Errorf("unexpected fmt chunk size %d", fmtSize)
	}
	actual := info.Size() - 44
	declared := int64(binary.LittleEndian.Uint32(h[40:44]))
	if declared != actual {
		return 0, fmt.Errorf("WAV data size mismatch (header %d, file %d)", declared, actual)
	}
	if riffSize := int64(binary.LittleEndian.Uint32(h[4:8])); riffSize != 36+actual {
		return 0, fmt.Errorf("WAV RIFF size mismatch (header %d, expected %d)", riffSize, 36+actual)
	}
	if actual%2 != 0 {
		return 0, errors.New("WAV payload is not aligned to 16-bit frames")
	}
	if ch := binary.LittleEndian.Uint16(h[22:24]); ch != Channels {
		return 0, fmt.Errorf("unexpected channel count %d", ch)
	}
	if sr := binary.LittleEndian.Uint32(h[24:28]); sr != SampleRate {
		return 0, fmt.Errorf("unexpected sample rate %d", sr)
	}
	if bits := binary.LittleEndian.Uint16(h[34:36]); bits != BitsPerSample {
		return 0, fmt.Errorf("unexpected bit depth %d", bits)
	}
	return actual, nil
}
