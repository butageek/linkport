package paths

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/butageek/linkport/internal/core"
)

// ConfigDir returns the per-user Linkport state directory:
// %APPDATA%\linkport on Windows, ~/.config/linkport on Linux/Unix.
func ConfigDir() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "linkport")
}

func ConfigPath() string    { return filepath.Join(ConfigDir(), "config.toml") }
func EventsPath() string    { return filepath.Join(ConfigDir(), "events.jsonl") }
func TokenPath() string     { return filepath.Join(ConfigDir(), "token") }
func PauseFlagPath() string { return filepath.Join(ConfigDir(), "paused.flag") }
func UpdateLogPath() string { return filepath.Join(ConfigDir(), "update.log") }

func FileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func IsPaused() bool {
	return FileExists(PauseFlagPath())
}

func SetPaused(paused bool) error {
	p := PauseFlagPath()
	if paused {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		f, err := os.Create(p)
		if err != nil {
			return err
		}
		return f.Close()
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// LoadConfig loads config.toml, returning DefaultConfig() only when the file
// does not exist yet. Parse/IO errors propagate so callers never clobber a
// broken config with empty defaults.
func LoadConfig() (core.Config, error) {
	cfg, err := core.LoadConfig(ConfigPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return core.DefaultConfig(), nil
		}
		return core.Config{}, err
	}
	return cfg, nil
}

// LoadOrDefault loads config.toml best-effort, logging parse errors to stderr.
func LoadOrDefault() core.Config {
	cfg, err := LoadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "linkport: failed to load %s: %v\n", ConfigPath(), err)
		return core.DefaultConfig()
	}
	return cfg
}

// EnsureToken loads the portal auth token, minting a new 24-byte random hex
// token on first use (mode 0600 on Unix).
func EnsureToken() (string, error) {
	p := TokenPath()
	if data, err := os.ReadFile(p); err == nil {
		if tok := strings.TrimSpace(string(data)); tok != "" {
			return tok, nil
		}
	}
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("rng failure: %w", err)
	}
	tok := hex.EncodeToString(raw[:])
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(p, []byte(tok), 0o600); err != nil {
		return "", err
	}
	return tok, nil
}
