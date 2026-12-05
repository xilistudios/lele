package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xilistudios/lele/pkg/config"
)

func blockConfigWrites(t *testing.T) {
	t.Helper()

	cfgPath := config.DefaultConfigPath()
	if err := os.RemoveAll(cfgPath); err != nil {
		t.Fatalf("remove config: %v", err)
	}
	if err := os.Mkdir(cfgPath, 0o755); err != nil {
		t.Fatalf("mkdir config path: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(cfgPath) })

	if err := config.SaveConfig(cfgPath, config.DefaultConfig()); err == nil {
		t.Fatal("setup: writing over a directory should fail")
	}
}

func TestSystemSettingsToggleSurfacesSaveError(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	blockConfigWrites(t)

	m.settingsSection = sysSubViewName(sysGroupSession)
	m.loadSessionSettings()
	m.modalMode = ModalSettingsSystemEdit
	m.modalSelectedIdx = sessionFieldEphemeral

	before := m.cfg.Session.Ephemeral
	_ = m.handleSessionEnter()

	if m.formError == "" {
		t.Fatal("failed config save is not reported")
	}
	if m.cfg.Session.Ephemeral != before {
		t.Fatalf("in-memory ephemeral = %v after a failed save, want the persisted value %v", m.cfg.Session.Ephemeral, before)
	}
	if view := m.renderActiveModal(); !strings.Contains(view, "✗") {
		t.Fatalf("settings screen does not render the save error:\n%s", view)
	}

	if err := os.RemoveAll(config.DefaultConfigPath()); err != nil {
		t.Fatalf("unblock config path: %v", err)
	}
	_ = m.handleSessionEnter()
	if m.formError != "" {
		t.Fatalf("error survived a successful save: %q", m.formError)
	}
	if m.cfg.Session.Ephemeral == before {
		t.Fatal("toggle did not apply once the config was writable")
	}
}

func TestAgentDefaultsToggleSurfacesSaveError(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	blockConfigWrites(t)

	m.settingsAgentID = ""
	m.loadAgentDetail("")
	m.modalMode = ModalSettingsAgentEdit
	m.modalSelectedIdx = defaultsFieldRestrictToWorkspace

	before := m.cfg.Agents.Defaults.RestrictToWorkspace
	_ = m.handleDefaultsEditEnter()

	if m.formError == "" {
		t.Fatal("failed config save is not reported")
	}
	if m.cfg.Agents.Defaults.RestrictToWorkspace != before {
		t.Fatalf("in-memory restrict_to_workspace = %v after a failed save, want %v", m.cfg.Agents.Defaults.RestrictToWorkspace, before)
	}
	if view := m.renderActiveModal(); !strings.Contains(view, "✗") {
		t.Fatalf("agent defaults screen does not render the save error:\n%s", view)
	}
}

func TestSystemSettingsTextEditSurfacesSaveError(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	blockConfigWrites(t)

	m.settingsSection = sysSubViewName(sysGroupGateway)
	m.loadGatewaySettings()
	m.modalMode = ModalSettingsSystemEdit
	m.settingsEditField = "gatewayHost"
	before := m.cfg.Gateway.Host

	m.handleSystemSettingsInput("probe-host")

	if m.formError == "" {
		t.Fatal("failed config save is not reported")
	}
	if m.cfg.Gateway.Host != before {
		t.Fatalf("in-memory gateway host = %q after a failed save, want %q", m.cfg.Gateway.Host, before)
	}
	if view := m.renderActiveModal(); !strings.Contains(view, "✗") {
		t.Fatalf("settings edit does not render the save error:\n%s", view)
	}
}

func TestLanguageSelectSurfacesSaveError(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	blockConfigWrites(t)

	m.settingsSection = sysSubViewName(sysGroupLanguage)
	m.loadLanguageSettings()
	m.modalMode = ModalSettingsSystemEdit
	before := m.cfg.Language

	target := -1
	for i, code := range m.modalLangCodes {
		if code != "" && code != before {
			target = i
			break
		}
	}
	if target < 0 {
		t.Fatalf("no other builtin language in %v", m.modalLangCodes)
	}
	m.modalSelectedIdx = target
	_ = m.handleLanguageEnter()

	if m.formError == "" {
		t.Fatal("failed config save is not reported")
	}
	if m.cfg.Language != before {
		t.Fatalf("in-memory language = %q after a failed save, want %q", m.cfg.Language, before)
	}
	if view := m.renderActiveModal(); !strings.Contains(view, "✗") {
		t.Fatalf("language screen does not render the save error:\n%s", view)
	}
}

func TestConfigBaselineTracksSuccessfulSaves(t *testing.T) {
	m := newTestModel(t)
	if m.configBaseline == nil {
		t.Fatal("model has no config baseline")
	}

	cfgPath := config.DefaultConfigPath()
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	if err := m.saveConfigToDisk(); err != nil {
		t.Fatalf("save config: %v", err)
	}
	m.cfg.Logs.Enabled = true
	if err := m.saveConfigToDisk(); err != nil {
		t.Fatalf("save config: %v", err)
	}
	if m.configBaseline.Logs.Enabled != true {
		t.Fatal("baseline not updated after a successful save")
	}
}

func TestAgentDeleteSurfacesSaveError(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	m.cfg.Agents.List = []config.AgentConfig{
		{ID: "coder", Name: "Coder", Default: true},
		{ID: "writer", Name: "Writer"},
	}
	if err := m.saveConfigToDisk(); err != nil {
		t.Fatalf("save agents: %v", err)
	}
	blockConfigWrites(t)

	m.modalMode = ModalSettingsAgentEdit
	m.settingsAgentID = "writer"
	m.loadAgentDetail("writer")
	m.settingsEditField = "confirmDelete"

	m.handleAgentSettingsInput("y")

	if m.formError == "" {
		t.Fatal("failed agent delete is not reported")
	}
	if m.findAgent("writer") == nil {
		t.Fatal("agent was deleted although the config could not be saved")
	}
	if view := m.renderActiveModal(); !strings.Contains(view, "✗") {
		t.Fatalf("settings screen does not render the delete error:\n%s", view)
	}

	if err := os.RemoveAll(config.DefaultConfigPath()); err != nil {
		t.Fatalf("unblock config path: %v", err)
	}
	m.settingsAgentID = "writer"
	m.settingsEditField = "confirmDelete"
	m.handleAgentSettingsInput("y")

	if m.formError != "" {
		t.Fatalf("error survived a successful delete: %q", m.formError)
	}
	if m.findAgent("writer") != nil {
		t.Fatal("agent survived a successful delete")
	}
}
