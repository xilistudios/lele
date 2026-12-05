package config

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestProviderEnvAPIKeyReachesNamedProviders(t *testing.T) {
	t.Setenv("LELE_PROVIDERS_ANTHROPIC_API_KEY", "sk-env-anthropic")

	path := writeSaveFixture(t, `{"providers":{"anthropic":{"api_base":"https://file.example","models":{"sonnet":{"model":"claude-sonnet-4"}}}}}`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	named, ok := cfg.Providers.GetNamed("anthropic")
	if !ok {
		t.Fatal("GetNamed(anthropic) reported no entry")
	}
	if named.APIKey != "sk-env-anthropic" {
		t.Errorf("GetNamed(anthropic).APIKey = %q, want the LELE_PROVIDERS_ANTHROPIC_API_KEY value", named.APIKey)
	}
	if named.APIBase != "https://file.example" {
		t.Errorf("GetNamed(anthropic).APIBase = %q, want the file value: an env key must not reset the rest of the provider", named.APIBase)
	}
	if !cfg.HasUsableProvider() {
		t.Error("HasUsableProvider() = false although the file carries a model and the env carries the key")
	}
}

func TestProviderEnvOverridesWithoutProvidersSection(t *testing.T) {
	t.Setenv("LELE_PROVIDERS_OPENAI_API_KEY", "sk-env-openai")

	path := writeSaveFixture(t, `{"language":"en"}`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	named, ok := cfg.Providers.GetNamed("openai")
	if !ok {
		t.Fatal("GetNamed(openai) reported no entry")
	}
	if named.APIKey != "sk-env-openai" {
		t.Errorf("GetNamed(openai).APIKey = %q, want the LELE_PROVIDERS_OPENAI_API_KEY value", named.APIKey)
	}
}

func TestProviderEnvOverridesEveryField(t *testing.T) {
	t.Setenv("LELE_PROVIDERS_MY_PROXY_API_KEY", "sk-env-custom")
	t.Setenv("LELE_PROVIDERS_MY_PROXY_API_BASE", "https://env.example/v1")
	t.Setenv("LELE_PROVIDERS_MY_PROXY_PROXY", "http://proxy.lan:3128")
	t.Setenv("LELE_PROVIDERS_MY_PROXY_AUTH_METHOD", "oauth")
	t.Setenv("LELE_PROVIDERS_MY_PROXY_CONNECT_MODE", "websocket")

	path := writeSaveFixture(t, `{"providers":{"my-proxy":{"type":"openai","api_base":"https://file.example/v1"}}}`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	named, ok := cfg.Providers.GetNamed("my-proxy")
	if !ok {
		t.Fatalf("GetNamed(my-proxy) reported no entry: %v", cfg.Providers.ListNamed())
	}
	want := NamedProviderConfig{
		Type: "openai",
		ProviderConfig: ProviderConfig{
			APIKey:      "sk-env-custom",
			APIBase:     "https://env.example/v1",
			Proxy:       "http://proxy.lan:3128",
			AuthMethod:  "oauth",
			ConnectMode: "websocket",
		},
	}
	if !reflect.DeepEqual(named, want) {
		t.Fatalf("GetNamed(my-proxy) = %#v, want %#v", named, want)
	}
}

func TestProviderEnvOverridesAreNotPersisted(t *testing.T) {
	t.Setenv("LELE_PROVIDERS_ANTHROPIC_API_KEY", "sk-env-anthropic")

	path := writeSaveFixture(t, `{"gateway":{"host":"127.0.0.1","port":8080}}`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.Gateway.Port = 9090
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	saved := readSavedString(t, path)
	if strings.Contains(saved, "sk-env-anthropic") {
		t.Fatalf("env-provided provider key was written to config.json:\n%s", saved)
	}
	parsed := readSavedJSON(t, path)
	if keys := sortedKeys(t, parsed); !reflect.DeepEqual(keys, []string{"gateway"}) {
		t.Fatalf("saved top-level keys = %v, want exactly [gateway]: env provider overrides must not be persisted", keys)
	}
}
func TestProviderEnvOverridesOpenAIWebSearch(t *testing.T) {
	const envName = "LELE_PROVIDERS_OPENAI_WEB_SEARCH"
	falseValue, trueValue := false, true

	cases := []struct {
		name  string
		file  string
		env   string
		unset bool
		want  *bool
	}{
		{
			name: "disabled without an openai entry",
			file: `{"providers":{"anthropic":{"api_key":"sk-file"}}}`,
			env:  "false",
			want: &falseValue,
		},
		{
			name: "disabled over an openai entry that does not set web_search",
			file: `{"providers":{"openai":{"api_key":"sk-file"}}}`,
			env:  "false",
			want: &falseValue,
		},
		{
			name: "enabled over an openai entry that disabled it",
			file: `{"providers":{"openai":{"api_key":"sk-file","web_search":false}}}`,
			env:  "true",
			want: &trueValue,
		},
		{
			name:  "file value kept when the variable is unset",
			file:  `{"providers":{"openai":{"api_key":"sk-file","web_search":false}}}`,
			unset: true,
			want:  &falseValue,
		},
		{
			name:  "unset and absent stays nil",
			file:  `{"providers":{"openai":{"api_key":"sk-file"}}}`,
			unset: true,
			want:  nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envName, "placeholder")
			if tc.unset {
				os.Unsetenv(envName)
			} else {
				t.Setenv(envName, tc.env)
			}

			path := writeSaveFixture(t, tc.file)
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatalf("LoadConfig: %v", err)
			}

			named, ok := cfg.Providers.GetNamed("openai")
			if !ok {
				t.Fatal("GetNamed(openai) reported no entry")
			}
			if (named.WebSearch == nil) != (tc.want == nil) {
				t.Fatalf("web_search = %v, want %v", named.WebSearch, tc.want)
			}
			if tc.want != nil && *named.WebSearch != *tc.want {
				t.Fatalf("web_search = %v, want %v", *named.WebSearch, *tc.want)
			}
		})
	}
}
