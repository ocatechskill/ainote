package dictation

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ainote/ainote/core/internal/audio"
	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/stt"
)

type fakeSTT struct {
	mu          sync.Mutex
	calls       map[int]int
	prompts     map[int][]string
	requests    []stt.Request
	inflight    int
	maxInflight int
	handler     func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error)
}

func newFakeSTT(handler func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error)) *fakeSTT {
	return &fakeSTT{calls: map[int]int{}, prompts: map[int][]string{}, handler: handler}
}

func indexFromFilename(name string) int {
	name = strings.TrimSuffix(strings.TrimPrefix(name, "chunk-"), ".wav")
	n, err := strconv.Atoi(name)
	if err != nil {
		return -1
	}
	return n
}

func (f *fakeSTT) Transcribe(ctx context.Context, req stt.Request) (stt.Result, error) {
	idx := indexFromFilename(req.Filename)
	f.mu.Lock()
	f.calls[idx]++
	attempt := f.calls[idx]
	f.prompts[idx] = append(f.prompts[idx], req.Prompt)
	reqCopy := req
	reqCopy.Audio = append([]byte(nil), req.Audio...)
	f.requests = append(f.requests, reqCopy)
	f.inflight++
	if f.inflight > f.maxInflight {
		f.maxInflight = f.inflight
	}
	h := f.handler
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.inflight--
		f.mu.Unlock()
	}()
	if h == nil {
		return stt.Result{Text: fmt.Sprintf("text %d", idx)}, nil
	}
	return h(ctx, idx, attempt, req)
}

func (f *fakeSTT) callCount(idx int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[idx]
}

func (f *fakeSTT) promptsFor(idx int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.prompts[idx]...)
}

func (f *fakeSTT) maxConcurrent() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxInflight
}

func (f *fakeSTT) request(idx int) stt.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.requests {
		if indexFromFilename(r.Filename) == idx {
			return r
		}
	}
	return stt.Request{}
}

type schedulerRecorder struct {
	mu       sync.Mutex
	commits  []Commit
	failures []Failure
}

func (r *schedulerRecorder) onCommit(c Commit) {
	r.mu.Lock()
	r.commits = append(r.commits, c)
	r.mu.Unlock()
}

func (r *schedulerRecorder) onError(f Failure) {
	r.mu.Lock()
	r.failures = append(r.failures, f)
	r.mu.Unlock()
}

func (r *schedulerRecorder) commitTexts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.commits))
	for i, c := range r.commits {
		out[i] = c.Text
	}
	return out
}

func (r *schedulerRecorder) commitIndexes() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]int, len(r.commits))
	for i, c := range r.commits {
		out[i] = c.Index
	}
	return out
}

// testChunk returns a tiny chunk with unique PCM content. Timestamps are
// contiguous: chunk i covers [i*1000, (i+1)*1000) ms.
func testChunk(index int) Chunk {
	pcm := make([]byte, FrameBytes*2)
	for i := range pcm {
		pcm[i] = byte(index*37 + i*3 + 1)
	}
	return Chunk{
		Index:         index,
		StartMs:       int64(index) * 1000,
		EndMs:         int64(index+1) * 1000,
		SpeechStartMs: int64(index)*1000 + 100,
		SpeechEndMs:   int64(index)*1000 + 900,
		Reason:        ChunkReasonSilence,
		PCMBytes:      len(pcm),
		WAVBytes:      44 + len(pcm),
		PCM:           pcm,
		WAV:           audio.BuildCanonicalWAV(pcm),
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func waitScheduler(t *testing.T, s *Scheduler) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.Wait(ctx); err != nil {
		t.Fatalf("scheduler did not finish: %v", err)
	}
}

func TestSchedulerRequiresTranscriber(t *testing.T) {
	if s, err := NewScheduler(SchedulerConfig{}); err == nil || s != nil {
		t.Fatalf("NewScheduler without transcriber = %v, %v", s, err)
	}
}

func TestSchedulerOrderedCommitWithBoundedConcurrency(t *testing.T) {
	release0 := make(chan struct{})
	release1 := make(chan struct{})
	started := make(chan int, 8)

	fake := newFakeSTT(func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error) {
		started <- idx
		switch idx {
		case 0:
			<-release0
		case 1:
			<-release1
		}
		return stt.Result{Text: fmt.Sprintf("text %d", idx), Provider: "fake"}, nil
	})
	rec := &schedulerRecorder{}
	sched, err := NewScheduler(SchedulerConfig{
		Transcriber: fake,
		Model:       "whisper-large-v3-turbo",
		Language:    "en",
		BaseBackoff: time.Millisecond,
		OnCommit:    rec.onCommit,
		OnError:     rec.onError,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	for i := 0; i < 4; i++ {
		if err := sched.Enqueue(testChunk(i)); err != nil {
			t.Fatalf("Enqueue %d: %v", i, err)
		}
	}

	// Only Concurrency=2 chunks may be in flight at once.
	first := map[int]bool{}
	for i := 0; i < 2; i++ {
		select {
		case idx := <-started:
			first[idx] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for initial chunks; got %v", first)
		}
	}
	if !first[0] || !first[1] {
		t.Fatalf("initial started chunks = %v, want 0 and 1", first)
	}
	select {
	case idx := <-started:
		t.Fatalf("chunk %d started while chunks 0 and 1 still hold both slots", idx)
	case <-time.After(40 * time.Millisecond):
	}

	// Chunk 1 finishes first: its result must wait for chunk 0 (ordered commit)
	// and the freed slot must let chunk 2 start.
	close(release1)
	select {
	case idx := <-started:
		if idx != 2 {
			t.Fatalf("next started chunk = %d, want 2", idx)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("chunk 2 did not start after chunk 1 finished")
	}
	time.Sleep(25 * time.Millisecond)
	if got := rec.commitIndexes(); len(got) != 0 {
		t.Fatalf("commits leaked before chunk 0 finished: %v", got)
	}

	// Releasing chunk 0 commits 0 then 1 (and later 2, 3) in order.
	close(release0)
	sched.Close()
	waitScheduler(t, sched)

	if got, want := rec.commitIndexes(), []int{0, 1, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("commit order = %v, want %v", got, want)
	}
	if got, want := rec.commitTexts(), []string{"text 0", "text 1", "text 2", "text 3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("commit texts = %v, want %v", got, want)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.failures) != 0 {
		t.Fatalf("unexpected failures: %+v", rec.failures)
	}
	if fake.maxConcurrent() != 2 {
		t.Fatalf("max concurrent transcriptions = %d, want 2", fake.maxConcurrent())
	}
	for i, c := range rec.commits {
		if c.Index != i || c.Attempts != 1 || c.RawText != fmt.Sprintf("text %d", i) || c.Result.Provider != "fake" {
			t.Fatalf("commit %d = %+v", i, c)
		}
		if c.StartMs != int64(i)*1000 || c.EndMs != int64(i+1)*1000 || c.SpeechStartMs != int64(i)*1000+100 || c.SpeechEndMs != int64(i)*1000+900 || c.Reason != ChunkReasonSilence {
			t.Fatalf("commit %d lost chunk metadata: %+v", i, c)
		}
	}
	req := fake.request(0)
	if req.Model != "whisper-large-v3-turbo" || req.Language != "en" || req.Prompt != "" {
		t.Fatalf("request fields = model %q lang %q prompt %q", req.Model, req.Language, req.Prompt)
	}
	ch := testChunk(0)
	if !reflect.DeepEqual(req.Audio, ch.WAV) {
		t.Fatalf("request audio differs from chunk WAV (len %d vs %d)", len(req.Audio), len(ch.WAV))
	}
}

func TestSchedulerRetriesTransientErrorsInOrder(t *testing.T) {
	fake := newFakeSTT(func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error) {
		switch idx {
		case 0:
			if attempt <= 2 {
				return stt.Result{}, ipc.ErrDetails(ipc.CodeProviderUnavailable, "rate limited", stt.ErrorInfo{Code: "E_RATE_LIMIT", HTTP: 429})
			}
			return stt.Result{Text: "recovered"}, nil
		case 1:
			if attempt == 1 {
				return stt.Result{}, ipc.Err(ipc.CodeTimeout, "transcription request timed out")
			}
			return stt.Result{Text: "second"}, nil
		default:
			return stt.Result{}, ipc.ErrDetails(ipc.CodeProviderUnavailable, "invalid API key", stt.ErrorInfo{Code: "E_AUTH", HTTP: 401})
		}
	})
	rec := &schedulerRecorder{}
	sched, err := NewScheduler(SchedulerConfig{
		Transcriber: fake,
		Model:       "m",
		MaxRetries:  2,
		BaseBackoff: time.Millisecond,
		OnCommit:    rec.onCommit,
		OnError:     rec.onError,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := sched.Enqueue(testChunk(i)); err != nil {
			t.Fatalf("Enqueue %d: %v", i, err)
		}
	}
	sched.Close()
	waitScheduler(t, sched)

	if got := fake.callCount(0); got != 3 {
		t.Fatalf("chunk 0 attempts = %d, want 3", got)
	}
	if got := fake.callCount(1); got != 2 {
		t.Fatalf("chunk 1 attempts = %d, want 2", got)
	}
	if got := fake.callCount(2); got != 1 {
		t.Fatalf("non-retryable chunk 2 attempts = %d, want 1", got)
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.commits) != 2 {
		t.Fatalf("commits = %+v, want 2", rec.commits)
	}
	if rec.commits[0].Index != 0 || rec.commits[0].Text != "recovered" || rec.commits[0].Attempts != 3 {
		t.Fatalf("commit 0 = %+v", rec.commits[0])
	}
	if rec.commits[1].Index != 1 || rec.commits[1].Text != "second" || rec.commits[1].Attempts != 2 {
		t.Fatalf("commit 1 = %+v", rec.commits[1])
	}
	if len(rec.failures) != 1 {
		t.Fatalf("failures = %+v, want 1", rec.failures)
	}
	f := rec.failures[0]
	if f.Index != 2 || f.Attempts != 1 || f.Error != "invalid API key" || f.Err == nil {
		t.Fatalf("failure = %+v", f)
	}
	if f.StartMs != 2000 || f.EndMs != 3000 || f.Reason != ChunkReasonSilence {
		t.Fatalf("failure metadata = %+v", f)
	}
}

func TestSchedulerExhaustsRetries(t *testing.T) {
	fake := newFakeSTT(func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error) {
		return stt.Result{}, ipc.ErrDetails(ipc.CodeProviderUnavailable, "upstream down", stt.ErrorInfo{Code: "E_PROVIDER_UNAVAILABLE", HTTP: 503})
	})
	rec := &schedulerRecorder{}
	sched, err := NewScheduler(SchedulerConfig{
		Transcriber: fake,
		Model:       "m",
		MaxRetries:  2,
		BaseBackoff: time.Millisecond,
		OnCommit:    rec.onCommit,
		OnError:     rec.onError,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	if err := sched.Enqueue(testChunk(0)); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	sched.Close()
	waitScheduler(t, sched)

	if got := fake.callCount(0); got != 3 {
		t.Fatalf("attempts = %d, want 3 (1 + 2 retries)", got)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.commits) != 0 || len(rec.failures) != 1 {
		t.Fatalf("commits=%d failures=%d, want 0/1", len(rec.commits), len(rec.failures))
	}
	if rec.failures[0].Attempts != 3 || rec.failures[0].Error != "upstream down" {
		t.Fatalf("failure = %+v", rec.failures[0])
	}
}

func TestSchedulerNegativeMaxRetriesDisablesRetries(t *testing.T) {
	fake := newFakeSTT(func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error) {
		return stt.Result{}, ipc.Err(ipc.CodeTimeout, "timed out")
	})
	rec := &schedulerRecorder{}
	sched, err := NewScheduler(SchedulerConfig{
		Transcriber: fake,
		Model:       "m",
		MaxRetries:  -1,
		BaseBackoff: time.Millisecond,
		OnCommit:    rec.onCommit,
		OnError:     rec.onError,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	if err := sched.Enqueue(testChunk(0)); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	sched.Close()
	waitScheduler(t, sched)
	if got := fake.callCount(0); got != 1 {
		t.Fatalf("attempts = %d, want 1 with retries disabled", got)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.failures) != 1 || rec.failures[0].Attempts != 1 {
		t.Fatalf("failures = %+v", rec.failures)
	}
}

func TestSchedulerCancelDiscardsBufferedAndInFlightResults(t *testing.T) {
	started := make(chan int, 4)
	fake := newFakeSTT(func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error) {
		started <- idx
		if idx == 0 {
			<-ctx.Done()
			return stt.Result{}, ipc.Err(ipc.CodeBadRequest, "transcription cancelled")
		}
		return stt.Result{Text: "should not commit"}, nil
	})
	rec := &schedulerRecorder{}
	sched, err := NewScheduler(SchedulerConfig{
		Transcriber: fake,
		Model:       "m",
		Concurrency: 2,
		BaseBackoff: time.Millisecond,
		OnCommit:    rec.onCommit,
		OnError:     rec.onError,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := sched.Enqueue(testChunk(i)); err != nil {
			t.Fatalf("Enqueue %d: %v", i, err)
		}
	}
	seen := map[int]bool{}
	for len(seen) < 2 {
		select {
		case idx := <-started:
			seen[idx] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("chunks did not start; seen %v", seen)
		}
	}
	// Chunk 1 resolves immediately but is buffered waiting for chunk 0.
	waitFor(t, "chunk 1 result to be buffered", func() bool {
		sched.mu.Lock()
		defer sched.mu.Unlock()
		_, ok := sched.results[1]
		return ok
	})
	sched.Cancel()
	waitScheduler(t, sched)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.commits) != 0 || len(rec.failures) != 0 {
		t.Fatalf("cancel produced commits=%d failures=%d, want none", len(rec.commits), len(rec.failures))
	}
	if err := sched.Enqueue(testChunk(2)); !errors.Is(err, ErrSchedulerClosed) {
		t.Fatalf("Enqueue after Cancel = %v, want ErrSchedulerClosed", err)
	}
}

func TestSchedulerCancelInterruptsBackoff(t *testing.T) {
	firstCall := make(chan struct{}, 1)
	fake := newFakeSTT(func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error) {
		select {
		case firstCall <- struct{}{}:
		default:
		}
		return stt.Result{}, ipc.Err(ipc.CodeTimeout, "timed out")
	})
	rec := &schedulerRecorder{}
	sched, err := NewScheduler(SchedulerConfig{
		Transcriber: fake,
		Model:       "m",
		MaxRetries:  2,
		BaseBackoff: 10 * time.Second,
		MaxBackoff:  10 * time.Second,
		OnCommit:    rec.onCommit,
		OnError:     rec.onError,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	if err := sched.Enqueue(testChunk(0)); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	select {
	case <-firstCall:
	case <-time.After(2 * time.Second):
		t.Fatal("first attempt did not happen")
	}
	sched.Cancel()
	start := time.Now()
	waitScheduler(t, sched)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Cancel took %v to interrupt backoff", elapsed)
	}
	if got := fake.callCount(0); got != 1 {
		t.Fatalf("attempts after cancel = %d, want 1", got)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.commits) != 0 || len(rec.failures) != 0 {
		t.Fatalf("cancel during backoff produced commits=%d failures=%d", len(rec.commits), len(rec.failures))
	}
}

func TestSchedulerWaitRespectsContext(t *testing.T) {
	started := make(chan struct{}, 1)
	fake := newFakeSTT(func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error) {
		started <- struct{}{}
		<-ctx.Done()
		return stt.Result{}, ctx.Err()
	})
	rec := &schedulerRecorder{}
	sched, err := NewScheduler(SchedulerConfig{
		Transcriber: fake,
		Model:       "m",
		OnCommit:    rec.onCommit,
		OnError:     rec.onError,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	if err := sched.Enqueue(testChunk(0)); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("chunk did not start")
	}
	sched.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := sched.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait with short context = %v, want DeadlineExceeded", err)
	}
	sched.Cancel()
	waitScheduler(t, sched)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.commits) != 0 || len(rec.failures) != 0 {
		t.Fatalf("commits=%d failures=%d after cancel", len(rec.commits), len(rec.failures))
	}
}

func TestSchedulerDedupeOverlapCommits(t *testing.T) {
	texts := []string{
		"The quick brown fox.",
		"Brown, fox jumps over the lazy dog.",
		"the lazy dog again",
		"again", // no overlap with previous chunk: must not be deduped
		"again", // overlap and fully covered: no commit, no duplicate
	}
	fake := newFakeSTT(func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error) {
		return stt.Result{Text: texts[idx]}, nil
	})
	rec := &schedulerRecorder{}
	sched, err := NewScheduler(SchedulerConfig{
		Transcriber: fake,
		Model:       "m",
		Concurrency: 4,
		BaseBackoff: time.Millisecond,
		OnCommit:    rec.onCommit,
		OnError:     rec.onError,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	for i := 0; i < len(texts); i++ {
		ch := testChunk(i)
		if i == 1 || i == 2 || i == 4 {
			ch.OverlapMs = 400
		}
		if err := sched.Enqueue(ch); err != nil {
			t.Fatalf("Enqueue %d: %v", i, err)
		}
	}
	sched.Close()
	waitScheduler(t, sched)

	want := []string{"The quick brown fox.", "jumps over the lazy dog.", "again", "again"}
	if got := rec.commitTexts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("commit texts = %q, want %q", got, want)
	}
	if got := rec.commitIndexes(); !reflect.DeepEqual(got, []int{0, 1, 2, 3}) {
		t.Fatalf("commit indexes = %v, want [0 1 2 3]", got)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.commits[1].RawText != texts[1] || rec.commits[1].OverlapMs != 400 {
		t.Fatalf("raw text/overlap not preserved: %+v", rec.commits[1])
	}
	if len(rec.failures) != 0 {
		t.Fatalf("unexpected failures: %+v", rec.failures)
	}
}

func TestDedupeOverlapPrefix(t *testing.T) {
	cases := []struct {
		prev, next string
		want       string
	}{
		{"", "hello world", "hello world"},
		{"hello", "", ""},
		{"hello world", "world peace", "peace"},
		{"Hello, world!", "world, peace.", "peace."},
		{"one two three", "two three four five", "four five"},
		{"one two", "three four", "three four"},
		{"same", "same", ""},
		{"a b c d", "c d", ""},
		{"hello", "hello hello world", "hello world"},
		{"...", "hello", "hello"},
		{"first second", "  second   third  ", "third"},
	}
	for _, tc := range cases {
		if got := dedupeOverlapPrefix(tc.prev, tc.next); got != tc.want {
			t.Errorf("dedupeOverlapPrefix(%q, %q) = %q, want %q", tc.prev, tc.next, got, tc.want)
		}
	}
}

func TestSchedulerPromptChaining(t *testing.T) {
	texts := []string{
		"alpha beta gamma delta",
		"epsilon zeta eta theta",
		"iota kappa lambda",
	}
	fake := newFakeSTT(func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error) {
		return stt.Result{Text: texts[idx]}, nil
	})
	rec := &schedulerRecorder{}
	sched, err := NewScheduler(SchedulerConfig{
		Transcriber: fake,
		Model:       "whisper-large-v3-turbo",
		Language:    "en",
		Concurrency: 1, // deterministic: chunk i commits before chunk i+1 starts
		PromptChars: 20,
		OnCommit:    rec.onCommit,
		OnError:     rec.onError,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	for i := range texts {
		if err := sched.Enqueue(testChunk(i)); err != nil {
			t.Fatalf("Enqueue %d: %v", i, err)
		}
	}
	sched.Close()
	waitScheduler(t, sched)

	wantPrompts := []string{"", "beta gamma delta", "zeta eta theta"}
	for i, want := range wantPrompts {
		got := fake.promptsFor(i)
		if len(got) != 1 || got[0] != want {
			t.Errorf("chunk %d prompts = %q, want [%q]", i, got, want)
		}
		req := fake.request(i)
		if req.Model != "whisper-large-v3-turbo" || req.Language != "en" {
			t.Errorf("chunk %d model/lang = %q/%q", i, req.Model, req.Language)
		}
		if req.Filename != fmt.Sprintf("chunk-%04d.wav", i) {
			t.Errorf("chunk %d filename = %q", i, req.Filename)
		}
		if len(req.Prompt) > 20 {
			t.Errorf("chunk %d prompt len = %d, want <= 20", i, len(req.Prompt))
		}
	}

	// Disabling prompt chaining with a negative value sends no prompts at all.
	fake2 := newFakeSTT(func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error) {
		return stt.Result{Text: texts[idx]}, nil
	})
	sched2, err := NewScheduler(SchedulerConfig{
		Transcriber: fake2,
		Model:       "m",
		Concurrency: 1,
		PromptChars: -1,
		OnCommit:    rec.onCommit,
		OnError:     rec.onError,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := sched2.Enqueue(testChunk(i)); err != nil {
			t.Fatalf("Enqueue %d: %v", i, err)
		}
	}
	sched2.Close()
	waitScheduler(t, sched2)
	for i := 0; i < 2; i++ {
		if got := fake2.promptsFor(i); len(got) != 1 || got[0] != "" {
			t.Errorf("prompt chaining disabled: chunk %d prompts = %q", i, got)
		}
	}
}

func TestTailPrompt(t *testing.T) {
	cases := []struct {
		text string
		max  int
		want string
	}{
		{"", 10, ""},
		{"  hello   world  ", 100, "hello world"},
		{"one two three four", 10, "three four"},
		{"one two three four", 11, "three four"},
		{"one two three four", 4, "four"},
		{"supercalifragilistic", 5, "istic"},
		{"hello world", 0, ""},
		{"hello world", -3, ""},
	}
	for _, tc := range cases {
		if got := tailPrompt(tc.text, tc.max); got != tc.want {
			t.Errorf("tailPrompt(%q, %d) = %q, want %q", tc.text, tc.max, got, tc.want)
		}
	}
}

func TestSchedulerEnqueueValidation(t *testing.T) {
	fake := newFakeSTT(nil)
	rec := &schedulerRecorder{}
	sched, err := NewScheduler(SchedulerConfig{Transcriber: fake, Model: "m", OnCommit: rec.onCommit})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	if err := sched.Enqueue(Chunk{Index: 0}); !errors.Is(err, ErrEmptyChunk) {
		t.Fatalf("empty chunk error = %v, want ErrEmptyChunk", err)
	}
	if err := sched.Enqueue(testChunk(1)); !errors.Is(err, ErrOutOfOrderChunk) {
		t.Fatalf("first index 1 error = %v, want ErrOutOfOrderChunk", err)
	}
	if err := sched.Enqueue(testChunk(0)); err != nil {
		t.Fatalf("Enqueue 0: %v", err)
	}
	if err := sched.Enqueue(testChunk(0)); !errors.Is(err, ErrOutOfOrderChunk) {
		t.Fatalf("duplicate index 0 error = %v, want ErrOutOfOrderChunk", err)
	}
	if err := sched.Enqueue(testChunk(2)); !errors.Is(err, ErrOutOfOrderChunk) {
		t.Fatalf("skipped index error = %v, want ErrOutOfOrderChunk", err)
	}
	// A PCM-only chunk gets wrapped in a canonical WAV before transcription.
	pcmOnly := testChunk(1)
	pcmOnly.WAV = nil
	pcmOnly.WAVBytes = 0
	if err := sched.Enqueue(pcmOnly); err != nil {
		t.Fatalf("Enqueue PCM-only chunk: %v", err)
	}
	// TestChunk(1) has index 1, so the next expected index is 2.
	sched.Close()
	if err := sched.Enqueue(testChunk(2)); !errors.Is(err, ErrSchedulerClosed) {
		t.Fatalf("Enqueue after Close = %v, want ErrSchedulerClosed", err)
	}
	waitScheduler(t, sched)

	if got := rec.commitTexts(); !reflect.DeepEqual(got, []string{"text 0", "text 1"}) {
		t.Fatalf("commits = %v", got)
	}
	req := fake.request(1)
	if len(req.Audio) < 44 || string(req.Audio[:4]) != "RIFF" {
		t.Fatalf("PCM-only chunk was not wrapped in WAV (len %d)", len(req.Audio))
	}
	if !reflect.DeepEqual(req.Audio[44:], pcmOnly.PCM) {
		t.Fatalf("wrapped WAV payload mismatch")
	}
}

func TestIsTransientError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"plain error", errors.New("boom"), false},
		{"timeout", ipc.Err(ipc.CodeTimeout, "timed out"), true},
		{"provider unavailable (network)", ipc.Err(ipc.CodeProviderUnavailable, "dial tcp: refused"), true},
		{"bad request", ipc.Err(ipc.CodeBadRequest, "cancelled"), false},
		{"rate limit", ipc.ErrDetails(ipc.CodeProviderUnavailable, "slow down", stt.ErrorInfo{Code: "E_RATE_LIMIT", HTTP: 429}), true},
		{"5xx", ipc.ErrDetails(ipc.CodeProviderUnavailable, "bad gateway", stt.ErrorInfo{Code: "E_PROVIDER_UNAVAILABLE", HTTP: 502}), true},
		{"unknown 500 info", ipc.ErrDetails(ipc.CodeProviderUnavailable, "oops", stt.ErrorInfo{HTTP: 500}), true},
		{"auth", ipc.ErrDetails(ipc.CodeProviderUnavailable, "bad key", stt.ErrorInfo{Code: "E_AUTH", HTTP: 401}), false},
		{"quota", ipc.ErrDetails(ipc.CodeProviderUnavailable, "no credits", stt.ErrorInfo{Code: "E_QUOTA", HTTP: 402}), false},
		{"unsupported", ipc.ErrDetails(ipc.CodeUnsupported, "bad format", stt.ErrorInfo{Code: "E_UNSUPPORTED", HTTP: 400}), false},
		{"too large", ipc.ErrDetails(ipc.CodeFileTooLarge, "too big", stt.ErrorInfo{Code: "E_FILE_TOO_LARGE", HTTP: 413}), false},
		{"unknown 4xx info", ipc.ErrDetails(ipc.CodeProviderUnavailable, "nope", stt.ErrorInfo{Code: "E_OTHER", HTTP: 404}), false},
		{"pointer details", ipc.ErrDetails(ipc.CodeProviderUnavailable, "limited", &stt.ErrorInfo{Code: "E_RATE_LIMIT", HTTP: 429}), true},
	}
	for _, tc := range cases {
		if got := isTransientError(tc.err); got != tc.want {
			t.Errorf("%s: isTransientError = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestChunkerSchedulerEndToEnd(t *testing.T) {
	// Synthetic session: 300ms calibration silence, a 500ms utterance closed by
	// silence, then 2600ms of unbroken speech that forces overlapping cuts with
	// a 1s max chunk / 400ms overlap, then trailing silence.
	pcm := append(append(silencePCM(300), tonePCM(500, 0.15)...), silencePCM(900)...)
	pcm = append(pcm, tonePCM(2600, 0.15)...)
	pcm = append(pcm, silencePCM(900)...)

	chunker := mustChunker(t, ChunkerConfig{MaxChunkMs: 1000, OverlapMs: 400})
	chunks := append(feed(chunker, pcm, FrameBytes), chunker.Flush()...)
	if len(chunks) != 5 {
		t.Fatalf("chunker produced %d chunks, want 5: %+v", len(chunks), chunkSummaries(chunks))
	}

	// The fake provider transcribes the shared 400ms overlap in both requests;
	// the scheduler's suffix/prefix dedupe must keep only the new words.
	script := []string{"hello world", "one two", "two three four", "four five six", "six seven eight"}
	fake := newFakeSTT(func(ctx context.Context, idx, attempt int, req stt.Request) (stt.Result, error) {
		if idx < 0 || idx >= len(script) {
			return stt.Result{}, fmt.Errorf("unexpected chunk index %d", idx)
		}
		if len(req.Audio) != chunks[idx].WAVBytes {
			return stt.Result{}, fmt.Errorf("chunk %d audio size %d, want %d", idx, len(req.Audio), chunks[idx].WAVBytes)
		}
		return stt.Result{Text: script[idx]}, nil
	})
	rec := &schedulerRecorder{}
	sched, err := NewScheduler(SchedulerConfig{
		Transcriber: fake,
		Model:       "whisper-large-v3-turbo",
		Language:    "en",
		OnCommit:    rec.onCommit,
		OnError:     rec.onError,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	for _, ch := range chunks {
		if err := sched.Enqueue(ch); err != nil {
			t.Fatalf("Enqueue %d: %v", ch.Index, err)
		}
	}
	sched.Close()
	waitScheduler(t, sched)

	// The first chunk has no overlap with anything. Chunk 1 starts after chunk 0
	// ended (silence between them), so its text is not deduped. Chunks 2-4
	// overlap the previous chunk's 400ms tail and lose their repeated first word.
	want := []string{"hello world", "one two", "three four", "five six", "seven eight"}
	if got := rec.commitTexts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("committed texts = %q, want %q", got, want)
	}
	joined := strings.Join(rec.commitTexts(), " ")
	if wantJoined := "hello world one two three four five six seven eight"; joined != wantJoined {
		t.Fatalf("joined transcript = %q, want %q", joined, wantJoined)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.failures) != 0 {
		t.Fatalf("unexpected failures: %+v", rec.failures)
	}
	if len(rec.commits) != 5 {
		t.Fatalf("commits = %d, want 5 (each chunk committed once)", len(rec.commits))
	}
	for i, c := range rec.commits {
		if c.Index != i || c.StartMs != chunks[i].StartMs || c.EndMs != chunks[i].EndMs {
			t.Fatalf("commit %d = %+v, want chunk range %d..%d", i, c, chunks[i].StartMs, chunks[i].EndMs)
		}
	}
	if rec.commits[2].OverlapMs != 400 || rec.commits[3].OverlapMs != 400 || rec.commits[4].OverlapMs != 400 {
		t.Fatalf("forced chunks did not carry 400ms overlap: %+v", rec.commits)
	}
}
