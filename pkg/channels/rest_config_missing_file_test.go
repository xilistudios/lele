package channels

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPutConfigOverMissingFileDoesNotWriteEnvironmentSecrets(t *testing.T) {
	envSecrets := map[string]string{
		"LELE_CHANNELS_TELEGRAM_TOKEN":     "sk-env-telegram-secret",
		"LELE_PROVIDERS_ANTHROPIC_API_KEY": "sk-env-anthropic-secret",
		"LELE_TOOLS_WEB_BRAVE_API_KEY":     "sk-env-brave-secret",
	}
	for name, value := range envSecrets {
		t.Setenv(name, value)
	}

	path := filepath.Join(t.TempDir(), "config.json")
	nc := &NativeChannel{configPath: path}

	document := getConfigDocument(t, nc)
	defaults := document["agents"].(map[string]interface{})["defaults"].(map[string]interface{})
	defaults["workspace"] = "/ws"
	defaults["max_tokens"] = float64(4096)
	document["gateway"].(map[string]interface{})["port"] = float64(9090)

	w := putConfigDocument(t, nc, document)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT /config status = %d: %s", w.Code, w.Body.String())
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("PUT /config over a missing file wrote nothing: %v", err)
	}
	for name, value := range envSecrets {
		if strings.Contains(string(data), value) {
			t.Fatalf("PUT /config over a missing config.json wrote the %s environment secret into the file: %s", name, data)
		}
	}
	if got := diskSecret(t, path, "gateway.port"); got != float64(9090) {
		t.Fatalf("gateway.port on disk = %v, want 9090 (the edit must be saved): %s", got, data)
	}
	if got := diskSecret(t, path, "agents.defaults.max_tokens"); got != float64(4096) {
		t.Fatalf("agents.defaults.max_tokens on disk = %v, want 4096 (the edit must be saved): %s", got, data)
	}
}
