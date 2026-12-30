package chat

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

// SSEEvent is a single Server-Sent Events message.
type SSEEvent struct {
	Event string
	Data  string
	ID    string
	Retry int
}

// ParseSSE reads an SSE stream line by line and invokes fn for each complete
// event. It handles multi-line data fields, comments (lines starting with ':'),
// blank-line event separators, and the [DONE] terminator.
func ParseSSE(r io.Reader, fn func(SSEEvent) error) error {
	scanner := bufio.NewScanner(r)
	// SSE data lines can be long (reasoning dumps, long transcripts).
	scanner.Buffer(make([]byte, 1024*1024), 8*1024*1024)
	var cur *SSEEvent
	flush := func() error {
		if cur == nil {
			return nil
		}
		ev := *cur
		cur = nil
		return fn(ev)
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			// Blank line terminates the current event.
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			// Comment line, ignored.
			continue
		}
		if cur == nil {
			cur = &SSEEvent{}
		}
		if strings.HasPrefix(line, "event:") {
			cur.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			data := strings.TrimPrefix(line, "data:")
			data = strings.TrimLeft(data, " ")
			if cur.Data == "" {
				cur.Data = data
			} else {
				cur.Data += "\n" + data
			}
		} else if strings.HasPrefix(line, "id:") {
			cur.ID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		} else if strings.HasPrefix(line, "retry:") {
			if n, err := parseRetry(strings.TrimSpace(strings.TrimPrefix(line, "retry:"))); err == nil {
				cur.Retry = n
			}
		}
	}
	// Flush any trailing event.
	if err := flush(); err != nil {
		return err
	}
	return scanner.Err()
}

func parseRetry(s string) (int, error) {
	var n int
	_, err := fmt.Sscan(s, &n)
	return n, err
}

// IsDone reports whether the SSE event data is the "[DONE]" terminator.
func IsDone(ev SSEEvent) bool {
	return strings.TrimSpace(ev.Data) == "[DONE]"
}

// ErrStreamClosed is returned when the caller cancels mid-stream.
var ErrStreamClosed = errors.New("stream closed by caller")
