package providercatalog

import (
	"errors"
	"strings"
	"testing"
)

var _ = errors.Is

func TestValidateBaseURLRejectsEmpty(t *testing.T) {
	err := ValidateBaseURL("")
	if err == nil {
		t.Fatal("expected error for empty base URL")
	}
}

func TestValidateBaseURLRejectsBadScheme(t *testing.T) {
	err := ValidateBaseURL("ftp://example.com")
	if err == nil {
		t.Fatal("expected error for ftp scheme")
	}
	if !strings.Contains(err.Error(), "http or https") {
		t.Errorf("unexpected error message: %s", err)
	}
}

func TestValidateBaseURLAcceptsPath(t *testing.T) {
	for _, raw := range []string{
		"https://example.com/v1",
		"https://api.groq.com/openai/v1",
		"https://openrouter.ai/api/v1",
		"https://generativelanguage.googleapis.com/v1beta/openai",
		"http://localhost:11434/v1",
	} {
		if err := ValidateBaseURL(raw); err != nil {
			t.Errorf("expected base URL with path %q to be valid, got error: %v", raw, err)
		}
	}
}

func TestValidateBaseURLRejectsQueryAndFragment(t *testing.T) {
	for _, raw := range []string{
		"https://example.com/v1?foo=bar",
		"https://example.com/v1#frag",
	} {
		if err := ValidateBaseURL(raw); err == nil {
			t.Errorf("expected error for base URL %q", raw)
		}
	}
}

func TestValidateBaseURLRejectsMissingHost(t *testing.T) {
	for _, raw := range []string{
		"https:///v1",
		"https://",
	} {
		if err := ValidateBaseURL(raw); err == nil {
			t.Errorf("expected error for base URL %q", raw)
		}
	}
}

func TestValidateBaseURLRejectsCredentials(t *testing.T) {
	if err := ValidateBaseURL("https://user:pass@example.com/v1"); err == nil {
		t.Fatal("expected error for base URL containing credentials")
	}
}

func TestPresetBaseURLsAreValid(t *testing.T) {
	for _, p := range Presets() {
		if p.BaseURL == "" {
			continue // custom preset is entered by the user
		}
		if err := ValidateBaseURL(p.BaseURL); err != nil {
			t.Errorf("preset %s base URL %q is invalid: %v", p.ID, p.BaseURL, err)
		}
	}
	for _, p := range LocalPresets() {
		if err := ValidateBaseURL(p.BaseURL); err != nil {
			t.Errorf("local preset %s base URL %q is invalid: %v", p.ID, p.BaseURL, err)
		}
	}
}

func TestValidateBaseURLRejectsHttpNonLocalhost(t *testing.T) {
	err := ValidateBaseURL("http://example.com")
	if err == nil {
		t.Fatal("expected error for http non-localhost")
	}
	if !strings.Contains(err.Error(), "localhost") {
		t.Errorf("unexpected error message: %s", err)
	}
}

func TestValidateBaseURLAcceptsHttpsNoPath(t *testing.T) {
	err := ValidateBaseURL("https://api.groq.com")
	if err != nil {
		t.Fatalf("expected valid https URL without path, got error: %v", err)
	}
}

func TestValidateBaseURLAcceptsHttpLocalhostNoPath(t *testing.T) {
	for _, url := range []string{
		"http://localhost:11434",
		"http://127.0.0.1:1234",
		"http://myhost.localhost:8080",
	} {
		err := ValidateBaseURL(url)
		if err != nil {
			t.Fatalf("expected valid localhost URL %q, got error: %v", url, err)
		}
	}
}

var _ = errors.Is
