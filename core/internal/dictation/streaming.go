package dictation

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/providerconfig"
	"github.com/coder/websocket"
)

// deepgramStreamer implements Streamer for Deepgram's WebSocket STT API.
type deepgramStreamer struct {
	providerCfg *providerconfig.Service
}

// NewDeepgramStreamer creates a streamer for Deepgram's WebSocket STT API.
func NewDeepgramStreamer(providerCfg *providerconfig.Service) streamer {
	return &deepgramStreamer{providerCfg: providerCfg}
}

func (d *deepgramStreamer) NewSession(cfg StreamConfig) (StreamSession, error) {
	return newDeepgramSession(cfg, d.providerCfg)
}

// deepgramSession is a streaming STT session using Deepgram's WebSocket API.
type deepgramSession struct {
	cfg   StreamConfig
	conn  *websocket.Conn

	mu        sync.Mutex
	closed    bool
	finalized bool

	onFinal   func(text string, startMs, endMs int64)
	onPartial func(text string)
	onError   func(err error)

	finalMu  sync.Mutex
	finalCond *sync.Cond
	finalDone bool
}

// newDeepgramSession creates a new Deepgram streaming STT session.
func newDeepgramSession(cfg StreamConfig, pc *providerconfig.Service) (*deepgramSession, error) {
	// Resolve API key
	apiKey := cfg.APIKey
	if apiKey == "" && pc != nil && cfg.ProviderID != "" {
		c, err := pc.Get(cfg.ProviderID)
		if err == nil && c.HasKey {
			k, err2 := pc.GetAPIKey(cfg.ProviderID)
			if err2 == nil {
				apiKey = k
			}
		}
	}
	if apiKey == "" {
		return nil, ipc.Err(ipc.CodeNoKey, "no API key configured for provider "+cfg.ProviderID)
	}

	// Build WebSocket URL with query params
	urlStr := cfg.BaseURL
	if urlStr == "" {
		urlStr = "wss://api.deepgram.com/v1/listen"
	}
	if !strings.Contains(urlStr, "?") {
		urlStr += "?"
	} else if !strings.HasSuffix(urlStr, "&") {
		urlStr += "&"
	}
	urlStr += "encoding=linear16&sample_rate=16000&channels=1"
	urlStr += "&interim_results=true&smart_format=true&punctuate=true"
	if cfg.ModelID != "" {
		urlStr += "&model=" + cfg.ModelID
	}
	if cfg.Language != "" {
		urlStr += "&language=" + cfg.Language
	}

	conn, _, err := websocket.Dial(context.Background(), urlStr, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization": []string{"Token " + apiKey},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("connect to deepgram websocket: %w", err)
	}

	sess := &deepgramSession{
		cfg:        cfg,
		conn:       conn,
		onFinal:    cfg.OnFinal,
		onPartial:  cfg.OnPartial,
		onError:    cfg.OnError,
		finalCond:  sync.NewCond(&sync.Mutex{}),
	}

	// Start the read loop
	go sess.readLoop()

	return sess, nil
}

// WritePCM sends PCM16 audio frames to the deepgram WebSocket.
// The slice must not be retained after WritePCM returns.
func (s *deepgramSession) WritePCM(pcm []byte) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrStreamClosed
	}
	if s.finalized {
		s.mu.Unlock()
		return ErrSessionFinalized
	}
	s.mu.Unlock()

	// Send in chunks of streamChunkBytes
	for i := 0; i < len(pcm); i += streamChunkBytes {
		end := i + streamChunkBytes
		if end > len(pcm) {
			end = len(pcm)
		}
		chunk := pcm[i:end]

		s.mu.Lock()
		if s.closed || s.finalized {
			s.mu.Unlock()
			if s.closed {
				return ErrStreamClosed
			}
			return ErrSessionFinalized
		}
		s.mu.Unlock()

		if err := s.conn.Write(context.Background(), websocket.MessageBinary, chunk); err != nil {
			s.mu.Lock()
			s.closed = true
			s.mu.Unlock()
			s.onError(fmt.Errorf("websocket write: %w", err))
			return err
		}
	}

	return nil
}

// Finalize signals that no more audio will be sent and waits for any
// remaining final results (bounded timeout).
func (s *deepgramSession) Finalize() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrStreamClosed
	}
	if s.finalized {
		s.mu.Unlock()
		return nil // already finalized
	}
	s.finalized = true
	s.mu.Unlock()

	// Close the WebSocket to signal end of audio. The server will send
	// final results before closing its end.
	if err := s.conn.Close(websocket.StatusNormalClosure, ""); err != nil {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.onError(fmt.Errorf("websocket close: %w", err))
		return err
	}

	// Wait for final results (bounded timeout)
	s.finalMu.Lock()
	done := make(chan struct{})
	go func() {
		s.finalCond.L.Lock()
		for !s.finalDone {
			s.finalCond.Wait()
		}
		s.finalCond.L.Unlock()
		close(done)
	}()

	select {
	case <-done:
		s.finalMu.Unlock()
		return nil
	case <-time.After(maxFinalWait):
		s.finalMu.Unlock()
		return fmt.Errorf("finalize timed out after %v", maxFinalWait)
	}
}

// Close aborts the session and releases all resources.
func (s *deepgramSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	if err := s.conn.Close(websocket.StatusNormalClosure, "client disconnect"); err != nil {
		return err
	}
	return nil
}

// readLoop reads messages from the WebSocket and dispatches them.
func (s *deepgramSession) readLoop() {
	defer func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.conn.Close(websocket.StatusNormalClosure, "reader done")
	}()

	for {
		_, data, err := s.conn.Read(context.Background())
		if err != nil {
			if websocket.CloseStatus(err) == websocket.StatusNormalClosure ||
				websocket.CloseStatus(err) == websocket.StatusGoingAway {
				return
			}
			s.mu.Lock()
			if !s.closed {
				s.onError(fmt.Errorf("websocket read: %w", err))
			}
			s.mu.Unlock()
			return
		}

		s.handleMessage(data)
	}
}

// handleMessage processes a WebSocket message from Deepgram.
func (s *deepgramSession) handleMessage(data []byte) {
	var evt struct {
		Type      string `json:"type"`
		Channel   string `json:"channel"`
		Duration  float64 `json:"duration"`
		Start     float64 `json:"start"`
		End       float64 `json:"end"`
		Alternatives []struct {
			Transcript string `json:"transcript"`
			Confidence float64 `json:"confidence"`
			Words []struct {
				Word  string  `json:"word"`
				Start float64 `json:"start"`
				End   float64 `json:"end"`
			} `json:"words"`
		} `json:"alternatives"`
		IsFinal     bool   `json:"is_final"`
		SpeechEnded bool   `json:"speech_ended"`
		Error       struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
		} `json:"error"`
	}

	if err := json.Unmarshal(data, &evt); err != nil {
		return // ignore unparseable messages
	}

	switch evt.Type {
	case "open":
		// Connection opened, nothing to do
	case "close":
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		return
	case "error":
		msg := evt.Error.Message
		if msg == "" {
			msg = "deepgram error"
		}
		s.mu.Lock()
		s.onError(fmt.Errorf("deepgram: %s", msg))
		s.mu.Unlock()
	case "results":
		if evt.IsFinal {
			// Final transcript
			var finalText string
			var startMs, endMs int64
			for _, alt := range evt.Alternatives {
				finalText += alt.Transcript
				if len(alt.Words) > 0 {
					if startMs == 0 {
						startMs = int64(alt.Words[0].Start * 1000)
					}
					endMs = int64(alt.Words[len(alt.Words)-1].End * 1000)
				}
			}
			finalText = strings.TrimSpace(finalText)
			if finalText != "" {
				s.mu.Lock()
				if s.onFinal != nil {
					s.onFinal(finalText, startMs, endMs)
				}
				s.mu.Unlock()
			}
		} else {
			// Interim transcript
			var interimText string
			for _, alt := range evt.Alternatives {
				interimText += alt.Transcript
			}
			interimText = strings.TrimSpace(interimText)
			if interimText != "" {
				s.mu.Lock()
				if s.onPartial != nil {
					s.onPartial(interimText)
				}
				s.mu.Unlock()
			}
		}
	}
}
