package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEditableDocumentMissingFileIgnoresEnvironmentSecrets(t *testing.T) {
	t.Setenv("LELE_CHANNELS_TELEGRAM_TOKEN", "sk-env-telegram-secret")
	t.Setenv("LELE_PROVIDERS_ANTHROPIC_API_KEY", "sk-env-anthropic-secret")
	t.Setenv("LELE_TOOLS_WEB_BRAVE_API_KEY", "sk-env-brave-secret")

	path := filepath.Join(t.TempDir(), "config.json")

	doc, meta, err := LoadEditableDocument(path)
	if err != nil {
		t.Fatalf("LoadEditableDocument: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("loading a document created %s; nothing must be written", path)
	}
	if len(meta.SecretsByPath) != 0 {
		t.Fatalf("SecretsByPath = %v, want empty: no file means no stored secret", meta.SecretsByPath)
	}

	if token := doc.Channels.Telegram.Token; token.Mode != SecretModeEmpty || token.Value != "" {
		t.Fatalf("channels.telegram.token = %#v, want an empty secret: the value came from the environment and is not stored in any file", token)
	}
	if len(doc.Providers) != 0 {
		t.Fatalf("providers = %#v, want empty: an environment key is not a stored provider", doc.Providers)
	}
	if key := doc.Tools.Web.Brave.APIKey; key.Mode != SecretModeEmpty || key.Value != "" {
		t.Fatalf("tools.web.brave.api_key = %#v, want an empty secret: the value came from the environment", key)
	}

	if doc.Agents.Defaults.Workspace != DefaultConfig().Agents.Defaults.Workspace {
		t.Fatalf("agents.defaults.workspace = %q, want the default %q: a missing file must show defaults, not the env-applied runtime", doc.Agents.Defaults.Workspace, DefaultConfig().Agents.Defaults.Workspace)
	}
}
