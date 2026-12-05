package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillsCatalogURLDefaultsToEmpty(t *testing.T) {
	if got := DefaultConfig().Skills.CatalogURL; got != "" {
		t.Fatalf("DefaultConfig().Skills.CatalogURL = %q, want empty so the installer default applies", got)
	}
}

func TestSkillsCatalogURLFromConfigFile(t *testing.T) {
	path := writeSaveFixture(t, `{"skills": {"catalog_url": "https://example.test/skills/index.json"}}`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if got := cfg.Skills.CatalogURL; got != "https://example.test/skills/index.json" {
		t.Fatalf("Skills.CatalogURL = %q, want the configured catalog", got)
	}
}

func TestSkillsCatalogURLFromEnv(t *testing.T) {
	t.Setenv("LELE_SKILLS_CATALOG_URL", "https://env.test/skills/index.json")

	path := writeSaveFixture(t, `{}`)
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if got := cfg.Skills.CatalogURL; got != "https://env.test/skills/index.json" {
		t.Fatalf("Skills.CatalogURL = %q, want the LELE_SKILLS_CATALOG_URL override", got)
	}
}

func TestSkillsCatalogURLValidation(t *testing.T) {
	invalid := []string{
		"not-a-url",
		"/relative/index.json",
		"ftp://example.test/skills/index.json",
		"https://",
		"file:///tmp/index.json",
	}

	for _, value := range invalid {
		t.Run("rejects "+value, func(t *testing.T) {
			path := writeSaveFixture(t, `{"skills": {"catalog_url": "`+value+`"}}`)
			_, err := LoadConfig(path)
			if err == nil {
				t.Fatalf("LoadConfig accepted skills.catalog_url %q", value)
			}
			if !strings.Contains(err.Error(), "skills.catalog_url") {
				t.Fatalf("error = %v, want it to name skills.catalog_url", err)
			}
		})
	}

	valid := []string{
		"https://raw.githubusercontent.com/xilistudios/awesome-lele/main/skills/index.json",
		"http://localhost:8099/catalog.json",
	}

	for _, value := range valid {
		t.Run("accepts "+value, func(t *testing.T) {
			path := writeSaveFixture(t, `{"skills": {"catalog_url": "`+value+`"}}`)
			if _, err := LoadConfig(path); err != nil {
				t.Fatalf("LoadConfig rejected skills.catalog_url %q: %v", value, err)
			}
		})
	}
}

func TestReloadPicksUpSkillsCatalogURL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"skills": {"catalog_url": "https://first.test/index.json"}}`), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	if err := os.WriteFile(path, []byte(`{"skills": {"catalog_url": "https://second.test/index.json"}}`), 0600); err != nil {
		t.Fatalf("rewrite config: %v", err)
	}
	if err := cfg.Reload(path); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := cfg.Skills.CatalogURL; got != "https://second.test/index.json" {
		t.Fatalf("Skills.CatalogURL after Reload = %q, want the new value", got)
	}
}

func TestSaveEditableDocumentPreservesSkillsSection(t *testing.T) {
	path := writeSaveFixture(t, `{
  "agents": {"defaults": {"model": "deepseek-v4-pro"}},
  "skills": {"catalog_url": "https://mirror.test/skills/index.json"}
}`)

	doc, _, err := LoadEditableDocument(path)
	if err != nil {
		t.Fatalf("LoadEditableDocument: %v", err)
	}
	doc.Agents.Defaults.MaxTokens = 2048
	if err := SaveEditableDocument(path, doc); err != nil {
		t.Fatalf("SaveEditableDocument: %v", err)
	}

	section := savedSection(t, readSavedJSON(t, path), "skills")
	if section["catalog_url"] != "https://mirror.test/skills/index.json" {
		t.Fatalf("saved skills.catalog_url = %v, want the configured catalog preserved", section["catalog_url"])
	}
}
