package logging

import (
	"strings"
	"testing"
)

func TestRedactRemovesBearerTokens(t *testing.T) {
	out := Redact("Authorization: Bearer sk-EXAMPLELONGAPIKEY12345678")
	if strings.Contains(out, "sk-EXAMPLELONGAPIKEY12345678") {
		t.Errorf("bearer token not redacted: %s", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Errorf("expected redaction marker: %s", out)
	}
}

func TestRedactRemovesKnownKeyPrefixes(t *testing.T) {
	cases := []string{
		"sk-EXAMPLELONGAPIKEY12345678",
		"gsk-EXAMPLELONGAPIKEY12345678",
		"xai-EXAMPLELONGAPIKEY12345678",
		"gsk_12345678901234567890",
		"nvapi-EXAMPLELONGAPIKEY12345678",
		"pplx-EXAMPLELONGAPIKEY12345678",
		"AIzaEXAMPLELONGAPIKEY12345678",
	}
	for _, key := range cases {
		out := Redact("key=" + key)
		if strings.Contains(out, key) {
			t.Errorf("key %q not redacted: %s", key, out)
		}
		if !strings.Contains(out, "[REDACTED]") {
			t.Errorf("expected redaction marker for key %q: %s", key, out)
		}
	}
}

func TestRedactRemovesQueryKeys(t *testing.T) {
	out := Redact("https://api.example.com/v1?api_key=secret123&other=foo")
	if strings.Contains(out, "secret123") {
		t.Errorf("query key not redacted: %s", out)
	}
}

func TestRedactRemovesAuthHeaders(t *testing.T) {
	out := Redact("x-api-key: secret-key-value")
	if strings.Contains(out, "secret-key-value") {
		t.Errorf("auth header key not redacted: %s", out)
	}
}

func TestRedactPreservesNonSecretText(t *testing.T) {
	out := Redact("recording started sessionId=s1 durationMs=5000")
	if strings.Contains(out, "[REDACTED]") {
		t.Errorf("non-secret text should not be redacted: %s", out)
	}
	if !strings.Contains(out, "sessionId=s1") {
		t.Errorf("normal text should be preserved: %s", out)
	}
}

func TestRedactEmptyString(t *testing.T) {
	out := Redact("")
	if out != "" {
		t.Errorf("expected empty string, got: %s", out)
	}
}
