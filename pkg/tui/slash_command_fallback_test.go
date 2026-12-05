package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xilistudios/lele/pkg/agent"
	"github.com/xilistudios/lele/pkg/tui/i18n"
)

func typeAndSubmit(t *testing.T, m *Model, line string) {
	t.Helper()

	m.chatInput.SetValue(line)
	m.showAutocomplete = false
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
}

func TestBackendCommandsReachTheAgent(t *testing.T) {
	for _, line := range []string{"/stop", "/verbose", "/model gpt-4o", "/group list", "/show model", "/toggle"} {
		t.Run(line, func(t *testing.T) {
			m := newTestModel(t)
			m.width, m.height = 100, 40
			m.showWelcome = false
			m.createNewChat()

			typeAndSubmit(t, m, line)

			if m.pendingUserMessage != line {
				t.Fatalf("pendingUserMessage = %q, want %q", m.pendingUserMessage, line)
			}
			if !m.processing {
				t.Fatal("backend command did not start a turn")
			}
			if got := m.chatInput.Value(); got != "" {
				t.Fatalf("composer = %q, want it cleared after handing the command to the agent", got)
			}
			if m.compactFeedback != "" {
				t.Fatalf("unexpected unknown-command feedback: %q", m.compactFeedback)
			}
		})
	}
}

func TestUnknownCommandKeepsInputAndReportsIt(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	m.showWelcome = false
	m.createNewChat()

	typeAndSubmit(t, m, "/nope")

	if got := m.chatInput.Value(); got != "/nope" {
		t.Fatalf("composer = %q, want the unknown command kept for editing", got)
	}
	if m.pendingUserMessage != "" {
		t.Fatalf("unknown command was published: %q", m.pendingUserMessage)
	}
	if m.compactFeedback == "" {
		t.Fatal("unknown command produced no feedback")
	}
	if !strings.Contains(m.compactFeedback, "/nope") {
		t.Fatalf("feedback = %q, want it to name the command", m.compactFeedback)
	}

	prefix := strings.Split(i18n.T("tui.unknownCommand"), "%s")[0]
	if view := m.View(); !strings.Contains(view, prefix) {
		t.Fatalf("feedback is not rendered in the chat view (want %q):\n%s", prefix, view)
	}
}

func TestUnknownCommandTypoKeepsInput(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	m.showWelcome = false
	m.createNewChat()

	typeAndSubmit(t, m, "/hlep")

	if got := m.chatInput.Value(); got != "/hlep" {
		t.Fatalf("composer = %q, want the typo kept", got)
	}
	if m.pendingUserMessage != "" {
		t.Fatalf("typo was published: %q", m.pendingUserMessage)
	}
}

func TestBackendCommandWithoutAgentLoopIsReportedAsUnknown(t *testing.T) {
	cfg := testModelConfig(t)
	m := NewModel(cfg, nil, nil)
	m.onboardingActive = false
	m.width, m.height = 100, 40
	m.chatInput.SetValue("/stop")
	m.showAutocomplete = false
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if got := m.chatInput.Value(); got != "/stop" {
		t.Fatalf("composer = %q, want the command kept when nothing can run it", got)
	}
	if m.compactFeedback == "" {
		t.Fatal("no feedback when the command cannot reach an agent")
	}
}

func TestEveryAgentCommandIsKnownToTheTUI(t *testing.T) {
	listed := make(map[string]bool, len(allCommands))
	for _, cmd := range allCommands {
		listed[cmd.name] = true
	}

	for _, name := range agent.HandledCommands() {
		if !listed[name] {
			t.Errorf("%s is handled by the agent but missing from allCommands", name)
		}
		if !isBackendCommand(name) {
			t.Errorf("%s is handled by the agent but isBackendCommand says no", name)
		}
	}
}

func TestCommandPaletteHasNoDuplicates(t *testing.T) {
	seen := make(map[string]bool, len(allCommands))
	for _, cmd := range allCommands {
		if seen[cmd.name] {
			t.Errorf("%s is listed more than once in allCommands", cmd.name)
		}
		seen[cmd.name] = true
		if cmd.description == "" {
			t.Errorf("%s has an empty description", cmd.name)
		}
	}
}

func TestBackendCommandsAreListedInAutocomplete(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40

	m.filterAutocomplete("/")
	names := autocompleteNames(m.autocompleteItems)

	for _, name := range agent.HandledCommands() {
		if !containsName(names, name) {
			t.Errorf("%s (handled by the agent) is missing from the / autocomplete", name)
		}
	}
}
