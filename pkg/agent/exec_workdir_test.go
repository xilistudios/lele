package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/providers"
)

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolving %s: %v", dir, err)
	}
	return resolved
}

func newWorkDirTestLoop(t *testing.T, workspace string) *AgentLoop {
	t.Helper()
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Workspace:         workspace,
				Model:             "test-model",
				MaxTokens:         4096,
				MaxToolIterations: 3,
			},
		},
		Providers: &config.ProvidersConfig{
			Anthropic: config.ProviderConfig{APIKey: "test-key"},
		},
	}
	return NewAgentLoop(cfg, bus.NewMessageBus())
}

func TestProcessMessage_WorkDirMetadataRedirectsExec(t *testing.T) {
	agentWorkspace := resolvedTempDir(t)
	openedDir := resolvedTempDir(t)
	al := newWorkDirTestLoop(t, agentWorkspace)

	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("no default agent")
	}
	agent.Provider = &senderTestProvider{
		toolCall: providers.ToolCall{
			ID:        "call-workdir",
			Name:      "exec",
			Arguments: map[string]interface{}{"command": "pwd"},
		},
		repeats: 1,
	}

	sessionKey := "tui:chat:workdir"
	msg := bus.InboundMessage{
		Channel:    "native",
		SenderID:   "tui",
		ChatID:     sessionKey,
		SessionKey: sessionKey,
		Content:    "donde estoy",
		Metadata:   map[string]string{bus.MetadataWorkDir: openedDir},
	}
	if _, err := al.messageProcessor.processMessage(context.Background(), msg); err != nil {
		t.Fatalf("processMessage: %v", err)
	}

	ranInOpenedDir := false
	ranInAgentWorkspace := false
	for _, m := range agent.Sessions.GetHistory(sessionKey) {
		if m.Role != "tool" {
			continue
		}
		if strings.Contains(m.Content, openedDir) {
			ranInOpenedDir = true
		}
		if agentWorkspace != openedDir && strings.Contains(m.Content, agentWorkspace) {
			ranInAgentWorkspace = true
		}
	}
	if !ranInOpenedDir {
		t.Fatalf("exec did not run in the work dir %q; history: %+v", openedDir, agent.Sessions.GetHistory(sessionKey))
	}
	if ranInAgentWorkspace {
		t.Errorf("exec ran in the agent workspace %q instead of the work dir %q", agentWorkspace, openedDir)
	}
}

func TestProcessMessage_ExecRunsInAgentWorkspaceWithoutWorkDirMetadata(t *testing.T) {
	agentWorkspace := resolvedTempDir(t)
	al := newWorkDirTestLoop(t, agentWorkspace)

	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("no default agent")
	}
	agent.Provider = &senderTestProvider{
		toolCall: providers.ToolCall{
			ID:        "call-default-dir",
			Name:      "exec",
			Arguments: map[string]interface{}{"command": "pwd"},
		},
		repeats: 1,
	}

	sessionKey := "telegram:chat:workdir"
	msg := bus.InboundMessage{
		Channel:    "telegram",
		SenderID:   "111",
		ChatID:     "-100123",
		SessionKey: sessionKey,
		Content:    "donde estoy",
		Metadata:   map[string]string{"message_id": "10"},
	}
	if _, err := al.messageProcessor.processMessage(context.Background(), msg); err != nil {
		t.Fatalf("processMessage: %v", err)
	}

	for _, m := range agent.Sessions.GetHistory(sessionKey) {
		if m.Role == "tool" && strings.Contains(m.Content, agentWorkspace) {
			return
		}
	}
	t.Fatalf("exec did not run in the agent workspace %q; history: %+v", agentWorkspace, agent.Sessions.GetHistory(sessionKey))
}
