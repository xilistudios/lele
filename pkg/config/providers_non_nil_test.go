package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigKeepsProvidersNonNil(t *testing.T) {
	shapes := []struct {
		name string
		body string
	}{
		{name: "empty object", body: `{}`},
		{name: "providers key absent", body: `{"language":"en"}`},
		{name: "providers explicit null", body: `{"providers":null}`},
		{name: "providers empty object", body: `{"providers":{}}`},
	}

	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(shape.body), 0o600); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}

			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatalf("LoadConfig(%s): %v", shape.body, err)
			}
			if cfg.Providers == nil {
				t.Fatalf("Providers = nil for %s; a config without a providers section must still carry an empty ProvidersConfig", shape.body)
			}
			if _, ok := cfg.Providers.GetNamed("anthropic"); !ok {
				t.Errorf("GetNamed(anthropic) reported no entry for %s; the runtime provider table must stay addressable", shape.body)
			}
			if cfg.HasUsableProvider() {
				t.Errorf("HasUsableProvider() = true for %s, want false: no provider is configured", shape.body)
			}
		})
	}
}

func TestLoadConfigMissingFileKeepsProvidersNonNil(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Providers == nil {
		t.Fatal("Providers = nil for a missing config.json")
	}
}
