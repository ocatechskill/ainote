package chat

import (
	"errors"
	"strings"
	"testing"
)

func TestParseSSESingleEvent(t *testing.T) {
	input := "event: message\ndata: {\"text\": \"hello\"}\nid: 1\n\n"
	var events []SSEEvent
	err := ParseSSE(strings.NewReader(input), func(ev SSEEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ParseSSE: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d: %+v", len(events), events)
	}
	if events[0].Event != "message" {
		t.Fatalf("expected event 'message', got %q", events[0].Event)
	}
	if events[0].Data != `{"text": "hello"}` {
		t.Fatalf("expected data '{\"text\": \"hello\"}', got %q", events[0].Data)
	}
	if events[0].ID != "1" {
		t.Fatalf("expected id '1', got %q", events[0].ID)
	}
}

func TestParseSSEMultiLineData(t *testing.T) {
	input := "event: message\ndata: line1\ndata: line2\n\n"
	var events []SSEEvent
	err := ParseSSE(strings.NewReader(input), func(ev SSEEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ParseSSE: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d: %+v", len(events), events)
	}
	if events[0].Data != "line1\nline2" {
		t.Fatalf("expected data 'line1\\nline2', got %q", events[0].Data)
	}
}

func TestParseSSECommentLines(t *testing.T) {
	input := ": this is a comment\nevent: message\ndata: hello\n\n"
	var events []SSEEvent
	err := ParseSSE(strings.NewReader(input), func(ev SSEEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ParseSSE: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if events[0].Data != "hello" {
		t.Fatalf("expected data 'hello', got %q", events[0].Data)
	}
}

func TestParseSSEDone(t *testing.T) {
	input := "event: message\ndata: [DONE]\n\n"
	var events []SSEEvent
	err := ParseSSE(strings.NewReader(input), func(ev SSEEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ParseSSE: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if !IsDone(events[0]) {
		t.Fatal("expected IsDone=true")
	}
}

func TestParseSSEMultipleEvents(t *testing.T) {
	input := "event: message\ndata: first\n\n" +
		"event: message\ndata: second\n\n"
	var events []SSEEvent
	err := ParseSSE(strings.NewReader(input), func(ev SSEEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ParseSSE: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d: %+v", len(events), events)
	}
	if events[0].Data != "first" {
		t.Fatalf("expected 'first', got %q", events[0].Data)
	}
	if events[1].Data != "second" {
		t.Fatalf("expected 'second', got %q", events[1].Data)
	}
}

func TestParseSSEEmpty(t *testing.T) {
	var events []SSEEvent
	err := ParseSSE(strings.NewReader(""), func(ev SSEEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ParseSSE: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("expected 0 events, got %d", len(events))
	}
}

var _ = errors.Is

// errorReader is a reader that always returns an error.
type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, errors.New("read error") }

func TestParseSSEReaderError(t *testing.T) {
	err := ParseSSE(errorReader{}, func(ev SSEEvent) error {
		return nil
	})
	if err == nil {
		t.Fatal("expected error for reader error")
	}
	if err.Error() != "read error" {
		t.Fatalf("expected 'read error', got %v", err)
	}
}
