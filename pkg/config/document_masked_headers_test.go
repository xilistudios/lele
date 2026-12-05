package config

import (
	"encoding/json"
	"strings"
	"testing"
)

const headerSecretsFixture = `{
	"agents": {"defaults": {"workspace": "/ws", "provider": "openai", "model": "gpt-4", "max_tokens": 4096}},
	"providers": {
		"openai": {
			"type": "openai",
			"api_key": "sk-openai",
			"api_base": "https://api.example/v1",
			"headers": {
				"Authorization": "Bearer sk-header-secret",
				"X-Api-Key": "sk-header-2",
				"X-Trace": "trace-1"
			}
		}
	}
}`

func TestMaskedCopy_MasksProviderHeaderValues(t *testing.T) {
	doc := loadFixtureDocument(t, headerSecretsFixture)

	masked, err := doc.MaskedCopy()
	if err != nil {
		t.Fatalf("MaskedCopy: %v", err)
	}

	headers := masked.Providers["openai"].Headers
	if len(headers) != 3 {
		t.Fatalf("masked headers = %v, want the three header names kept", headers)
	}
	for name, value := range headers {
		if value != "" {
			t.Errorf("masked header %q = %q, want it blanked", name, value)
		}
	}

	encoded, err := json.Marshal(masked)
	if err != nil {
		t.Fatalf("marshal masked doc: %v", err)
	}
	for _, secret := range []string{"sk-header-secret", "sk-header-2"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("masked document still contains the header secret %q: %s", secret, encoded)
		}
	}

	if doc.Providers["openai"].Headers["Authorization"] != "Bearer sk-header-secret" {
		t.Fatalf("MaskedCopy mutated the source headers: %v", doc.Providers["openai"].Headers)
	}
}

func TestRestoreMaskedSecrets_RestoresProviderHeaderValues(t *testing.T) {
	doc := loadFixtureDocument(t, headerSecretsFixture)

	masked, err := doc.MaskedCopy()
	if err != nil {
		t.Fatalf("MaskedCopy: %v", err)
	}

	stored := doc.SecretValues()
	masked.RestoreMaskedSecrets(stored)

	headers := masked.Providers["openai"].Headers
	if headers["Authorization"] != "Bearer sk-header-secret" {
		t.Errorf("Authorization = %q, want the stored value restored", headers["Authorization"])
	}
	if headers["X-Api-Key"] != "sk-header-2" {
		t.Errorf("X-Api-Key = %q, want the stored value restored", headers["X-Api-Key"])
	}
	if headers["X-Trace"] != "trace-1" {
		t.Errorf("X-Trace = %q, want the stored value restored", headers["X-Trace"])
	}
}

func TestRestoreMaskedSecrets_HeaderEditsWin(t *testing.T) {
	doc := loadFixtureDocument(t, headerSecretsFixture)

	stored := doc.SecretValues()

	incoming, err := doc.MaskedCopy()
	if err != nil {
		t.Fatalf("MaskedCopy: %v", err)
	}
	incoming.Providers["openai"].Headers["Authorization"] = "Bearer rotated"
	incoming.Providers["openai"].Headers["X-New"] = "fresh"
	delete(incoming.Providers["openai"].Headers, "X-Trace")

	incoming.RestoreMaskedSecrets(stored)

	headers := incoming.Providers["openai"].Headers
	if headers["Authorization"] != "Bearer rotated" {
		t.Errorf("Authorization = %q, want the client value to win", headers["Authorization"])
	}
	if headers["X-New"] != "fresh" {
		t.Errorf("X-New = %q, want the added header kept", headers["X-New"])
	}
	if _, ok := headers["X-Trace"]; ok {
		t.Errorf("X-Trace came back after the client removed it: %v", headers)
	}
	if headers["X-Api-Key"] != "sk-header-2" {
		t.Errorf("X-Api-Key = %q, want the stored value restored", headers["X-Api-Key"])
	}
}

func TestRestoreMaskedSecrets_RemovedProviderHeadersStayRemoved(t *testing.T) {
	doc := loadFixtureDocument(t, headerSecretsFixture)
	stored := doc.SecretValues()

	incoming := loadFixtureDocument(t, headerSecretsFixture)
	delete(incoming.Providers, "openai")

	incoming.RestoreMaskedSecrets(stored)

	if _, ok := incoming.Providers["openai"]; ok {
		t.Fatalf("a provider removed from the document came back: %v", incoming.Providers)
	}
}

func TestSaveDocumentKeepsPlaceholderHeaderValuesAfterMaskedRoundTrip(t *testing.T) {
	const fixture = `{
		"agents": {"defaults": {"workspace": "/ws", "provider": "gw", "model": "gpt-4", "max_tokens": 4096}},
		"providers": {"gw": {"type": "openai", "api_key": "k", "api_base": "https://proxy.example/v1",
			"headers": {"Authorization": "{{ENV_LELE_TEST_GW_TOKEN}}", "x-opencode-session": "{{session}}"}}}
	}`
	path := writeSaveFixture(t, fixture)

	doc, _, err := LoadEditableDocument(path)
	if err != nil {
		t.Fatalf("LoadEditableDocument: %v", err)
	}
	stored := doc.SecretValues()
	masked, err := doc.MaskedCopy()
	if err != nil {
		t.Fatalf("MaskedCopy: %v", err)
	}
	masked.RestoreMaskedSecrets(stored)
	if err := SaveEditableDocument(path, masked); err != nil {
		t.Fatalf("SaveEditableDocument: %v", err)
	}

	saved := readSavedString(t, path)
	if !strings.Contains(saved, "{{ENV_LELE_TEST_GW_TOKEN}}") || !strings.Contains(saved, "{{session}}") {
		t.Fatalf("header placeholders were lost by the masked round-trip:\n%s", saved)
	}
}
