package providercatalog

import (
	"errors"
	"strings"
	"testing"
)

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

func TestValidateBaseURLRejectsPath(t *testing.T) {
	err := ValidateBaseURL("https://example.com/v1")
	if err == nil {
		t.Fatal("expected error for base URL with path")
	}
	if !strings.Contains(err.Error(), "must not include a path") {
		t.Errorf("unexpected error message: %s", err)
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
