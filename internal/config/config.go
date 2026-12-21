// Package config loads and stores a hytte bot's credentials: the server URL,
// its bearer token and its private E2E identity keys.
//
// They live in one JSON file (mode 0600, default
// $XDG_CONFIG_HOME/hytte-bot/bot.json), or, for CI, in the HYTTE_BOT_KEY
// environment variable (the same JSON, base64-encoded; see `hytte-bot
// export-key`). HYTTE_SERVER and HYTTE_BOT_TOKEN override single fields.
package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"hyttechat.com/hytte/pkg/e2e"
)

// Environment variables.
const (
	EnvConfig = "HYTTE_BOT_CONFIG" // path to the key file
	EnvKey    = "HYTTE_BOT_KEY"    // base64 key file contents (CI)
	EnvServer = "HYTTE_SERVER"
	EnvToken  = "HYTTE_BOT_TOKEN"
	EnvPins   = "HYTTE_BOT_PINS" // pinned user keys for CI: a pins.json path or its JSON (L-8)
)

// ErrNotInitialized means there is no key file yet.
var ErrNotInitialized = errors.New("this bot has no keys yet: run `hytte-bot init --server URL --token TOKEN` first")

// Bot is the stored bot configuration.
type Bot struct {
	Server   string `json:"server"`
	Token    string `json:"token"`
	Username string `json:"username,omitempty"`
	KeyID    int64  `json:"keyId"`
	DH       string `json:"dh"`   // PKCS#8 X25519 private key, base64
	Sign     string `json:"sign"` // PKCS#8 Ed25519 private key, base64
	// Pins are other users' pinned identity keys, embedded by export-key so
	// CI runs (HYTTE_BOT_KEY) don't trust whatever keys the server shows (L-8).
	Pins json.RawMessage `json:"pins,omitempty"`

	// Path is where the config was loaded from ("" when from HYTTE_BOT_KEY).
	Path string `json:"-"`
}

// DefaultPath is $XDG_CONFIG_HOME/hytte-bot/bot.json (or the OS equivalent).
func DefaultPath() string {
	if p := os.Getenv(EnvConfig); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "bot.json"
	}
	return filepath.Join(dir, "hytte-bot", "bot.json")
}

// Load reads the bot config: HYTTE_BOT_KEY if set, else the file at path
// (DefaultPath when empty), then applies HYTTE_SERVER / HYTTE_BOT_TOKEN.
func Load(path string) (*Bot, error) {
	var b Bot
	if enc := strings.TrimSpace(os.Getenv(EnvKey)); enc != "" && path == "" {
		raw, err := base64.StdEncoding.DecodeString(enc)
		if err != nil {
			return nil, fmt.Errorf("%s is not base64: %w", EnvKey, err)
		}
		if err := json.Unmarshal(raw, &b); err != nil {
			return nil, fmt.Errorf("%s: %w", EnvKey, err)
		}
	} else {
		if path == "" {
			path = DefaultPath()
		}
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotInitialized
		}
		if err != nil {
			return nil, err
		}
		if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("%s is readable by other users (mode %o): run `chmod 600 %s`", path, info.Mode().Perm(), path)
		}
		if err := json.Unmarshal(data, &b); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		b.Path = path
	}
	if v := strings.TrimSpace(os.Getenv(EnvServer)); v != "" {
		b.Server = v
	}
	if v := strings.TrimSpace(os.Getenv(EnvToken)); v != "" {
		b.Token = v
	}
	if b.Server == "" || b.Token == "" || b.DH == "" || b.Sign == "" {
		return nil, errors.New("incomplete bot config: server, token and keys are required")
	}
	return &b, nil
}

// Identity parses the stored private keys.
func (b *Bot) Identity() (*e2e.Identity, error) {
	dh, err1 := e2e.UnB64(b.DH)
	sign, err2 := e2e.UnB64(b.Sign)
	if err1 != nil || err2 != nil {
		return nil, errors.New("corrupt keys in bot config")
	}
	id, err := e2e.ImportIdentity(e2e.PrivateBundle{DH: dh, Sign: sign})
	if err != nil {
		return nil, err
	}
	id.KeyID = b.KeyID
	return id, nil
}

// SetIdentity stores id's private keys.
func (b *Bot) SetIdentity(id *e2e.Identity) {
	b.DH, b.Sign, b.KeyID = e2e.B64(id.Priv.DH), e2e.B64(id.Priv.Sign), id.KeyID
}

// Save writes the config to path with mode 0600 (atomically).
func (b *Bot) Save(path string) error {
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	b.Path = path
	return nil
}

// Export is the config as a single base64 string for HYTTE_BOT_KEY.
func (b *Bot) Export() (string, error) {
	data, err := json.Marshal(b)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// InlinePins returns pinned keys for an env-only (CI) config: HYTTE_BOT_PINS
// (a file path or the JSON itself) wins over pins embedded by export-key.
// It returns nil when there are none.
func (b *Bot) InlinePins() ([]byte, error) {
	if v := strings.TrimSpace(os.Getenv(EnvPins)); v != "" {
		if strings.HasPrefix(v, "{") {
			return []byte(v), nil
		}
		data, err := os.ReadFile(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", EnvPins, err)
		}
		return data, nil
	}
	if len(b.Pins) > 0 && string(b.Pins) != "null" {
		return b.Pins, nil
	}
	return nil, nil
}

// SeenPath is where the replay guard (envelope UUIDs seen) is kept, next
// to pins.json ("" for env-only configs).
func (b *Bot) SeenPath() string {
	if b.Path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(b.Path), "seen.json")
}

// PinsPath is where pinned identity keys of other users are kept, next to
// the config ("" for env-only configs: pins are then kept in memory).
func (b *Bot) PinsPath() string {
	if b.Path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(b.Path), "pins.json")
}
