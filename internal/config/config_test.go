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
