package ipc

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"sync"

	"github.com/ainote/ainote/core/internal/logging"
)

type Handler func(ctx context.Context, params json.RawMessage) (any, *Error)

type Router struct {
	mu       sync.RWMutex
	handlers map[string]Handler
}

func NewRouter() *Router {
	return &Router{handlers: make(map[string]Handler)}
}

func (r *Router) Handle(method string, handler Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers[method] = handler
}

// Dispatch executes a request and always returns a Response with the same ID.
func (r *Router) Dispatch(ctx context.Context, req Request) (resp Response) {
	resp.ID = req.ID
	defer func() {
		if rec := recover(); rec != nil {
			logging.Error("panic in handler method=%s panic=%v stack=%s", req.Method, rec, string(debug.Stack()))
			resp = Response{ID: req.ID, OK: false, Error: Err(CodeInternal, "internal core error")}
		}
	}()

	if req.V != Version {
		return Response{ID: req.ID, OK: false, Error: Err(CodeBadRequest, fmt.Sprintf("unsupported protocol version %d", req.V))}
	}
	if req.ID == "" || req.Method == "" {
		return Response{ID: req.ID, OK: false, Error: Err(CodeBadRequest, "request id and method are required")}
	}

	r.mu.RLock()
	h := r.handlers[req.Method]
	r.mu.RUnlock()
	if h == nil {
		return Response{ID: req.ID, OK: false, Error: Err(CodeNotFound, "unknown method: "+req.Method)}
	}

	result, err := h(ctx, req.Params)
	if err != nil {
		return Response{ID: req.ID, OK: false, Error: err}
	}
	return Response{ID: req.ID, OK: true, Result: result}
}
