package logging

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const maxLogBytes = 5 << 20 // 5 MB, rotate to core.log.1

type Logger struct {
	mu   sync.Mutex
	file *os.File
	path string
}

var (
	defaultMu sync.RWMutex
	defaultL  *Logger
)

// Init opens the log file, rotating an existing file larger than 5 MB.
func Init(filePath string) error {
	if err := os.MkdirAll(filepath.Dir(filePath), 0o700); err != nil {
		return fmt.Errorf("create log directory: %w", err)
	}
	if info, err := os.Stat(filePath); err == nil && info.Size() >= maxLogBytes {
		rotated := filePath + ".1"
		_ = os.Remove(rotated)
		if err := os.Rename(filePath, rotated); err != nil {
			return fmt.Errorf("rotate log file: %w", err)
		}
	}
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	l := &Logger{file: f, path: filePath}
	defaultMu.Lock()
	old := defaultL
	defaultL = l
	defaultMu.Unlock()
	if old != nil {
		old.Close()
	}
	return nil
}

func Close() {
	defaultMu.Lock()
	l := defaultL
	defaultL = nil
	defaultMu.Unlock()
	if l != nil {
		l.Close()
	}
}

func Path() string {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	if defaultL == nil {
		return ""
	}
	return defaultL.path
}

func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}

func Info(format string, args ...any)  { write("INFO", format, args...) }
func Warn(format string, args ...any)  { write("WARN", format, args...) }
func Error(format string, args ...any) { write("ERROR", format, args...) }

func write(level, format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	line = strings.ReplaceAll(line, "\r", " ")
	line = strings.ReplaceAll(line, "\n", " ")
	line = Redact(line)

	defaultMu.RLock()
	l := defaultL
	defaultMu.RUnlock()
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return
	}
	_, _ = fmt.Fprintf(l.file, "%s %-5s %s\n", time.Now().UTC().Format(time.RFC3339Nano), level, line)
}

var (
	bearerRe     = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=\-]+`)
	knownKeyRe   = regexp.MustCompile(`\b(?:sk|gsk|xai|gsk_|nvapi|pplx|AIza)[-_A-Za-z0-9]{12,}\b`)
	queryKeyRe   = regexp.MustCompile(`(?i)((?:api[_-]?key|access[_-]?token|token|key)=)[^&\s"']+`)
	authHeaderRe = regexp.MustCompile(`(?i)((?:x-api-key|x-goog-api-key|authorization|xi-api-key)["'\s:]+)[^\s"',}]+`)
)

// Redact removes common credential shapes from text before it is logged or shown.
func Redact(s string) string {
	s = bearerRe.ReplaceAllString(s, "${1}[REDACTED]")
	s = knownKeyRe.ReplaceAllString(s, "[REDACTED]")
	s = queryKeyRe.ReplaceAllString(s, "${1}[REDACTED]")
	s = authHeaderRe.ReplaceAllString(s, "${1}[REDACTED]")
	return s
}
