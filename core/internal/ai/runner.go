package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ainote/ainote/core/internal/chat"
	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/models"
	"github.com/ainote/ainote/core/internal/providerconfig"
)

// ErrJobNotFound is returned when a job ID does not exist.
var ErrJobNotFound = errors.New("job not found")

// ErrJobCancelled is returned when a job is cancelled.
var ErrJobCancelled = errors.New("job cancelled")

// JobStatus is the status of an AI job.
type JobStatus string

const (
	JobStatusPending   JobStatus = "pending"
	JobStatusRunning   JobStatus = "running"
	JobStatusDone      JobStatus = "done"
	JobStatusError     JobStatus = "error"
	JobStatusCancelled JobStatus = "cancelled"
)

// Action is the type of AI action.
type Action string

const (
	ActionPolish      Action = "polish"
	ActionSummarize   Action = "summarize"
	ActionActionItems Action = "action_items"
	ActionContinue    Action = "continue"
	ActionTranslate   Action = "translate"
	ActionCustom      Action = "custom"
)

// Job is an AI job.
type Job struct {
	ID        string    `json:"id"`
	Action    Action    `json:"action"`
	Status    JobStatus `json:"status"`
	Prompt    string    `json:"prompt"`
	Model     string    `json:"model,omitempty"`
	Result    string    `json:"result,omitempty"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Provider  string    `json:"provider,omitempty"`
}

// JobEvent is an event emitted during a job.
type JobEvent struct {
	JobID  string    `json:"jobId"`
	Event  string    `json:"event"` // "delta", "done", "error"
	Delta  string    `json:"delta,omitempty"`
	Result string    `json:"result,omitempty"`
	Error  string    `json:"error,omitempty"`
	Status JobStatus `json:"status,omitempty"`
}

// EmitFunc sends an AI event to the UI via the extension event bus.
type EmitFunc func(event string, payload any)

// Runner runs AI jobs using chat adapters.
type Runner struct {
	mu          sync.Mutex
	jobs        map[string]*Job
	adapters    map[string]chat.Adapter
	cancelFns   map[string]context.CancelFunc
	emit        EmitFunc
	modelSvc    *models.Service
	providerCfg *providerconfig.Service
}

// New creates a Runner.
func New(emit EmitFunc, modelSvc *models.Service, providerCfg *providerconfig.Service) *Runner {
	return &Runner{
		jobs:        make(map[string]*Job),
		adapters:    make(map[string]chat.Adapter),
		cancelFns:   make(map[string]context.CancelFunc),
		emit:        emit,
		modelSvc:    modelSvc,
		providerCfg: providerCfg,
	}
}

// getOrCreateAdapter returns a chat adapter for the given provider, creating
// it if necessary.
func (r *Runner) getOrCreateAdapter(providerID string) (chat.Adapter, error) {
	r.mu.Lock()
	if a, ok := r.adapters[providerID]; ok {
		r.mu.Unlock()
		return a, nil
	}
	r.mu.Unlock()

	cfg, err := r.providerCfg.Get(providerID)
	if err != nil {
		return nil, fmt.Errorf("get provider config: %w", err)
	}

	var a chat.Adapter
	switch providerID {
	case "anthropic":
		a, err = chat.NewAnthropicChatAdapter(providerID, *cfg, r.providerCfg)
	default:
		a, err = chat.NewOpenAIChatAdapter(providerID, *cfg, r.providerCfg)
	}
	if err != nil {
		return nil, err
	}
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	r.adapters[providerID] = a
	r.mu.Unlock()
	return a, nil
}

// Run starts an AI job and returns the job ID. The job runs asynchronously
// and emits events via the extension event bus.
func (r *Runner) Run(action Action, provider, model, text, language string) (string, error) {
	// Build the prompt.
	var tmpl string
	var vars map[string]string
	switch action {
	case ActionPolish:
		tmpl = Polish
		vars = map[string]string{"TEXT": text}
	case ActionSummarize:
		tmpl = Summarize
		vars = map[string]string{"TEXT": text}
	case ActionActionItems:
		tmpl = ActionItems
		vars = map[string]string{"TEXT": text}
	case ActionContinue:
		tmpl = Continue
		vars = map[string]string{"TEXT": text}
	case ActionTranslate:
		tmpl = Translate
		vars = map[string]string{"TEXT": text, "LANGUAGE": language}
	case ActionCustom:
		tmpl = text
		vars = map[string]string{}
	default:
		return "", fmt.Errorf("unknown action: %s", action)
	}
	prompt := Render(tmpl, vars)

	jobID := uuid.NewString()
	now := time.Now().UTC()
	job := &Job{
		ID:        jobID,
		Action:    action,
		Status:    JobStatusPending,
		Prompt:    prompt,
		Model:     model,
		Provider:  provider,
		CreatedAt: now,
		UpdatedAt: now,
	}

	r.mu.Lock()
	r.jobs[jobID] = job
	r.mu.Unlock()

	// Validate the model.
	if _, err := r.modelSvc.Validate(context.Background(), provider, model); err != nil {
		r.setStatus(jobID, JobStatusError, "", err.Error())
		return jobID, nil
	}

	// Get the adapter.
	adapter, err := r.getOrCreateAdapter(provider)
	if err != nil {
		r.setStatus(jobID, JobStatusError, "", err.Error())
		return jobID, nil
	}

	// Create a cancellable context.
	ctx, cancel := context.WithCancel(context.Background())
	r.mu.Lock()
	r.cancelFns[jobID] = cancel
	r.mu.Unlock()

	// Run the job in a goroutine.
	go func() {
		defer func() {
			r.mu.Lock()
			delete(r.cancelFns, jobID)
			r.mu.Unlock()
		}()

		r.setStatus(jobID, JobStatusRunning, "", "")

		req := chat.ChatRequest{
			Model: model,
			Messages: []chat.ChatMessage{
				{Role: "user", Content: prompt},
			},
			Stream:      true,
			MaxTokens:   2000,
			Temperature: 0.7,
		}

		var result string
		onDelta := func(delta string) {
			result += delta
			r.setStatus(jobID, JobStatusRunning, result, "")
			if r.emit != nil {
				r.emit("ai.delta", JobEvent{
					JobID:  jobID,
					Event:  "delta",
					Delta:  delta,
					Status: JobStatusRunning,
				})
			}
		}

		res, err := adapter.CompleteStream(ctx, req, onDelta)
		if err != nil {
			if errors.Is(err, chat.ErrStreamClosed) || errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				r.setStatus(jobID, JobStatusCancelled, result, "cancelled")
				if r.emit != nil {
					r.emit("ai.error", JobEvent{
						JobID:  jobID,
						Event:  "error",
						Error:  "cancelled",
						Status: JobStatusCancelled,
					})
				}
				return
			}
			r.setStatus(jobID, JobStatusError, result, err.Error())
			if r.emit != nil {
				r.emit("ai.error", JobEvent{
					JobID:  jobID,
					Event:  "error",
					Error:  err.Error(),
					Status: JobStatusError,
				})
			}
			return
		}

		r.setStatus(jobID, JobStatusDone, res.Text, "")
		if r.emit != nil {
			r.emit("ai.done", JobEvent{
				JobID:  jobID,
				Event:  "done",
				Result: res.Text,
				Status: JobStatusDone,
			})
		}
	}()

	return jobID, nil
}

// Cancel cancels a running job.
func (r *Runner) Cancel(jobID string) error {
	r.mu.Lock()
	cancel, ok := r.cancelFns[jobID]
	r.mu.Unlock()
	if !ok {
		return ErrJobNotFound
	}
	cancel()
	return nil
}

// Get returns a job by ID.
func (r *Runner) Get(jobID string) (*Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	job, ok := r.jobs[jobID]
	if !ok {
		return nil, ErrJobNotFound
	}
	return job, nil
}

// List returns all jobs.
func (r *Runner) List() []*Job {
	r.mu.Lock()
	defer r.mu.Unlock()
	jobs := make([]*Job, 0, len(r.jobs))
	for _, j := range r.jobs {
		jobs = append(jobs, j)
	}
	return jobs
}

func (r *Runner) setStatus(jobID string, status JobStatus, result, errMsg string) {
	r.mu.Lock()
	job, ok := r.jobs[jobID]
	if ok {
		job.Status = status
		job.Result = result
		job.Error = errMsg
		job.UpdatedAt = time.Now().UTC()
	}
	r.mu.Unlock()
}

// IPC handlers ---------------------------------------------------------------

// runInput is the input for ai.run.
type runInput struct {
	Action   string `json:"action"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Text     string `json:"text"`
	Language string `json:"language,omitempty"`
}

// cancelInput is the input for ai.cancel.
type cancelInput struct {
	JobID string `json:"jobId"`
}

// jobIDInput is the input for ai.get.
type jobIDInput struct {
	JobID string `json:"jobId"`
}

// RegisterHandlers registers the AI IPC handlers on the router.
func (r *Runner) RegisterHandlers(router *ipc.Router) {
	router.Handle("ai.run", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p runInput
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid ai.run parameters")
		}
		if strings.TrimSpace(p.Action) == "" || strings.TrimSpace(p.Provider) == "" || strings.TrimSpace(p.Model) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "action, provider, and model are required")
		}
		action := Action(p.Action)
		jobID, err := r.Run(action, p.Provider, p.Model, p.Text, p.Language)
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"jobId": jobID}, nil
	})

	router.Handle("ai.cancel", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p cancelInput
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid ai.cancel parameters")
		}
		if err := r.Cancel(p.JobID); err != nil {
			if errors.Is(err, ErrJobNotFound) {
				return nil, ipc.Err(ipc.CodeNotFound, "job not found: "+p.JobID)
			}
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"jobId": p.JobID, "cancelled": true}, nil
	})

	router.Handle("ai.get", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p jobIDInput
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid ai.get parameters")
		}
		job, err := r.Get(p.JobID)
		if err != nil {
			if errors.Is(err, ErrJobNotFound) {
				return nil, ipc.Err(ipc.CodeNotFound, "job not found: "+p.JobID)
			}
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"job": job}, nil
	})

	router.Handle("ai.list", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		jobs := r.List()
		return map[string]any{"jobs": jobs}, nil
	})

	router.Handle("ai.templates", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		return map[string]any{"templates": BuiltinTemplates()}, nil
	})
}

func errPtr(err error) *error {
	return &err
}
