package main

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
	"hyttechat.com/hytte-bot/internal/bridge"
)

// TestExampleBridgeConfig keeps examples/bridge.yaml valid.
func TestExampleBridgeConfig(t *testing.T) {
	for _, v := range []string{"GITHUB_WEBHOOK_SECRET", "GITLAB_WEBHOOK_TOKEN", "FORGEJO_WEBHOOK_SECRET",
		"ALERTMANAGER_TOKEN", "GRAFANA_TOKEN", "BACKUP_TOKEN", "UPTIME_TOKEN"} {
		t.Setenv(v, "x")
	}
	raw, err := os.ReadFile("examples/bridge.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var cfg bridge.Config
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Prepare(); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Routes) != 7 {
		t.Errorf("%d routes", len(cfg.Routes))
	}
}
