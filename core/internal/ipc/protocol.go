package ipc

import (
	"encoding/json"
	"fmt"
)

const Version = 1

// Request is the UI -> Go core envelope.
type Request struct {
	V      int             `json:"v"`
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is sent by the core as the "core.response" event.
type Response struct {
	ID     string `json:"id"`
	OK     bool   `json:"ok"`
	Result any    `json:"result,omitempty"`
	Error  *Error `json:"error,omitempty"`
}

// Event is sent by the core as the "core.event" event.
type Event struct {
	Event   string `json:"event"`
	Payload any    `json:"payload"`
}

// Error is a normalized, user-displayable failure. It never contains secrets.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func Err(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

func ErrDetails(code, message string, details any) *Error {
	return &Error{Code: code, Message: message, Details: details}
}

// Normalized error codes from the implementation plan.
const (
	CodeBadRequest          = "E_BAD_REQUEST"
	CodeNotFound            = "E_NOT_FOUND"
	CodeConflict            = "E_CONFLICT"
	CodeUnsupported         = "E_UNSUPPORTED"
	CodeHotkeyConflict      = "E_HOTKEY_CONFLICT"
	CodeMicUnavailable      = "E_MIC_UNAVAILABLE"
	CodeMicPermission       = "E_MIC_PERMISSION"
	CodeKeychain            = "E_KEYCHAIN"
	CodeProviderUnavailable = "E_PROVIDER_UNAVAILABLE"
	CodeTimeout             = "E_TIMEOUT"
	CodeInternal            = "E_INTERNAL"
	CodeFileTooLarge        = "E_FILE_TOO_LARGE"
	CodeNoProvider          = "E_NO_PROVIDER"
	CodeNoKey               = "E_NO_KEY"
	CodeAuth                = "E_AUTH"
	CodeRateLimit           = "E_RATE_LIMIT"
	CodeQuota               = "E_QUOTA"
	CodeCancelled           = "E_CANCELLED"
	CodeUnsupportedFormat   = "E_UNSUPPORTED_FORMAT"
	CodeDecode              = "E_DECODE"
)
