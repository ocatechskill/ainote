// Package filetranscribe handles importing an audio file and transcribing it
// as a background job via a configured STT provider. Results are persisted as
// a recording + transcript + segments, and a new note is created from the
// transcript text.
package filetranscribe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/logging"
	"github.com/ainote/ainote/core/internal/providercatalog"
	"github.com/ainote/ainote/core/internal/providerconfig"
	"github.com/ainote/ainote/core/internal/recording"
	"github.com/ainote/ainote/core/internal/store"
	"github.com/ainote/ainote/core/internal/stt"
)

// JobStatus is the status of a file transcription job.
type JobStatus string

const (
	JobStatusPending   JobStatus = "pending"
	JobStatusRunning   JobStatus = "running"
	JobStatusDone      JobStatus = "done"
	JobStatusError     JobStatus = "error"
	JobStatusCancelled JobStatus = "cancelled"
)

// Job is a file transcription job.
type Job struct {
	ID          string    `json:"id"`
	RecordingID string    `json:"recordingId"`
	NoteID      string    `json:"noteId,omitempty"`
	Status      JobStatus `json:"status"`
	ProviderID  string    `json:"providerId,omitempty"`
	ModelID     string    `json:"modelId,omitempty"`
	SourcePath  string    `json:"sourcePath,omitempty"`
	SourceSize  int64     `json:"sourceSize,omitempty"`
	Progress    int       `json:"progress"` // 0-100
	Stage       string    `json:"stage,omitempty"` // e.g. "splitting", "transcribing"
	Part        int       `json:"part,omitempty"`  // current part when splitting
	TotalParts  int       `json:"totalParts,omitempty"`
	Text        string    `json:"text,omitempty"`
	Error       string    `json:"error,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// EmitFunc sends a job event to the UI.
type EmitFunc func(event string, payload any)

// Service manages file transcription jobs.
type Service struct {
	mu          sync.Mutex
	jobs        map[string]*Job
	recordings  *store.RecordingRepository
	transcripts *store.TranscriptRepository
	notes       *store.NoteRepository
	recording   *recording.Service
	stt         *stt.Service
	providerCfg *providerconfig.Service
	emit        EmitFunc
	recDir      string
	now         func() time.Time

	cancelFns   map[string]context.CancelFunc
	cancelMu    sync.Mutex
}

// NewService creates a file transcription service.
func NewService(
	recordings *store.RecordingRepository,
	transcripts *store.TranscriptRepository,
	notes *store.NoteRepository,
	recordingSvc *recording.Service,
	sttSvc *stt.Service,
	providerCfg *providerconfig.Service,
	recDir string,
	emit EmitFunc,
) *Service {
	return &Service{
		jobs:        make(map[string]*Job),
		recordings:  recordings,
		transcripts: transcripts,
		notes:       notes,
		recording:   recordingSvc,
		stt:         sttSvc,
		providerCfg: providerCfg,
		emit:        emit,
		recDir:      recDir,
		now:         time.Now,
		cancelFns:   make(map[string]context.CancelFunc),
	}
}

// RunInput is the input for transcribe.file.
type RunInput struct {
	SourcePath string  `json:"sourcePath"`
	ProviderID string  `json:"providerId,omitempty"`
	ModelID    string  `json:"modelId,omitempty"`
	Language   string  `json:"language,omitempty"`
	NoteID     *string `json:"noteId,omitempty"`
}

// RunOutput is returned by transcribe.file.
type RunOutput struct {
	JobID string `json:"jobId"`
}

// JobEvent is emitted during a file transcription job.
type JobEvent struct {
	JobID     string    `json:"jobId"`
	Event     string    `json:"event"` // "progress", "done", "error"
	Progress  int       `json:"progress,omitempty"`
	Text      string    `json:"text,omitempty"`
	Error     string    `json:"error,omitempty"`
	Status    JobStatus `json:"status,omitempty"`
	Stage     string    `json:"stage,omitempty"` // e.g. "splitting", "transcribing"
	Part      int       `json:"part,omitempty"`  // current part when splitting
	TotalParts int      `json:"totalParts,omitempty"`
}

// ErrJobNotFound is returned when a job ID does not exist.
var ErrJobNotFound = errors.New("job not found")

// Run starts a file transcription job and returns the job ID.
func (s *Service) Run(ctx context.Context, in RunInput) (string, error) {
	sourcePath := strings.TrimSpace(in.SourcePath)
	if sourcePath == "" {
		return "", ipc.Err(ipc.CodeBadRequest, "sourcePath is required")
	}

	// Read the source file.
	data, err := os.ReadFile(sourcePath)
	if err != nil {
		return "", ipc.Err(ipc.CodeBadRequest, "read source file: "+logging.Redact(err.Error()))
	}
	if len(data) == 0 {
		return "", ipc.Err(ipc.CodeBadRequest, "source file is empty")
	}

	// Resolve the STT provider.
	target, err := s.resolveProvider(in.ProviderID, in.ModelID, in.Language)
	if err != nil {
		return "", err
	}

	limit := stt.LimitsFor(target.ProviderID).MaxUploadBytes
	if limit <= 0 {
		limit = 25 << 20
	}
	needsSplit := int64(len(data)) > limit

	jobID := uuid.NewString()
	now := s.now().UTC()

	if needsSplit {
		logging.Info("file transcription: file exceeds provider limit, will split jobId=%s bytes=%d limit=%d provider=%s",
			jobID, len(data), limit, target.ProviderID)
	}

	job := &Job{
		ID:         jobID,
		Status:     JobStatusPending,
		ProviderID: target.ProviderID,
		ModelID:    target.ModelID,
		SourcePath: sourcePath,
		SourceSize: int64(len(data)),
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	s.mu.Lock()
	s.jobs[jobID] = job
	s.mu.Unlock()

	// Run the job asynchronously.
	go func() {
		if err := s.runJob(ctx, jobID, job, data, target, in, needsSplit, limit); err != nil {
			logging.Warn("file transcription job failed jobId=%s error=%v", jobID, err)
		}
	}()

	return jobID, nil
}

func (s *Service) runJob(ctx context.Context, jobID string, job *Job, data []byte, target sttTarget, in RunInput, needsSplit bool, limit int64) error {
	s.mu.Lock()
	job.Status = JobStatusRunning
	job.Progress = 5
	job.UpdatedAt = s.now().UTC()
	s.mu.Unlock()
	s.emitProgress(jobID, 5, JobStatusRunning, "", 0, 0)

	// 1. Copy the source file into the recordings directory.
	destPath, err := s.copyToRecordings(data, filepath.Base(job.SourcePath))
	if err != nil {
		return s.failJob(jobID, ipc.CodeInternal, "copy audio: "+logging.Redact(err.Error()))
	}

	s.mu.Lock()
	job.Progress = 20
	job.UpdatedAt = s.now().UTC()
	s.mu.Unlock()
	s.emitProgress(jobID, 20, JobStatusRunning, "", 0, 0)

	// 2. Create the recording row.
	now := s.now().UTC()
	recID := uuid.NewString()
	rec := &store.Recording{
		ID:         recID,
		Kind:       store.RecordingKindImport,
		FilePath:   destPath,
		Mime:       "audio/wav",
		Bytes:      int64(len(data)),
		Status:     store.RecordingStatusTranscribing,
		ProviderID: &target.ProviderID,
		ModelID:    &target.ModelID,
		Language:   nilIfEmpty(in.Language),
		CreatedAt:  now.UTC().Format(time.RFC3339Nano),
	}
	if in.NoteID != nil {
		rec.NoteID = in.NoteID
	}
	if err := s.recordings.Create(rec); err != nil {
		os.Remove(destPath)
		return s.failJob(jobID, ipc.CodeInternal, "create recording: "+logging.Redact(err.Error()))
	}

	s.mu.Lock()
	job.RecordingID = recID
	job.Progress = 40
	job.UpdatedAt = s.now().UTC()
	s.mu.Unlock()
	s.emitProgress(jobID, 40, JobStatusRunning, "", 0, 0)

	// 3. Transcribe via STT.
	if needsSplit {
		s.mu.Lock()
		job.Stage = "splitting"
		job.Progress = 45
		job.UpdatedAt = s.now().UTC()
		s.mu.Unlock()
		s.emitProgress(jobID, 45, JobStatusRunning, "splitting", 0, 0)
		logging.Info("file transcription: splitting audio jobId=%s bytes=%d limit=%d", jobID, len(data), limit)
	}

	reqCtx, cancel := context.WithCancel(ctx)
	s.cancelMu.Lock()
	s.cancelFns[jobID] = cancel
	s.cancelMu.Unlock()

	res, err := target.Transcriber.Transcribe(reqCtx, stt.Request{
		Audio:    data,
		Filename: filepath.Base(job.SourcePath),
		Model:    target.ModelID,
		Language: target.Language,
	})
	s.cancelMu.Lock()
	delete(s.cancelFns, jobID)
	s.cancelMu.Unlock()

	if err != nil {
		code, msg := normalizeSTTError(err)
		return s.failJob(jobID, code, msg)
	}

	s.mu.Lock()
	job.Progress = 80
	job.Text = strings.TrimSpace(res.Text)
	job.UpdatedAt = s.now().UTC()
	s.mu.Unlock()
	s.emitProgress(jobID, 80, JobStatusRunning, "", 0, 0)

	// 4. Persist transcript + segments.
	language := target.Language
	if language == "" && res.Language != "" {
		language = res.Language
	}
	tr := &store.Transcript{
		ID:          uuid.NewString(),
		RecordingID: recID,
		ProviderID:  &target.ProviderID,
		ModelID:     &target.ModelID,
		Status:      store.TranscriptStatusDone,
	}
	if language != "" {
		l := language
		tr.Language = &l
	}
	if in.NoteID != nil {
		tr.NoteID = in.NoteID
	}
	if err := s.transcripts.Create(tr); err != nil {
		return s.failJob(jobID, ipc.CodeInternal, "save transcript: "+logging.Redact(err.Error()))
	}

	segments := buildSegments(tr.ID, res, job.Text)
	for _, seg := range segments {
		if err := s.transcripts.AppendSegment(seg); err != nil {
			logging.Warn("file transcription: append segment failed jobId=%s error=%v", jobID, err)
		}
	}

	s.mu.Lock()
	job.Progress = 95
	job.UpdatedAt = s.now().UTC()
	s.mu.Unlock()
	s.emitProgress(jobID, 95, JobStatusRunning, "", 0, 0)

	// 5. Finalize the recording row.
	endedAt := s.now().UTC().Format(time.RFC3339Nano)
	if err := s.recordings.Finalize(recID, int64(len(data)), 0, endedAt, store.RecordingStatusReady, ""); err != nil {
		logging.Warn("file transcription: finalize recording failed recordingId=%s error=%v", recID, err)
	}
	if err := s.recordings.SetStatus(recID, store.RecordingStatusReady); err != nil {
		logging.Warn("file transcription: mark recording ready failed recordingId=%s error=%v", recID, err)
	}

	// 6. Create or update the note.
	noteID := ""
	createdNote := false
	if in.NoteID != nil && *in.NoteID != "" {
		noteID = *in.NoteID
		// Append transcript to existing note.
		if err := s.appendToNote(noteID, filepath.Base(job.SourcePath), job.Text); err != nil {
			logging.Warn("file transcription: append to note failed noteId=%s error=%v", noteID, err)
		}
	} else {
		n := &store.Note{
			Title:       filepath.Base(job.SourcePath),
			ContentJSON: noteContentJSON(job.Text),
			PlainText:   job.Text,
		}
		if err := s.notes.Create(n); err != nil {
			return s.failJob(jobID, ipc.CodeInternal, "create note: "+logging.Redact(err.Error()))
		}
		noteID = n.ID
		createdNote = true
	}

	s.mu.Lock()
	job.NoteID = noteID
	job.Status = JobStatusDone
	job.Progress = 100
	job.UpdatedAt = s.now().UTC()
	s.mu.Unlock()

	s.emit("job.done", JobEvent{
		JobID:   jobID,
		Event:   "done",
		Progress: 100,
		Text:    job.Text,
		Status:  JobStatusDone,
	})
	logging.Info("file transcription job done jobId=%s recordingId=%s noteId=%s createdNote=%v textLen=%d",
		jobID, recID, noteID, createdNote, len(job.Text))
	return nil
}

// failJob marks a job as failed and emits an error event.
func (s *Service) failJob(jobID string, code string, msg string) error {
	s.mu.Lock()
	job, ok := s.jobs[jobID]
	if ok {
		job.Status = JobStatusError
		job.Error = msg
		job.UpdatedAt = s.now().UTC()
	}
	s.mu.Unlock()
	if !ok {
		return nil
	}
	s.emit("job.error", JobEvent{
		JobID:  jobID,
		Event:  "error",
		Error:  msg,
		Status: JobStatusError,
	})
	return ipc.Err(code, msg)
}

// Cancel cancels a running job.
func (s *Service) Cancel(jobID string) error {
	s.mu.Lock()
	job, ok := s.jobs[jobID]
	if !ok {
		s.mu.Unlock()
		return ErrJobNotFound
	}
	if job.Status == JobStatusDone || job.Status == JobStatusError || job.Status == JobStatusCancelled {
		s.mu.Unlock()
		return nil // already terminal
	}
	job.Status = JobStatusCancelled
	job.UpdatedAt = s.now().UTC()
	s.mu.Unlock()

	s.cancelMu.Lock()
	cancel, hasCancel := s.cancelFns[jobID]
	s.cancelMu.Unlock()
	if hasCancel {
		cancel()
	}

	s.emit("job.error", JobEvent{
		JobID:  jobID,
		Event:  "error",
		Error:  "cancelled",
		Status: JobStatusCancelled,
	})
	return nil
}

// Get returns a job by ID.
func (s *Service) Get(jobID string) (*Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job, ok := s.jobs[jobID]
	if !ok {
		return nil, ErrJobNotFound
	}
	return job, nil
}

// List returns all jobs.
func (s *Service) List() []*Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs := make([]*Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		jobs = append(jobs, j)
	}
	return jobs
}

// RegisterHandlers registers transcribe.file, jobs.get, jobs.cancel on the router.
func (s *Service) RegisterHandlers(router *ipc.Router) {
	router.Handle("transcribe.file", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var in RunInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid transcribe.file parameters")
		}
		jobID, err := s.Run(ctx, in)
		if err != nil {
			return nil, asIPCError(err)
		}
		return RunOutput{JobID: jobID}, nil
	})

	router.Handle("jobs.get", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			JobID string `json:"jobId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid jobs.get parameters")
		}
		if strings.TrimSpace(p.JobID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "jobId is required")
		}
		job, err := s.Get(p.JobID)
		if err != nil {
			if errors.Is(err, ErrJobNotFound) {
				return nil, ipc.Err(ipc.CodeNotFound, "job not found: "+p.JobID)
			}
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"job": job}, nil
	})

	router.Handle("jobs.cancel", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			JobID string `json:"jobId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid jobs.cancel parameters")
		}
		if strings.TrimSpace(p.JobID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "jobId is required")
		}
		if err := s.Cancel(p.JobID); err != nil {
			if errors.Is(err, ErrJobNotFound) {
				return nil, ipc.Err(ipc.CodeNotFound, "job not found: "+p.JobID)
			}
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"jobId": p.JobID, "cancelled": true}, nil
	})
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

type sttTarget struct {
	ProviderID  string
	ModelID     string
	Language    string
	Transcriber stt.Adapter
}

func (s *Service) resolveProvider(providerOverride, modelOverride, languageOverride string) (sttTarget, error) {
	if s.providerCfg == nil {
		return sttTarget{}, ipc.Err(ipc.CodeInternal, "provider config service is unavailable")
	}

	providerID := strings.ToLower(strings.TrimSpace(providerOverride))
	if providerID == "" {
		if r, err := s.providerCfg.GetTaskRoute("file_stt"); err == nil {
			providerID = strings.ToLower(strings.TrimSpace(r.ProviderID))
			if modelOverride == "" && r.ModelID != nil {
				modelOverride = strings.TrimSpace(*r.ModelID)
			}
		}
	}
	if providerID == "" {
		// First configured, enabled STT provider in priority order.
		for _, id := range stt.SupportedProviders {
			c, err := s.providerCfg.Get(id)
			if err != nil || !c.IsEnabled || !c.HasKey {
				continue
			}
			providerID = id
			break
		}
		if providerID == "" {
			return sttTarget{}, ipc.Err(ipc.CodeNoProvider, "No speech-to-text provider is configured for file transcription. Add one in Settings → Providers.")
		}
	}

	if !isSupportedSTTProvider(providerID) {
		return sttTarget{}, ipc.Err(ipc.CodeUnsupported, fmt.Sprintf("speech-to-text is not supported for provider %q in this release", providerID))
	}

	c, err := s.providerCfg.Get(providerID)
	if err != nil {
		if errors.Is(err, providerconfig.ErrNotFound) {
			return sttTarget{}, ipc.Err(ipc.CodeNoProvider, fmt.Sprintf("Provider %q is not configured. Add it in Settings → Providers.", providerID))
		}
		return sttTarget{}, ipc.Err(ipc.CodeInternal, "load provider config: "+logging.Redact(err.Error()))
	}
	if !c.IsEnabled {
		return sttTarget{}, ipc.Err(ipc.CodeNoProvider, fmt.Sprintf("Provider %q is disabled. Enable it in Settings → Providers.", providerID))
	}
	if !c.HasKey {
		return sttTarget{}, ipc.Err(ipc.CodeNoKey, fmt.Sprintf("No API key is configured for provider %q. Add a key in Settings → Providers.", providerID))
	}

	model := modelOverride
	if model == "" && c.STTModel != nil {
		model = strings.TrimSpace(*c.STTModel)
	}
	if model == "" {
		if preset := providercatalog.ByID(providerID); preset != nil && len(preset.STTModels) > 0 {
			model = preset.STTModels[0]
		}
	}
	if model == "" {
		return sttTarget{}, ipc.Err(ipc.CodeBadRequest, fmt.Sprintf("No speech-to-text model is set for provider %q.", providerID))
	}

	if s.stt == nil {
		return sttTarget{}, ipc.Err(ipc.CodeInternal, "speech-to-text service is unavailable")
	}

	tr, err := s.stt.Adapter(providerID)
	if err != nil {
		code, msg := normalizeSTTError(err)
		return sttTarget{}, ipc.Err(code, msg)
	}
	return sttTarget{ProviderID: providerID, ModelID: model, Language: strings.TrimSpace(languageOverride), Transcriber: tr}, nil}

func (s *Service) copyToRecordings(data []byte, fileName string) (string, error) {
	if err := os.MkdirAll(s.recDir, 0o700); err != nil {
		return "", err
	}
	id := uuid.NewString()
	ext := filepath.Ext(fileName)
	if ext == "" {
		ext = ".wav"
	}
	dest := filepath.Join(s.recDir, id+ext)
	if err := os.WriteFile(dest, data, 0o600); err != nil {
		return "", err
	}
	return dest, nil
}

func (s *Service) emitProgress(jobID string, progress int, status JobStatus, stage string, part, totalParts int) {
	s.mu.Lock()
	job, ok := s.jobs[jobID]
	if ok {
		job.Progress = progress
		job.Status = status
		job.Stage = stage
		job.Part = part
		job.TotalParts = totalParts
		job.UpdatedAt = s.now().UTC()
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	s.emit("job.progress", JobEvent{
		JobID:        jobID,
		Event:        "progress",
		Progress:     progress,
		Status:       status,
		Stage:        stage,
		Part:         part,
		TotalParts:   totalParts,
	})
}

func (s *Service) appendToNote(noteID, sourceName, text string) error {
	n, err := s.notes.Get(noteID)
	if err != nil {
		return err
	}
	heading := "Imported audio — " + sourceName
	plain := n.PlainText
	if plain == "" {
		plain = heading + "\n\n" + text
	} else {
		plain = plain + "\n\n" + heading + "\n\n" + text
	}
	n.PlainText = plain
	n.ContentJSON = noteContentJSON(plain)
	if err := s.notes.Update(n); err != nil {
		return err
	}
	return nil
}

func noteContentJSON(text string) string {
	doc := map[string]any{
		"type": "doc",
		"content": []map[string]any{
			{"type": "paragraph", "content": []map[string]any{{"type": "text", "text": text}}},
		},
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

func buildSegments(transcriptID string, res stt.Result, fullText string) []*store.TranscriptSegment {
	var out []*store.TranscriptSegment
	for _, s := range res.Segments {
		t := strings.TrimSpace(s.Text)
		if t == "" {
			continue
		}
		out = append(out, &store.TranscriptSegment{
			TranscriptID: transcriptID,
			StartMs:      int64(s.Start * 1000),
			EndMs:        int64(s.End * 1000),
			Text:         t,
			IsFinal:      true,
			Source:       store.SegmentSourceBatch,
		})
	}
	if len(out) == 0 && fullText != "" {
		out = append(out, &store.TranscriptSegment{
			TranscriptID: transcriptID,
			StartMs:      0,
			EndMs:        res.DurationMs,
			Text:         fullText,
			IsFinal:      true,
			Source:       store.SegmentSourceBatch,
		})
	}
	return out
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func isSupportedSTTProvider(providerID string) bool {
	for _, id := range stt.SupportedProviders {
		if strings.EqualFold(id, providerID) {
			return true
		}
	}
	return false
}

// normalizeSTTError maps adapter errors to IPC codes.
func normalizeSTTError(err error) (string, string) {
	var ie *ipc.Error
	if errors.As(err, &ie) {
		return ie.Code, ie.Message
	}
	return ipc.CodeInternal, logging.Redact(err.Error())
}

func asIPCError(err error) *ipc.Error {
	var ie *ipc.Error
	if errors.As(err, &ie) {
		return ie
	}
	return ipc.Err(ipc.CodeInternal, logging.Redact(err.Error()))
}
