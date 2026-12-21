package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hyttechat.com/hytte/pkg/e2e"
)

func TestSaveLoadExport(t *testing.T) {
	t.Setenv(EnvKey, "")
	t.Setenv(EnvServer, "")
	t.Setenv(EnvToken, "")
	path := filepath.Join(t.TempDir(), "sub", "bot.json")
	if _, err := Load(path); err != ErrNotInitialized {
		t.Fatalf("missing file: %v", err)
	}
	id, _ := e2e.GenerateIdentity()
	id.KeyID = 7
	b := &Bot{Server: "https://chat.example.com", Token: "hytte_bot_x", Username: "ci"}
	b.SetIdentity(id)
	if err := b.Save(path); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	gid, err := got.Identity()
	if err != nil || gid.PubDH != id.PubDH || gid.PubSign != id.PubSign || gid.KeyID != 7 {
		t.Fatalf("identity round trip: %v", err)
	}
	if got.PinsPath() != filepath.Join(filepath.Dir(path), "pins.json") {
		t.Errorf("pins path %q", got.PinsPath())
	}

	// Group/world-readable key files are refused.
	os.Chmod(path, 0o644)
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("readable key file: %v", err)
	}
	os.Chmod(path, 0o600)

	// HYTTE_BOT_KEY (CI) and field overrides.
	enc, _ := got.Export()
	t.Setenv(EnvKey, enc)
	t.Setenv(EnvServer, "https://other.example.com")
	env, err := Load("")
	if err != nil || env.Server != "https://other.example.com" || env.Token != "hytte_bot_x" || env.Path != "" || env.PinsPath() != "" {
		t.Fatalf("env config = %+v, %v", env, err)
	}
}

// L-8: CI configs carry pinned user keys (embedded by export-key, or via
// HYTTE_BOT_PINS) instead of trusting whatever the server shows each run.
func TestInlinePins(t *testing.T) {
	b := &Bot{}
	t.Setenv(EnvPins, "")
	if p, err := b.InlinePins(); err != nil || p != nil {
		t.Fatalf("no pins: %q %v", p, err)
	}
	b.Pins = []byte(`{"alice":{"dh":"a","sign":"b"}}`)
	if p, _ := b.InlinePins(); string(p) != string(b.Pins) {
		t.Fatalf("embedded pins = %q", p)
	}
	t.Setenv(EnvPins, `{"bob":{"dh":"c","sign":"d"}}`)
	if p, _ := b.InlinePins(); string(p) != `{"bob":{"dh":"c","sign":"d"}}` {
		t.Fatalf("env JSON pins = %q", p)
	}
	path := filepath.Join(t.TempDir(), "pins.json")
	if err := os.WriteFile(path, []byte(`{"carol":{"dh":"e","sign":"f"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvPins, path)
	if p, _ := b.InlinePins(); string(p) != `{"carol":{"dh":"e","sign":"f"}}` {
		t.Fatalf("env file pins = %q", p)
	}
	// Embedded pins survive an export/load round trip.
	b.Server, b.Token, b.DH, b.Sign = "https://x", "hytte_bot_x", "dh", "sign"
	enc, err := b.Export()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvKey, enc)
	t.Setenv(EnvPins, "")
	got, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := got.InlinePins(); string(p) != `{"alice":{"dh":"a","sign":"b"}}` {
		t.Fatalf("round-tripped pins = %q", p)
	}
}
