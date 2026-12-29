package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	ChatStyleOpenAI    = "openai"
	ChatStyleAnthropic = "anthropic"

	defaultChatTimeout = 45 * time.Second
	maxChatTextChars   = 1000
)

// ChatResult is a single live chat completion measurement. It never contains
// API keys or request headers.
type ChatResult struct {
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Endpoint     string `json:"endpoint"`
	OK           bool   `json:"ok"`
	HTTPStatus   int    `json:"httpStatus,omitempty"`
	LatencyMs    int64  `json:"latencyMs"`
	FirstTextMs  int64  `json:"firstTextMs,omitempty"`
	Streamed     bool   `json:"streamed"`
	StreamChunks int    `json:"streamChunks,omitempty"`
	FinishReason string `json:"finishReason,omitempty"`
	Text         string `json:"text,omitempty"`
	Quirk        string `json:"quirk,omitempty"`
	Error        string `json:"error,omitempty"`
	Skipped      bool   `json:"skipped,omitempty"`
	SkipReason   string `json:"skipReason,omitempty"`
}

// ChatSpec configures one chat completion request.
type ChatSpec struct {
	Provider  string
	BaseURL   string
	APIKey    string
	Model     string
	Style     string // ChatStyleOpenAI (default) or ChatStyleAnthropic
	Prompt    string
	System    string
	Stream    bool
	MaxTokens int
	Timeout   time.Duration
	Client    *http.Client
}

func addQuirk(existing, addition string) string {
	addition = strings.TrimSpace(addition)
	if addition == "" {
		return existing
	}
	if existing == "" {
		return addition
	}
	return existing + "; " + addition
}

func errorFromRaw(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return ""
	}
	var anyVal any
	if err := json.Unmarshal(raw, &anyVal); err != nil {
		return truncateRunes(string(raw), 200)
	}
	switch v := anyVal.(type) {
	case string:
		return v
	case map[string]any:
		return extractErrorMessage(map[string]any{"error": v})
	}
	return string(raw)
}

// Chat runs one chat completion and measures round-trip latency, plus
// time-to-first-text when streaming is honoured by the provider.
func Chat(ctx context.Context, spec ChatSpec) ChatResult {
	res := ChatResult{Provider: spec.Provider, Model: spec.Model, Streamed: false}
	style := spec.Style
	if style == "" {
		style = ChatStyleOpenAI
	}
	prompt := spec.Prompt
	if prompt == "" {
		prompt = DefaultChatPrompt
	}
	base := strings.TrimRight(spec.BaseURL, "/")
	var urlStr, path string
	if style == ChatStyleAnthropic {
		path = "/messages"
	} else {
		path = "/chat/completions"
	}
	urlStr = base + path
	res.Endpoint = path
	res.Model = spec.Model

	var payload any
	if style == ChatStyleAnthropic {
		body := map[string]any{
			"model":      spec.Model,
			"max_tokens": 64,
			"stream":     spec.Stream,
			"messages":   []map[string]string{{"role": "user", "content": prompt}},
		}
		if spec.MaxTokens > 0 {
			body["max_tokens"] = spec.MaxTokens
		}
		if spec.System != "" {
			body["system"] = spec.System
		}
		payload = body
	} else {
		msgs := make([]map[string]string, 0, 2)
		if spec.System != "" {
			msgs = append(msgs, map[string]string{"role": "system", "content": spec.System})
		}
		msgs = append(msgs, map[string]string{"role": "user", "content": prompt})
		body := map[string]any{
			"model":    spec.Model,
			"messages": msgs,
			"stream":   spec.Stream,
		}
		if spec.MaxTokens > 0 {
			body["max_tokens"] = spec.MaxTokens
		}
		payload = body
	}
	rawReq, err := json.Marshal(payload)
	if err != nil {
		res.Error = "could not encode request"
		return res
	}

	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = defaultChatTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, bytes.NewReader(rawReq))
	if err != nil {
		res.Error = sanitizeNetworkError(err, spec.APIKey)
		return res
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream, application/json")
	req.Header.Set("User-Agent", liveUserAgent)
	if style == ChatStyleAnthropic {
		req.Header.Set("x-api-key", spec.APIKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+spec.APIKey)
		if spec.Provider == "openrouter" {
			req.Header.Set("X-Title", "AINote Phase 0 Spike")
		}
	}

	client := spec.Client
	if client == nil {
		client = http.DefaultClient
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		res.LatencyMs = time.Since(start).Milliseconds()
		res.Error = sanitizeNetworkError(err, spec.APIKey)
		return res
	}
	defer resp.Body.Close()
	res.HTTPStatus = resp.StatusCode

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		res.LatencyMs = time.Since(start).Milliseconds()
		res.Quirk = rateLimitQuirk(resp.StatusCode, resp.Header)
		res.Error = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, sanitizeErrorBody(body, resp.Header.Get("Content-Type"), spec.APIKey))
		return res
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		parseChatSSE(bufio.NewReader(resp.Body), style, start, spec.APIKey, &res)
	} else {
		body, rerr := readLimited(resp.Body, 4<<20)
		if rerr != nil {
			res.Error = sanitizeNetworkError(rerr, spec.APIKey)
		} else {
			res.Streamed = false
			res.FirstTextMs = time.Since(start).Milliseconds()
			text, parseErr := parseNonStreamingChat(body, style, spec.APIKey)
			res.Text = truncateRunes(text, maxChatTextChars)
			if parseErr != "" {
				res.Error = parseErr
			} else {
				res.OK = true
			}
			if spec.Stream {
				res.Quirk = addQuirk(res.Quirk, "provider returned a non-streaming body despite stream=true")
			}
		}
	}
	res.LatencyMs = time.Since(start).Milliseconds()
	if res.FirstTextMs == 0 && res.OK {
		res.FirstTextMs = res.LatencyMs
	}
	if res.OK && res.Text == "" {
		res.Quirk = addQuirk(res.Quirk, "empty completion text")
	}
	return res
}

func parseNonStreamingChat(body []byte, style, key string) (text, errMsg string) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return "", "empty response body"
	}
	if style == ChatStyleAnthropic {
		var msg struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Error json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(trimmed, &msg); err != nil {
			return "", "invalid JSON response: " + truncateRunes(redactSecret(string(trimmed), key), 160)
		}
		if e := errorFromRaw(msg.Error); e != "" {
			return "", truncateRunes(redactSecret(e, key), liveMaxErrorChars)
		}
		var sb strings.Builder
		for _, c := range msg.Content {
			if c.Type == "text" || c.Type == "" {
				sb.WriteString(c.Text)
			}
		}
		return strings.TrimSpace(sb.String()), ""
	}

	var out struct {
		Choices []struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Text string `json:"text"`
		} `json:"choices"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return "", "invalid JSON response: " + truncateRunes(redactSecret(string(trimmed), key), 160)
	}
	if e := errorFromRaw(out.Error); e != "" {
		return "", truncateRunes(redactSecret(e, key), liveMaxErrorChars)
	}
	if len(out.Choices) == 0 {
		return "", "response contained no choices"
	}
	raw := bytes.TrimSpace(out.Choices[0].Message.Content)
	if len(raw) == 0 {
		return out.Choices[0].Text, ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s), ""
	}
	// Some gateways return content as an array of typed parts.
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var sb strings.Builder
		for _, p := range parts {
			sb.WriteString(p.Text)
		}
		return strings.TrimSpace(sb.String()), ""
	}
	return strings.TrimSpace(string(raw)), ""
}

func parseChatSSE(r *bufio.Reader, style string, start time.Time, key string, res *ChatResult) {
	res.Streamed = true
	var text strings.Builder
	firstTextSet := false
	events := 0
	malformed := 0
	sawReasoning := false

	handleLine := func(line string) bool {
		line = strings.TrimRight(line, "\r\n")
		if !strings.HasPrefix(line, "data:") {
			return true
		}
		payload := strings.TrimSpace(line[len("data:"):])
		if payload == "" {
			return true
		}
		if payload == "[DONE]" {
			return false
		}
		var deltaText string
		if style == ChatStyleAnthropic {
			var ev struct {
				Type  string `json:"type"`
				Delta struct {
					Type       string `json:"type"`
					Text       string `json:"text"`
					StopReason string `json:"stop_reason"`
				} `json:"delta"`
				ContentBlock struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content_block"`
				Error json.RawMessage `json:"error"`
			}
			if err := json.Unmarshal([]byte(payload), &ev); err != nil {
				malformed++
				return true
			}
			events++
			switch ev.Type {
			case "error":
				if e := errorFromRaw(ev.Error); e != "" {
					res.Error = truncateRunes(redactSecret(e, key), liveMaxErrorChars)
				} else {
					res.Error = "stream error event"
				}
				return false
			case "content_block_delta":
				if ev.Delta.Type == "text_delta" || ev.Delta.Type == "" {
					deltaText = ev.Delta.Text
				}
			case "content_block_start":
				if ev.ContentBlock.Type == "text" {
					deltaText = ev.ContentBlock.Text
				}
			case "message_delta":
				if ev.Delta.StopReason != "" {
					res.FinishReason = ev.Delta.StopReason
				}
			}
		} else {
			var ch struct {
				Choices []struct {
					Delta struct {
						Content          string `json:"content"`
						ReasoningContent string `json:"reasoning_content"`
						Reasoning        string `json:"reasoning"`
					} `json:"delta"`
					FinishReason *string `json:"finish_reason"`
				} `json:"choices"`
				Error json.RawMessage `json:"error"`
			}
			if err := json.Unmarshal([]byte(payload), &ch); err != nil {
				malformed++
				return true
			}
			events++
			if e := errorFromRaw(ch.Error); e != "" {
				res.Error = truncateRunes(redactSecret(e, key), liveMaxErrorChars)
				return false
			}
			if len(ch.Choices) > 0 {
				d := ch.Choices[0].Delta
				if d.ReasoningContent != "" || d.Reasoning != "" {
					sawReasoning = true
				}
				deltaText = d.Content
				if ch.Choices[0].FinishReason != nil {
					res.FinishReason = *ch.Choices[0].FinishReason
				}
			}
		}
		if deltaText != "" {
			if !firstTextSet {
				firstTextSet = true
				res.FirstTextMs = time.Since(start).Milliseconds()
			}
			text.WriteString(deltaText)
			res.StreamChunks++
		}
		return true
	}

	for {
		line, err := r.ReadString('\n')
		if len(line) > 0 {
			if !handleLine(line) {
				break
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && res.Error == "" {
				res.Error = sanitizeNetworkError(err, key)
			}
			break
		}
	}

	if res.Error == "" && events == 0 && malformed > 0 {
		res.Error = "could not parse SSE stream"
	}
	if res.Error == "" && text.Len() == 0 {
		if malformed > 0 {
			res.Error = "empty or unparseable SSE stream"
		} else {
			res.Quirk = addQuirk(res.Quirk, "stream ended without any text")
		}
	}
	res.Text = truncateRunes(strings.TrimSpace(text.String()), maxChatTextChars)
	if res.Error == "" {
		res.OK = true
	}
	if sawReasoning && res.OK {
		res.Quirk = addQuirk(res.Quirk, "model emitted reasoning deltas before/alongside answer text")
	}
	if res.OK && res.FinishReason == "length" {
		res.Quirk = addQuirk(res.Quirk, "finish_reason=length")
	}
}
