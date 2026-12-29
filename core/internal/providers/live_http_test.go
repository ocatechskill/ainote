package providers

import (
	"strings"
	"testing"
)

func TestRedactSecretRemovesKeys(t *testing.T) {
	key := "gsk_1234567890abcdef"
	in := `{"text":"hi","Authorization":"Bearer gsk_1234567890abcdef","x-api-key":"sk-abc123"}`
	out := redactSecret(in, key)
	if strings.Contains(out, key) {
		t.Errorf("redacted output still contains the key: %s", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Errorf("expected redaction marker, got: %s", out)
	}
	// Unknown key shapes should still be redacted by logging.Redact.
	out2 := redactSecret("sk-EXAMPLELONGAPIKEY12345678", "")
	if strings.Contains(out2, "sk-EXAMPLE") {
		t.Errorf("logging.Redact did not redact sk- key: %s", out2)
	}
}

func TestWordErrorRate(t *testing.T) {
	cases := []struct {
		name  string
		ref   string
		hyp   string
		want  float64
		ok    bool
	}{
		{"exact", "hello world", "hello world", 0, true},
		{"one substitution", "hello world", "hello earth", 0.5, true},
		{"one insertion", "hello", "hello world", 1, true},
		{"one deletion", "hello world", "hello", 0.5, true},
		{"empty ref", "", "anything", 0, false},
		{"case and punctuation", "Hello, world!", "hello world", 0, true},
	}
	for _, c := range cases {
		got, ok := wordErrorRate(c.ref, c.hyp)
		if ok != c.ok {
			t.Errorf("%s: ok=%v want %v", c.name, ok, c.ok)
		}
		if ok && got != c.want {
			t.Errorf("%s: wer=%v want %v", c.name, got, c.want)
		}
	}
}
