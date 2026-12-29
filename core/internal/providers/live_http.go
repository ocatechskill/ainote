package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"unicode"

	"github.com/ainote/ainote/core/internal/logging"
)

const (
	liveUserAgent        = "AINote-Phase0-Live/0.1"
	liveMaxResponseBytes = 32 << 20
	liveMaxErrorChars    = 400
)

// redactSecret defensively removes the live API key from a string before it is
// written to a result, error message, or log line.
func redactSecret(s, key string) string {
	if key != "" && len(key) >= 4 {
		s = strings.ReplaceAll(s, key, "[REDACTED]")
	}
	s = logging.Redact(s)
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}

func sanitizeNetworkError(err error, key string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		msg = "timed out: " + msg
	}
	return truncateRunes(redactSecret(msg, key), liveMaxErrorChars)
}

// sanitizeErrorBody turns a provider error body into a short, key-free message.
// It understands the common OpenAI, Anthropic, ElevenLabs, Deepgram, and
// FastAPI-style error envelopes and falls back to a bounded plain-text snippet.
func sanitizeErrorBody(body []byte, contentType, key string) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return "empty error body"
	}
	msg := ""
	var env map[string]any
	if err := json.Unmarshal(trimmed, &env); err == nil {
		msg = extractErrorMessage(env)
	}
	if msg == "" {
		ct := strings.ToLower(contentType)
		if strings.Contains(ct, "html") || bytes.HasPrefix(trimmed, []byte("<")) {
			return "non-JSON HTML error response"
		}
		msg = string(trimmed)
	}
	return truncateRunes(redactSecret(msg, key), liveMaxErrorChars)
}

func extractErrorMessage(env map[string]any) string {
	if e, ok := env["error"]; ok {
		switch v := e.(type) {
		case string:
			return v
		case map[string]any:
			for _, k := range []string{"message", "detail", "error"} {
				if s, ok := v[k].(string); ok && s != "" {
					code := ""
					if c, ok := v["code"]; ok && c != nil {
						code = fmt.Sprintf(" (code %v)", c)
					}
					if t, ok := v["type"].(string); ok && t != "" && code == "" {
						code = " (" + t + ")"
					}
					return s + code
				}
			}
		}
	}
	if s, ok := env["message"].(string); ok && s != "" {
		return s
	}
	if d, ok := env["detail"]; ok {
		switch v := d.(type) {
		case string:
			return v
		case map[string]any:
			if s, ok := v["message"].(string); ok && s != "" {
				return s
			}
		case []any:
			var parts []string
			for _, item := range v {
				if m, ok := item.(map[string]any); ok {
					if s, ok := m["msg"].(string); ok {
						parts = append(parts, s)
					}
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "; ")
			}
		}
	}
	return ""
}

func readLimited(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("response exceeds %d bytes", max)
	}
	return data, nil
}

func rateLimitQuirk(status int, h http.Header) string {
	if status != http.StatusTooManyRequests && status != http.StatusServiceUnavailable {
		return ""
	}
	q := fmt.Sprintf("rate limited or overloaded (HTTP %d)", status)
	if ra := strings.TrimSpace(h.Get("Retry-After")); ra != "" {
		q += "; Retry-After: " + truncateRunes(ra, 40)
	}
	if rl := h.Get("X-RateLimit-Remaining"); rl != "" && rl != "0" {
		// Remaining quota is informational; keep it when present.
		q += "; x-ratelimit-remaining: " + truncateRunes(rl, 20)
	}
	return q
}

// wordErrorRate computes the Levenshtein word error rate between a reference
// and a hypothesis after case-folding and stripping punctuation. It returns
// 0 when both are empty and 1 when only the reference is non-empty. ok is false
// when there is no reference to compare against.
func wordErrorRate(reference, hypothesis string) (wer float64, ok bool) {
	ref := normalizedWords(reference)
	if len(ref) == 0 {
		return 0, false
	}
	hyp := normalizedWords(hypothesis)
	prev := make([]int, len(hyp)+1)
	cur := make([]int, len(hyp)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ref); i++ {
		cur[0] = i
		for j := 1; j <= len(hyp); j++ {
			cost := 1
			if ref[i-1] == hyp[j-1] {
				cost = 0
			}
			cur[j] = min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	wer = float64(prev[len(hyp)]) / float64(len(ref))
	return math.Round(wer*10000) / 10000, true
}

func min3(a, b, c int) int {
	m := a
	if b < m {
		m = b
	}
	if c < m {
		m = c
	}
	return m
}

func normalizedWords(s string) []string {
	fields := strings.Fields(strings.ToLower(s))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.TrimFunc(f, func(r rune) bool {
			return unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.IsSpace(r)
		})
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func envLookup(env func(string) string, names ...string) (value, usedName string) {
	for _, n := range names {
		v := strings.TrimSpace(env(n))
		if v != "" {
			return v, n
		}
	}
	return "", strings.Join(names, " or ")
}

func envOr(env func(string) string, name, def string) string {
	if v := strings.TrimSpace(env(name)); v != "" {
		return v
	}
	return def
}
