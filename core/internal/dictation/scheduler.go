package dictation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ainote/ainote/core/internal/audio"
	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/stt"
)

// Transcriber is the subset of stt.Adapter the scheduler needs. Tests use a
// fake implementation to exercise ordering, retries and cancellation.
type Transcriber interface {
	Transcribe(ctx context.Context, req stt.Request) (stt.Result, error)
}

// Scheduler defaults.
const (
	DefaultConcurrency = 2
	DefaultMaxRetries  = 2
	DefaultBaseBackoff = 500 * time.Millisecond
	DefaultMaxBackoff  = 5 * time.Second
	DefaultPromptChars = 600
)

var (
	// ErrSchedulerClosed is returned by Enqueue after Close or Cancel.
	ErrSchedulerClosed = errors.New("dictation scheduler is closed")
	// ErrOutOfOrderChunk is returned by Enqueue when a chunk index is not the
	// next expected index (duplicate, skipped, or negative).
	ErrOutOfOrderChunk = errors.New("dictation scheduler: chunk index out of order")
	// ErrEmptyChunk is returned by Enqueue when a chunk carries no audio.
	ErrEmptyChunk = errors.New("dictation scheduler: chunk has no audio")
)

// SchedulerConfig configures a Scheduler. Zero numeric fields take the
// documented defaults; negative values disable the feature where noted.
type SchedulerConfig struct {
	// Transcriber performs the actual batch transcription.
	Transcriber Transcriber
	// Model and Language are passed to every STT request.
	Model    string
	Language string
	// Concurrency bounds in-flight transcription requests (default 2).
	Concurrency int
	// MaxRetries is the number of retries after a transient failure (default 2;
	// negative disables retries).
	MaxRetries int
	// BaseBackoff is the delay before the first retry; it doubles per retry and
	// is capped at MaxBackoff (default 500ms / 5s).
	BaseBackoff time.Duration
	MaxBackoff  time.Duration
	// PromptChars is how many trailing characters of the last committed text
	// are sent as the next request's prompt (default 600; negative disables
	// prompt chaining).
	PromptChars int
	// OnCommit is called in chunk order, at most once per chunk, for every
	// chunk whose (deduped) text is non-empty.
	OnCommit func(Commit)
	// OnError is called in chunk order when a chunk fails permanently (after
	// retries or on a non-retryable error).
	OnError func(Failure)
}

// Commit is an ordered, deduplicated chunk result ready to append to the note.
type Commit struct {
	Index         int         `json:"index"`
	Text          string      `json:"text"`
	RawText       string      `json:"rawText"`
	StartMs       int64       `json:"startMs"`
	EndMs         int64       `json:"endMs"`
	SpeechStartMs int64       `json:"speechStartMs"`
	SpeechEndMs   int64       `json:"speechEndMs"`
	Reason        ChunkReason `json:"reason"`
	OverlapMs     int64       `json:"overlapMs,omitempty"`
	Attempts      int         `json:"attempts"`
	Result        stt.Result  `json:"result"`
}

// Failure describes a chunk that could not be transcribed.
type Failure struct {
	Index    int         `json:"index"`
	StartMs  int64       `json:"startMs"`
	EndMs    int64       `json:"endMs"`
	Reason   ChunkReason `json:"reason"`
	Attempts int         `json:"attempts"`
	Err      error       `json:"-"`
	Error    string      `json:"error"`
}

// Scheduler transcribes chunks with bounded concurrency, retries transient
// errors with exponential backoff, and commits results strictly in chunk order.
// It is safe for concurrent use by the capture loop (Enqueue) and callers
// (Close/Cancel/Wait).
type Scheduler struct {
	cfg    SchedulerConfig
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// commitMu serializes ordered commit processing and guarantees callbacks
	// see chunks in index order even when several workers finish together.
	commitMu sync.Mutex

	mu          sync.Mutex
	cond        *sync.Cond
	queue       []Chunk
	workers     bool
	closed      bool
	cancelled   bool
	nextEnqueue int
	nextCommit  int
	results     map[int]resolvedChunk
	lastText    string
	// lastEndMs is the end timestamp of the last successfully transcribed
	// chunk; chunks starting before it overlap previously committed audio.
	lastEndMs int64
}

type resolvedChunk struct {
	chunk    Chunk
	result   stt.Result
	attempts int
	err      error
}

// NewScheduler validates cfg and returns a ready scheduler.
func NewScheduler(cfg SchedulerConfig) (*Scheduler, error) {
	if cfg.Transcriber == nil {
		return nil, errors.New("dictation scheduler: transcriber is required")
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = DefaultConcurrency
	}
	if cfg.MaxRetries == 0 {
		cfg.MaxRetries = DefaultMaxRetries
	}
	if cfg.MaxRetries < 0 {
		cfg.MaxRetries = 0
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = DefaultBaseBackoff
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = DefaultMaxBackoff
	}
	if cfg.MaxBackoff < cfg.BaseBackoff {
		cfg.MaxBackoff = cfg.BaseBackoff
	}
	if cfg.PromptChars == 0 {
		cfg.PromptChars = DefaultPromptChars
	}
	if cfg.PromptChars < 0 {
		cfg.PromptChars = 0
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Scheduler{
		cfg:     cfg,
		ctx:     ctx,
		cancel:  cancel,
		results: make(map[int]resolvedChunk),
	}
	s.cond = sync.NewCond(&s.mu)
	return s, nil
}

// Enqueue schedules a chunk for transcription. Chunks must be enqueued in
// increasing index order starting at 0 and before Close/Cancel.
func (s *Scheduler) Enqueue(ch Chunk) error {
	if len(ch.WAV) == 0 && len(ch.PCM) == 0 {
		return ErrEmptyChunk
	}
	if len(ch.WAV) == 0 {
		ch.WAV = audio.BuildCanonicalWAV(ch.PCM)
	}
	s.mu.Lock()
	if s.closed || s.cancelled {
		s.mu.Unlock()
		return ErrSchedulerClosed
	}
	if ch.Index != s.nextEnqueue {
		s.mu.Unlock()
		return fmt.Errorf("%w: got index %d, want %d", ErrOutOfOrderChunk, ch.Index, s.nextEnqueue)
	}
	s.nextEnqueue++
	s.wg.Add(1)
	s.queue = append(s.queue, ch)
	if !s.workers {
		// Workers are started lazily so an unused scheduler holds no goroutines.
		// Tasks are popped from the head of the queue, which keeps start order
		// FIFO and limits in-flight transcriptions to Concurrency.
		s.workers = true
		for i := 0; i < s.cfg.Concurrency; i++ {
			go s.worker()
		}
	}
	s.cond.Signal()
	s.mu.Unlock()
	return nil
}

// Close stops accepting new chunks. Already enqueued chunks keep running;
// call Wait to block until every chunk has been committed or failed.
func (s *Scheduler) Close() {
	s.mu.Lock()
	s.closed = true
	s.cond.Broadcast()
	s.mu.Unlock()
}

// Cancel aborts all pending and in-flight transcriptions. Results that have not
// been committed yet are discarded. Call Wait to ensure workers have stopped.
func (s *Scheduler) Cancel() {
	s.mu.Lock()
	if !s.cancelled {
		s.cancelled = true
		s.cancel()
		for range s.queue {
			s.wg.Done()
		}
		s.queue = nil
		s.cond.Broadcast()
	}
	s.mu.Unlock()
}

// Wait blocks until every enqueued chunk has been resolved (or aborted by
// Cancel) or ctx is done, whichever comes first.
func (s *Scheduler) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// CloseAndWait calls Close and then waits for all chunks to resolve.
func (s *Scheduler) CloseAndWait(ctx context.Context) error {
	s.Close()
	return s.Wait(ctx)
}

// worker pops chunks in enqueue order and transcribes them one at a time.
// There are Concurrency workers, so at most that many requests are in flight.
func (s *Scheduler) worker() {
	for {
		s.mu.Lock()
		for len(s.queue) == 0 && !s.closed && !s.cancelled {
			s.cond.Wait()
		}
		if s.cancelled {
			s.mu.Unlock()
			return
		}
		if len(s.queue) == 0 {
			// Queue is drained and Close has been called.
			s.mu.Unlock()
			return
		}
		ch := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()

		s.transcribe(ch)
		s.wg.Done()
	}
}

func (s *Scheduler) transcribe(ch Chunk) {
	attempts := 0
	for {
		attempts++
		req := stt.Request{
			Audio:    ch.WAV,
			Filename: chunkFilename(ch.Index),
			Model:    s.cfg.Model,
			Language: s.cfg.Language,
			Prompt:   s.promptFor(),
		}
		res, err := s.cfg.Transcriber.Transcribe(s.ctx, req)
		if err == nil {
			if s.ctx.Err() != nil {
				return
			}
			s.resolve(resolvedChunk{chunk: ch, result: res, attempts: attempts})
			return
		}
		if s.ctx.Err() != nil {
			// Cancelled by the caller: neither commit nor report an error.
			return
		}
		if attempts > s.cfg.MaxRetries || !isTransientError(err) {
			s.resolve(resolvedChunk{chunk: ch, attempts: attempts, err: err})
			return
		}
		if !s.sleepBackoff(attempts) {
			return
		}
	}
}

// sleepBackoff waits BaseBackoff*2^(retry-1), capped at MaxBackoff. It returns
// false if the scheduler was cancelled while waiting.
func (s *Scheduler) sleepBackoff(retry int) bool {
	delay := s.cfg.BaseBackoff
	for i := 1; i < retry && delay < s.cfg.MaxBackoff; i++ {
		delay *= 2
	}
	if delay > s.cfg.MaxBackoff {
		delay = s.cfg.MaxBackoff
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-s.ctx.Done():
		return false
	}
}

func (s *Scheduler) promptFor() string {
	if s.cfg.PromptChars <= 0 {
		return ""
	}
	s.mu.Lock()
	text := s.lastText
	s.mu.Unlock()
	return tailPrompt(text, s.cfg.PromptChars)
}

// resolve stores a finished chunk and commits every contiguous prefix of
// resolved chunks in order.
func (s *Scheduler) resolve(r resolvedChunk) {
	s.commitMu.Lock()
	defer s.commitMu.Unlock()

	s.mu.Lock()
	if s.cancelled {
		s.mu.Unlock()
		return
	}
	s.results[r.chunk.Index] = r
	var ready []resolvedChunk
	for {
		next, ok := s.results[s.nextCommit]
		if !ok {
			break
		}
		delete(s.results, s.nextCommit)
		s.nextCommit++
		ready = append(ready, next)
	}
	s.mu.Unlock()

	for _, item := range ready {
		if item.err != nil {
			if s.cfg.OnError != nil {
				msg := item.err.Error()
				var ie *ipc.Error
				if errors.As(item.err, &ie) {
					msg = ie.Message
				}
				s.cfg.OnError(Failure{
					Index:    item.chunk.Index,
					StartMs:  item.chunk.StartMs,
					EndMs:    item.chunk.EndMs,
					Reason:   item.chunk.Reason,
					Attempts: item.attempts,
					Err:      item.err,
					Error:    msg,
				})
			}
			continue
		}

		raw := strings.TrimSpace(item.result.Text)
		s.mu.Lock()
		prev := s.lastText
		overlaps := item.chunk.OverlapMs > 0 || (prev != "" && item.chunk.StartMs < s.lastEndMs)
		s.mu.Unlock()

		text := raw
		if overlaps && prev != "" {
			text = dedupeOverlapPrefix(prev, raw)
		}
		s.mu.Lock()
		if text != "" {
			if s.lastText == "" {
				s.lastText = text
			} else {
				s.lastText = s.lastText + " " + text
			}
		}
		if item.chunk.EndMs > s.lastEndMs {
			s.lastEndMs = item.chunk.EndMs
		}
		s.mu.Unlock()
		if s.cfg.OnCommit != nil && text != "" {
			s.cfg.OnCommit(Commit{
				Index:         item.chunk.Index,
				Text:          text,
				RawText:       raw,
				StartMs:       item.chunk.StartMs,
				EndMs:         item.chunk.EndMs,
				SpeechStartMs: item.chunk.SpeechStartMs,
				SpeechEndMs:   item.chunk.SpeechEndMs,
				Reason:        item.chunk.Reason,
				OverlapMs:     item.chunk.OverlapMs,
				Attempts:      item.attempts,
				Result:        item.result,
			})
		}
	}
}

func chunkFilename(index int) string {
	return fmt.Sprintf("chunk-%04d.wav", index)
}

// isTransientError reports whether an STT error is worth retrying: network
// failures, timeouts, 429 rate limits and 5xx/transient provider errors.
// Auth, quota, unsupported-input and bad-request errors are permanent.
func isTransientError(err error) bool {
	if err == nil {
		return false
	}
	var ie *ipc.Error
	if !errors.As(err, &ie) {
		return false
	}
	var info stt.ErrorInfo
	var haveInfo bool
	switch d := ie.Details.(type) {
	case stt.ErrorInfo:
		info, haveInfo = d, true
	case *stt.ErrorInfo:
		if d != nil {
			info, haveInfo = *d, true
		}
	}
	if haveInfo {
		switch info.Code {
		case "E_RATE_LIMIT", "E_PROVIDER_UNAVAILABLE":
			return true
		case "E_AUTH", "E_QUOTA", "E_UNSUPPORTED", "E_FILE_TOO_LARGE", "E_BAD_REQUEST":
			return false
		}
		if info.HTTP == httpStatusTooManyRequests || info.HTTP >= 500 {
			return true
		}
		if info.HTTP >= 400 && info.HTTP < 500 {
			return false
		}
	}
	switch ie.Code {
	case ipc.CodeTimeout, ipc.CodeProviderUnavailable:
		return true
	default:
		return false
	}
}

const httpStatusTooManyRequests = 429

// tailPrompt returns up to maxChars trailing characters of text, starting at a
// word boundary when one is available inside the window.
func tailPrompt(text string, maxChars int) string {
	text = strings.Join(strings.Fields(text), " ")
	if maxChars <= 0 || text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= maxChars {
		return text
	}
	start := len(runes) - maxChars
	tail := string(runes[start:])
	// If the window begins in the middle of a word, drop that partial word so
	// the prompt does not start mid-word.
	if start > 0 && !unicode.IsSpace(runes[start-1]) {
		if i := strings.IndexFunc(tail, unicode.IsSpace); i >= 0 {
			rest := strings.TrimLeftFunc(tail[i:], unicode.IsSpace)
			if rest != "" {
				return rest
			}
		}
	}
	return strings.TrimSpace(tail)
}

// dedupeOverlapPrefix removes the leading words of next that repeat the
// trailing words of prev, which happens when a forced chunk cut overlaps the
// previous chunk by 400 ms and the STT provider transcribes the shared speech
// in both requests. It reuses audio.MergeOverlap (case- and punctuation-
// insensitive longest suffix/prefix word match) and returns only the new
// suffix, or "" when the whole chunk was already covered by prev.
func dedupeOverlapPrefix(prev, next string) string {
	prev = strings.TrimSpace(prev)
	next = strings.TrimSpace(next)
	if prev == "" || next == "" {
		return next
	}
	merged := audio.MergeOverlap(prev, next)
	if !strings.HasPrefix(merged, prev) {
		return next
	}
	return strings.TrimSpace(strings.TrimPrefix(merged, prev))
}
