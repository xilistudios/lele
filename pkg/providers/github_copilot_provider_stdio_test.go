package providers

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHubCopilotStdioModeSpawnsTheCLI(t *testing.T) {
	missingCLI := filepath.Join(t.TempDir(), "missing-copilot-cli")
	t.Setenv("COPILOT_CLI_PATH", missingCLI)

	provider, err := NewGitHubCopilotProvider("", "stdio", "gpt-4.1")
	if err != nil {
		t.Fatalf("NewGitHubCopilotProvider(stdio) error = %v, want the mode to be accepted", err)
	}
	t.Cleanup(provider.Close)

	_, err = provider.Chat(t.Context(), []Message{{Role: "user", Content: "hi"}}, nil, "gpt-4.1", nil)
	if err == nil {
		t.Fatal("Chat() error = nil, want the spawn failure of a missing CLI binary")
	}
	if strings.Contains(err.Error(), "session not initialized") {
		t.Fatalf("Chat() error = %q: connect_mode stdio must spawn the CLI, not answer with an uninitialized session", err.Error())
	}
	if !strings.Contains(err.Error(), "stdio") {
		t.Errorf("error = %q, want it to name the stdio connect mode", err.Error())
	}
	if !strings.Contains(err.Error(), missingCLI) {
		t.Errorf("error = %q, want it to carry the CLI path it tried (%q), so the user can install the CLI", err.Error(), missingCLI)
	}
}

func TestGitHubCopilotStdioModeIsDefaultlessButAccepted(t *testing.T) {
	for _, mode := range []string{"stdio", " STDIO "} {
		provider, err := NewGitHubCopilotProvider("", mode, "gpt-4.1")
		if err != nil {
			t.Fatalf("NewGitHubCopilotProvider(%q) error = %v", mode, err)
		}
		if provider.connectMode != githubCopilotConnectModeStdio {
			t.Errorf("connect mode = %q, want %q", provider.connectMode, githubCopilotConnectModeStdio)
		}
	}
}
