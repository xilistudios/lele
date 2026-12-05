package migrate

import (
	"path/filepath"
	"testing"

	"github.com/xilistudios/lele/pkg/config"
)

func TestMergeConfigWithNilProvidersDoesNotPanic(t *testing.T) {
	existing := config.DefaultConfig()
	existing.Providers = nil
	existing.Language = "en"

	incoming := config.DefaultConfig()
	incoming.Providers.Anthropic.APIKey = "sk-ant-migrated"

	merged := MergeConfig(existing, incoming)

	if merged.Language != "en" {
		t.Errorf("language = %q, want the existing value kept", merged.Language)
	}
	if merged.Providers == nil {
		t.Fatal("merged.Providers = nil, want a provider table")
	}
	if got := merged.Providers.Anthropic.APIKey; got != "sk-ant-migrated" {
		t.Errorf("Anthropic.APIKey = %q, want the migrated key", got)
	}
	named, ok := merged.Providers.GetNamed("anthropic")
	if !ok {
		t.Fatal("GetNamed(anthropic) reported no entry after the merge")
	}
	if named.APIKey != "sk-ant-migrated" {
		t.Errorf("GetNamed(anthropic).APIKey = %q, want the migrated key", named.APIKey)
	}
}

func TestMergeConfigWithNilIncomingProvidersKeepsExisting(t *testing.T) {
	existing := config.DefaultConfig()
	existing.Providers.Anthropic.APIKey = "sk-ant-existing"

	incoming := config.DefaultConfig()
	incoming.Providers = nil

	merged := MergeConfig(existing, incoming)

	if merged.Providers == nil {
		t.Fatal("merged.Providers = nil, want the existing provider table kept")
	}
	if got := merged.Providers.Anthropic.APIKey; got != "sk-ant-existing" {
		t.Errorf("Anthropic.APIKey = %q, want the existing key kept", got)
	}
}

func TestMergeConfigNilProvidersRoundTripsThroughSave(t *testing.T) {
	existing := config.DefaultConfig()
	existing.Providers = nil

	incoming := config.DefaultConfig()
	incoming.Providers.OpenAI.APIKey = "sk-oai-migrated"

	merged := MergeConfig(existing, incoming)

	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.SaveConfig(path, merged); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	reloaded, err := config.LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	named, ok := reloaded.Providers.GetNamed("openai")
	if !ok {
		t.Fatal("GetNamed(openai) reported no entry after the save")
	}
	if named.APIKey != "sk-oai-migrated" {
		t.Errorf("GetNamed(openai).APIKey = %q, want the migrated key", named.APIKey)
	}
}
