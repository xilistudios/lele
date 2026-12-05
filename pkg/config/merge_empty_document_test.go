package config

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestSaveConfigEmptyDocumentDoesNotPersistEnvSecrets(t *testing.T) {
	t.Setenv("LELE_CHANNELS_TELEGRAM_TOKEN", "sk-ENV-TG-SECRET")

	path := writeSaveFixture(t, `{}`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Channels.Telegram.Token != "sk-ENV-TG-SECRET" {
		t.Fatalf("in-memory token = %q, want the env-provided value", cfg.Channels.Telegram.Token)
	}

	if err := cfg.PersistTelegramVerbose(path, VerboseBasic); err != nil {
		t.Fatalf("PersistTelegramVerbose: %v", err)
	}

	saved := readSavedString(t, path)
	if strings.Contains(saved, "sk-ENV-TG-SECRET") {
		t.Fatalf("env-provided token was written to config.json:\n%s", saved)
	}

	parsed := readSavedJSON(t, path)
	if keys := sortedKeys(t, parsed); !reflect.DeepEqual(keys, []string{"channels"}) {
		t.Fatalf("saved top-level keys = %v, want exactly [channels]: the first runtime persist must not dump the full tree", keys)
	}

	reloaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig after save: %v", err)
	}
	if reloaded.Channels.Telegram.Verbose != VerboseBasic {
		t.Errorf("verbose = %q, want %q persisted", reloaded.Channels.Telegram.Verbose, VerboseBasic)
	}
	if reloaded.Channels.Telegram.Token != "sk-ENV-TG-SECRET" {
		t.Errorf("token = %q, want the env-provided value after the save", reloaded.Channels.Telegram.Token)
	}
}

func TestSaveConfigEmptyDocumentPersistsRuntimeProvider(t *testing.T) {
	path := writeSaveFixture(t, `{}`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Providers == nil {
		cfg.Providers = &ProvidersConfig{}
	}
	cfg.Providers.ensureNamedDefaults()
	cfg.Providers.Named["gw"] = NamedProviderConfig{
		Type:           "openai",
		ProviderConfig: ProviderConfig{APIKey: "sk-literal", APIBase: "https://proxy.example/v1"},
	}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	saved := readSavedString(t, path)
	if !strings.Contains(saved, "sk-literal") {
		t.Fatalf("a literal api key set at runtime was not persisted:\n%s", saved)
	}

	reloaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig after save: %v", err)
	}
	named, ok := reloaded.Providers.GetNamed("gw")
	if !ok {
		t.Fatalf("provider gw missing after the save:\n%s", saved)
	}
	if named.APIKey != "sk-literal" || named.APIBase != "https://proxy.example/v1" {
		t.Fatalf("provider gw reloaded as %#v, want the saved key and base", named)
	}
}
func TestSaveConfigDeletedEmptyDocumentDoesNotPersistEnvSecrets(t *testing.T) {
	t.Setenv("LELE_CHANNELS_TELEGRAM_TOKEN", "sk-ENV-TG-SECRET")

	path := writeSaveFixture(t, `{}`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Channels.Telegram.Token != "sk-ENV-TG-SECRET" {
		t.Fatalf("in-memory token = %q, want the env-provided value", cfg.Channels.Telegram.Token)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove config before save: %v", err)
	}

	if err := cfg.PersistTelegramVerbose(path, VerboseBasic); err != nil {
		t.Fatalf("PersistTelegramVerbose: %v", err)
	}

	saved := readSavedString(t, path)
	if strings.Contains(saved, "sk-ENV-TG-SECRET") {
		t.Fatalf("env-provided token was written to the recreated config.json:\n%s", saved)
	}

	parsed := readSavedJSON(t, path)
	if keys := sortedKeys(t, parsed); !reflect.DeepEqual(keys, []string{"channels"}) {
		t.Fatalf("saved top-level keys = %v, want exactly [channels]: a config loaded from a document must not dump the full runtime tree", keys)
	}

	reloaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig after save: %v", err)
	}
	if reloaded.Channels.Telegram.Verbose != VerboseBasic {
		t.Errorf("verbose = %q, want %q persisted", reloaded.Channels.Telegram.Verbose, VerboseBasic)
	}
	if reloaded.Channels.Telegram.Token != "sk-ENV-TG-SECRET" {
		t.Errorf("token = %q, want the env-provided value after the save", reloaded.Channels.Telegram.Token)
	}
}
