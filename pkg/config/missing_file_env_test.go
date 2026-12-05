package config

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadConfigMissingFileAppliesEnvOverrides(t *testing.T) {
	t.Setenv("LELE_GATEWAY_PORT", "19999")
	t.Setenv("LELE_AGENTS_DEFAULTS_MODEL", "env-model")
	t.Setenv("LELE_CHANNELS_TELEGRAM_TOKEN", "sk-ENV-TG-SECRET")
	t.Setenv("LELE_PROVIDERS_ANTHROPIC_API_KEY", "sk-env-anthropic")

	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	if cfg.Gateway.Port != 19999 {
		t.Errorf("gateway.port = %d, want the LELE_GATEWAY_PORT override 19999", cfg.Gateway.Port)
	}
	if cfg.Agents.Defaults.Model != "env-model" {
		t.Errorf("agents.defaults.model = %q, want the LELE_AGENTS_DEFAULTS_MODEL override", cfg.Agents.Defaults.Model)
	}
	if cfg.Channels.Telegram.Token != "sk-ENV-TG-SECRET" {
		t.Errorf("channels.telegram.token = %q, want the LELE_CHANNELS_TELEGRAM_TOKEN override", cfg.Channels.Telegram.Token)
	}
	named, ok := cfg.Providers.GetNamed("anthropic")
	if !ok {
		t.Fatal("GetNamed(anthropic) reported no entry")
	}
	if named.APIKey != "sk-env-anthropic" {
		t.Errorf("GetNamed(anthropic).APIKey = %q, want the LELE_PROVIDERS_ANTHROPIC_API_KEY override", named.APIKey)
	}
}

func TestSaveConfigOverMissingFileWritesOnlyTheDelta(t *testing.T) {
	t.Setenv("LELE_CHANNELS_TELEGRAM_TOKEN", "sk-ENV-TG-SECRET")
	t.Setenv("LELE_GATEWAY_PORT", "18791")

	path := filepath.Join(t.TempDir(), "config.json")

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Channels.Telegram.Token != "sk-ENV-TG-SECRET" || cfg.Gateway.Port != 18791 {
		t.Fatalf("precondition: token = %q, port = %d, want the env values", cfg.Channels.Telegram.Token, cfg.Gateway.Port)
	}

	cfg.Gateway.Port = 9090
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	saved := readSavedString(t, path)
	if strings.Contains(saved, "sk-ENV-TG-SECRET") {
		t.Fatalf("env-provided token was written into the new config.json:\n%s", saved)
	}
	parsed := readSavedJSON(t, path)
	if keys := sortedKeys(t, parsed); !reflect.DeepEqual(keys, []string{"gateway"}) {
		t.Fatalf("saved top-level keys = %v, want exactly [gateway]: creating a missing config.json must not dump the whole runtime tree", keys)
	}
	gateway := savedSection(t, parsed, "gateway")
	if gateway["port"] != float64(9090) {
		t.Errorf("gateway.port = %v, want the runtime change 9090", gateway["port"])
	}

	reloaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig after save: %v", err)
	}
	if reloaded.Gateway.Port != 18791 {
		t.Errorf("reloaded gateway.port = %d, want the LELE_GATEWAY_PORT override 18791 to keep winning over the saved 9090", reloaded.Gateway.Port)
	}
	if reloaded.Channels.Telegram.Token != "sk-ENV-TG-SECRET" {
		t.Errorf("reloaded token = %q, want the env value", reloaded.Channels.Telegram.Token)
	}
}
