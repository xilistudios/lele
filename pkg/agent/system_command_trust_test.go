package agent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/providers"
)

type systemCommandTrustProvider struct {
	mu       sync.Mutex
	messages [][]providers.Message
}

func (p *systemCommandTrustProvider) Chat(_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	p.mu.Lock()
	p.messages = append(p.messages, append([]providers.Message(nil), messages...))
	p.mu.Unlock()
	return &providers.LLMResponse{Content: "acknowledged", ToolCalls: []providers.ToolCall{}}, nil
}

func (p *systemCommandTrustProvider) GetDefaultModel() string { return "system-command-trust-model" }

func (p *systemCommandTrustProvider) lastUserMessage() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.messages) == 0 {
		return ""
	}
	for i := len(p.messages[len(p.messages)-1]) - 1; i >= 0; i-- {
		msg := p.messages[len(p.messages)-1][i]
		if msg.Role == "user" {
			return msg.Content
		}
	}
	return ""
}

func newSystemCommandTrustLoop(t *testing.T) (*AgentLoop, *systemCommandTrustProvider) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("LELE_CONFIG_DIR", tmpDir)

	cfg := &config.Config{Agents: config.AgentsConfig{Defaults: config.AgentDefaults{
		Workspace:         tmpDir,
		Model:             "test-model",
		MaxTokens:         4096,
		MaxToolIterations: 3,
	}}}
	al := NewAgentLoop(cfg, bus.NewMessageBus())
	t.Cleanup(al.Stop)

	provider := &systemCommandTrustProvider{}
	al.registry.GetDefaultAgent().Provider = provider
	return al, provider
}

func seedSystemCommandTrustSession(t *testing.T, al *AgentLoop, sessionKey string) {
	t.Helper()
	agent := al.registry.GetDefaultAgent()
	agent.Sessions.AddMessage(sessionKey, "user", "hello")
	agent.Sessions.AddMessage(sessionKey, "assistant", "hi there")
	if err := agent.Sessions.Save(sessionKey); err != nil {
		t.Fatalf("save session: %v", err)
	}
}

func TestSubagentResultStartingWithCommandIsNotExecuted(t *testing.T) {
	al, provider := newSystemCommandTrustLoop(t)
	const sessionKey = "native:1"
	seedSystemCommandTrustSession(t, al, sessionKey)

	_, err := al.messageProcessor.processSystemMessage(context.Background(), bus.InboundMessage{
		Channel:    "system",
		SenderID:   midTurnNoticeSender,
		ChatID:     "native:1",
		SessionKey: sessionKey,
		Content:    "/clear",
		Metadata:   map[string]string{"task_id": "task-1"},
	})
	if err != nil {
		t.Fatalf("processSystemMessage: %v", err)
	}

	agent := al.registry.GetDefaultAgent()
	if count := agent.Sessions.GetTotalMessageCount(sessionKey); count == 0 {
		t.Fatal("subagent result starting with /clear wiped the parent session history")
	}
	history := agent.Sessions.GetHistory(sessionKey)
	var seen []string
	for _, msg := range history {
		seen = append(seen, msg.Content)
	}
	joined := strings.Join(seen, "\n")
	if !strings.Contains(joined, "hello") || !strings.Contains(joined, "hi there") {
		t.Fatalf("parent session history was altered by a subagent result, history = %q", joined)
	}

	if got := provider.lastUserMessage(); !strings.Contains(got, "/clear") || !strings.HasPrefix(got, midTurnNoticePrefix) {
		t.Fatalf("subagent result was not routed as plain content, model saw %q", got)
	}
}

func TestTrustedSystemCommandStillExecutes(t *testing.T) {
	al, _ := newSystemCommandTrustLoop(t)
	const sessionKey = "telegram:12345"
	seedSystemCommandTrustSession(t, al, sessionKey)

	_, err := al.messageProcessor.processSystemMessage(context.Background(), bus.InboundMessage{
		Channel:    "system",
		SenderID:   "user1",
		ChatID:     "telegram:12345",
		SessionKey: sessionKey,
		Content:    "/clear",
		Metadata: map[string]string{
			"message_id":              "67890",
			bus.MetadataSystemCommand: "true",
		},
	})
	if err != nil {
		t.Fatalf("processSystemMessage: %v", err)
	}

	agent := al.registry.GetDefaultAgent()
	if count := agent.Sessions.GetTotalMessageCount(sessionKey); count != 0 {
		t.Fatalf("trusted /clear did not clear the session: %d messages left", count)
	}
}

func TestSubagentResultPublisherDoesNotClaimCommandTrust(t *testing.T) {
	msg := bus.InboundMessage{
		Channel:  "system",
		SenderID: midTurnNoticeSender,
		Content:  "/clear",
		Metadata: map[string]string{"task_id": "task-1"},
	}
	if msg.IsTrustedSystemCommand() {
		t.Fatal("a subagent result message must not be trusted as a system command")
	}
}
