package tui

import (
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/xilistudios/lele/pkg/config"
)

func blockedOnboardingModel(t *testing.T) *Model {
	t.Helper()

	m := obFinalizedModel(t)
	m.providerSelectedName = "openai"
	if err := m.saveConfigToDisk(); err != nil {
		t.Fatalf("save onboarding config: %v", err)
	}
	blockConfigWrites(t)
	return m
}

func TestOnboardingSaveFailureKeepsOnboardingOpen(t *testing.T) {
	m := blockedOnboardingModel(t)
	m.obVerifying = true

	updated, _ := m.Update(obVerifyResultMsg{success: true, providerName: "openai"})
	mm := updated.(*Model)

	if mm.onboardingStep != obDone {
		t.Fatalf("step = %v, want obDone", mm.onboardingStep)
	}
	if mm.formError == "" {
		t.Fatal("failed onboarding save is not reported")
	}
	if !mm.onboardingActive {
		t.Fatal("onboarding closed although the config could not be saved")
	}
	if mm.cfg.TUI.OnboardingCompleted {
		t.Fatal("failed save kept the completion flag in memory")
	}
	if view := mm.renderOnboarding(); !strings.Contains(view, "✗") {
		t.Fatalf("done screen does not render the save error:\n%s", view)
	}

	updated, _ = mm.handleOnboardingKey(tea.KeyMsg{Type: tea.KeyEnter})
	mm = updated.(*Model)

	if !mm.onboardingActive {
		t.Fatal("Enter closed onboarding after a failed save")
	}
	if mm.formError == "" {
		t.Fatal("Enter dismissed the save error")
	}
	if view := mm.renderOnboarding(); !strings.Contains(view, "✗") {
		t.Fatalf("save error is not visible after Enter:\n%s", view)
	}
}

func TestOnboardingSaveFailureKeepsPickedProviderAndModel(t *testing.T) {
	m := blockedOnboardingModel(t)
	m.obVerifying = true

	updated, _ := m.Update(obVerifyResultMsg{success: true, providerName: "openai"})
	mm := updated.(*Model)

	if mm.cfg.Agents.Defaults.Provider != "" || mm.cfg.Agents.Defaults.Model != "" {
		t.Fatalf("unsaved defaults kept in memory: provider=%q model=%q",
			mm.cfg.Agents.Defaults.Provider, mm.cfg.Agents.Defaults.Model)
	}
	if mm.obProviderName != "openai" || mm.obModelName != "gpt-4o" {
		t.Fatalf("picked provider/model lost from the form: provider=%q model=%q",
			mm.obProviderName, mm.obModelName)
	}

	if err := os.RemoveAll(config.DefaultConfigPath()); err != nil {
		t.Fatalf("unblock config path: %v", err)
	}

	updated, _ = mm.handleOnboardingKey(tea.KeyMsg{Type: tea.KeyEnter})
	mm = updated.(*Model)

	if mm.onboardingActive {
		t.Fatal("onboarding stayed open after the config was saved")
	}
	if mm.formError != "" {
		t.Fatalf("error survived a successful save: %q", mm.formError)
	}

	saved, err := config.LoadConfig(config.DefaultConfigPath())
	if err != nil {
		t.Fatalf("load saved config: %v", err)
	}
	if !saved.TUI.OnboardingCompleted {
		t.Fatal("onboarding completion was not persisted")
	}
	if saved.Agents.Defaults.Provider != "openai" || saved.Agents.Defaults.Model != "gpt-4o" {
		t.Fatalf("picked defaults were not retried: provider=%q model=%q",
			saved.Agents.Defaults.Provider, saved.Agents.Defaults.Model)
	}
}
