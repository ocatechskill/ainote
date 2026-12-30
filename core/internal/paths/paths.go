package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

const AppName = "AINote"

// DataDir is the roaming per-user data directory (notes, recordings, database).
func DataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(base, AppName), nil
}

// CacheDir is the local per-user cache directory (logs, TTS cache, temp files).
func CacheDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("resolve user cache dir: %w", err)
	}
	return filepath.Join(base, AppName), nil
}

func LogDir() (string, error) {
	base, err := CacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "logs"), nil
}

func CoreLogFile() (string, error) {
	dir, err := LogDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "core.log"), nil
}

// SpikeRecordingsDir holds Phase 0 microphone test recordings.
func SpikeRecordingsDir() (string, error) {
	base, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "recordings", "spikes"), nil
}

// EnsureDir creates dir with user-only permissions where supported.
func EnsureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory %q: %w", dir, err)
	}
	return nil
}

// TTSCacheDir holds synthesized speech assets and their metadata. It lives
// under the per-user local cache directory so it can be cleaned freely.
func TTSCacheDir() (string, error) {
	base, err := CacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "tts"), nil
}

// DBPath returns the path to the SQLite application database.
func DBPath() (string, error) {
	base, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "ainote.db"), nil
}
