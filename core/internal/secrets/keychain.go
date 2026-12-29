package secrets

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/zalando/go-keyring"
)

// Service is the OS keychain service namespace used for all provider secrets.
const Service = "com.ainote.app"

// Set stores secret under the given credential id in the OS keychain.
func Set(id, secret string) error {
	if id == "" || secret == "" {
		return errors.New("credential id and secret are required")
	}
	if err := keyring.Set(Service, id, secret); err != nil {
		return fmt.Errorf("keychain set failed: %w", err)
	}
	return nil
}

// Get reads a secret. Callers must never log the returned value.
func Get(id string) (string, error) {
	if id == "" {
		return "", errors.New("credential id is required")
	}
	secret, err := keyring.Get(Service, id)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return "", err
		}
		return "", fmt.Errorf("keychain get failed: %w", err)
	}
	return secret, nil
}

func Delete(id string) error {
	if id == "" {
		return errors.New("credential id is required")
	}
	if err := keyring.Delete(Service, id); err != nil {
		return fmt.Errorf("keychain delete failed: %w", err)
	}
	return nil
}

// TestResult summarizes a keychain round-trip without exposing any test secret.
type TestResult struct {
	OK           bool   `json:"ok"`
	Backend      string `json:"backend"`
	Service      string `json:"service"`
	LatencyMs    int64  `json:"latencyMs"`
	RandomOK     bool   `json:"randomOk"`
	UnicodeOK    bool   `json:"unicodeOk"`
	UnicodeChars int    `json:"unicodeChars"`
	LongOK       bool   `json:"longOk"`
	LongChars    int    `json:"longChars"`
	Error        string `json:"error,omitempty"`
}

// SelfTest performs set -> get -> compare -> delete -> confirm-deleted for three
// ephemeral secrets: random hex, a multi-byte Unicode string, and a 512-char string.
// It never returns or logs the secret values.
func SelfTest() (TestResult, error) {
	res := TestResult{Backend: backendName(), Service: Service}
	start := time.Now()

	fail := func(err error) (TestResult, error) {
		res.Error = err.Error()
		res.LatencyMs = time.Since(start).Milliseconds()
		return res, err
	}

	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return fail(errors.New("generate test secret failed"))
	}
	randomSecret := hex.EncodeToString(buf)
	unicodeSecret := strings.Repeat("密钥-Āé-🔐-", 48)
	longSecret := strings.Repeat("A1b2C3d4", 64) // 512 ASCII characters

	res.UnicodeChars = utf8.RuneCountInString(unicodeSecret)
	res.LongChars = utf8.RuneCountInString(longSecret)

	cases := []struct {
		name   string
		secret string
		ok     *bool
	}{
		{"random", randomSecret, &res.RandomOK},
		{"unicode", unicodeSecret, &res.UnicodeOK},
		{"long", longSecret, &res.LongOK},
	}
	for _, tc := range cases {
		id := "phase0-selftest-" + tc.name + "-" + uuid.NewString()
		if err := keychainRoundTrip(id, tc.secret); err != nil {
			return fail(fmt.Errorf("%s secret round-trip: %w", tc.name, err))
		}
		*tc.ok = true
	}

	res.OK = true
	res.LatencyMs = time.Since(start).Milliseconds()
	return res, nil
}

// keychainRoundTrip stores a secret, verifies it byte-for-byte, deletes it, and
// confirms it is gone. The temporary credential is cleaned up on every failure path.
func keychainRoundTrip(id, secret string) error {
	cleanup := func() { _ = keyring.Delete(Service, id) }
	cleanup()

	if err := keyring.Set(Service, id, secret); err != nil {
		return fmt.Errorf("set: %w", err)
	}
	got, err := keyring.Get(Service, id)
	if err != nil {
		cleanup()
		return fmt.Errorf("get: %w", err)
	}
	if got != secret {
		cleanup()
		return errors.New("round-trip value mismatch")
	}
	if err := keyring.Delete(Service, id); err != nil {
		cleanup()
		return fmt.Errorf("delete: %w", err)
	}
	if _, err := keyring.Get(Service, id); !errors.Is(err, keyring.ErrNotFound) {
		return errors.New("credential still present after delete")
	}
	return nil
}

func backendName() string {
	switch runtime.GOOS {
	case "windows":
		return "windows-credential-manager"
	case "darwin":
		return "macos-keychain"
	default:
		return "secret-service"
	}
}
