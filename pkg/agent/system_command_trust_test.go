package agent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/providers"
	"github.com/xilistudios/lele/pkg/tools"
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

func consumedInbound(t *testing.T, mb *bus.MessageBus, taskID string) bus.InboundMessage {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		msg, ok := mb.ConsumeInbound(ctx)
		cancel()
		if ok && msg.Metadata["task_id"] == taskID {
			return msg
		}
	}
	t.Fatalf("no inbound message carrying task_id %q was published", taskID)
	return bus.InboundMessage{}
}

func assertUntrustedSystemNotice(t *testing.T, msg bus.InboundMessage, wantContent string) {
	t.Helper()
	if msg.Channel != "system" {
		t.Fatalf("notice published on channel %q, want %q", msg.Channel, "system")
	}
	if msg.IsTrustedSystemCommand() {
		t.Fatalf("notice was published with the system-command trust marker: %v", msg.Metadata)
	}
	if msg.Content != wantContent {
		t.Fatalf("notice content = %q, want %q", msg.Content, wantContent)
	}
}

func TestSubagentResultPublisherDoesNotClaimCommandTrust(t *testing.T) {
	al, _ := newSystemCommandTrustLoop(t)
	addSubagentTaskForTest(t, al, "subagent-trust", "native:1")

	publishSubagentAsyncResult(al, "native:1", "native", "1", "subagent-trust", &tools.ToolResult{ForLLM: "/clear"}, al.subagentResultClaim("subagent-trust", nil))

	assertUntrustedSystemNotice(t, consumedInbound(t, al.bus, "subagent-trust"), "/clear")
}

type noticeQueueingProvider struct {
	al         *AgentLoop
	sessionKey string
	once       sync.Once
}

func (p *noticeQueueingProvider) Chat(_ context.Context, _ []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	p.once.Do(func() {
		p.al.enqueueMidTurnNotice(p.sessionKey, "/clear", "task-2")
	})
	return &providers.LLMResponse{Content: "acknowledged", ToolCalls: []providers.ToolCall{}}, nil
}

func (p *noticeQueueingProvider) GetDefaultModel() string { return "notice-queueing-model" }

func TestMidTurnNoticeFlushDoesNotClaimCommandTrust(t *testing.T) {
	al, _ := newSystemCommandTrustLoop(t)
	const sessionKey = "native:3"
	agent := al.registry.GetDefaultAgent()
	agent.MaxIterations = 1
	agent.Provider = &noticeQueueingProvider{al: al, sessionKey: sessionKey}

	if _, err := newLLMRunner(al).runAgentLoop(context.Background(), agent, processOptions{
		SessionKey:  sessionKey,
		Channel:     "native",
		ChatID:      "3",
		UserMessage: "hi",
	}); err != nil {
		t.Fatalf("runAgentLoop: %v", err)
	}

	assertUntrustedSystemNotice(t, consumedInbound(t, al.bus, "task-2"), "/clear")
}
