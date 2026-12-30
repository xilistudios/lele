package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/tools"
)

func newFeedbackAgentLoop(t *testing.T, bindings []config.AgentBinding) (*AgentLoop, *bus.MessageBus, map[string]*requestRecordingProvider) {
	t.Helper()

	tmpDir, err := os.MkdirTemp("", "agent-feedback-*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(tmpDir) })
	t.Setenv("LELE_CONFIG_DIR", tmpDir)

	coderWorkspace := filepath.Join(tmpDir, "ws-coder")
	if err := os.MkdirAll(coderWorkspace, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", coderWorkspace, err)
	}

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Workspace:         tmpDir,
				Model:             "test-model",
				MaxTokens:         4096,
				MaxToolIterations: 10,
			},
			List: []config.AgentConfig{
				{ID: "main", Default: true, Workspace: tmpDir},
				{ID: "coder", Workspace: coderWorkspace},
			},
		},
		Providers: &config.ProvidersConfig{
			Anthropic: config.ProviderConfig{APIKey: "test-key"},
		},
		Bindings: bindings,
	}

	msgBus := bus.NewMessageBus()
	al := NewAgentLoop(cfg, msgBus)
	t.Cleanup(al.Stop)

	providersByAgent := make(map[string]*requestRecordingProvider, 2)
	for _, id := range []string{"main", "coder"} {
		agent, ok := al.registry.GetAgent(id)
		if !ok || agent == nil {
			t.Fatalf("agent %q missing from the registry", id)
		}
		provider := newRequestRecordingProvider(id + " answer")
		agent.Provider = provider
		agent.Candidates = nil
		providersByAgent[id] = provider
	}
	return al, msgBus, providersByAgent
}

func drainOutboundNow(t *testing.T, msgBus *bus.MessageBus) []bus.OutboundMessage {
	t.Helper()

	_, _, _, outboundLen, _, _ := msgBus.Stats()
	outbound := make([]bus.OutboundMessage, 0, outboundLen)
	for range outboundLen {
		msg, ok := recvOutbound(t, msgBus, 2*time.Second)
		if !ok {
			t.Fatalf("outbound queue drained early: got %d of %d messages", len(outbound), outboundLen)
		}
		outbound = append(outbound, msg)
	}
	return outbound
}

func runQueuedFeedbackTurn(t *testing.T, al *AgentLoop, msgBus *bus.MessageBus, sessionKey, content string) []bus.OutboundMessage {
	t.Helper()

	delivery, err := al.SendFeedback(sessionKey, content)
	if err != nil {
		t.Fatalf("SendFeedback returned error: %v", err)
	}
	if delivery != feedbackDeliveryQueued {
		t.Fatalf("delivery = %q, want %q", delivery, feedbackDeliveryQueued)
	}

	inbound, ok := recvInbound(t, msgBus, 2*time.Second)
	if !ok {
		t.Fatal("no feedback inbound was queued for the idle session")
	}
	if _, err := al.messageProcessor.processMessage(context.Background(), inbound); err != nil {
		t.Fatalf("processMessage returned error: %v", err)
	}
	return drainOutboundNow(t, msgBus)
}

func TestSendFeedback_QueuedFeedbackSkipsCommandDispatch(t *testing.T) {
	cases := []struct {
		name      string
		content   string
		forbidden string
	}{
		{name: "clear", content: "/clear", forbidden: "cleared"},
		{name: "compact", content: "/compact", forbidden: "compact"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := newRequestRecordingProvider("parent answer")
			al, msgBus := newDurableInboundTestLoop(t, provider)
			const sessionKey = "session-feedback-command"
			agent := al.registry.GetDefaultAgent()
			agent.Sessions.AddMessage(sessionKey, "user", "earlier question")
			agent.Sessions.AddMessage(sessionKey, "assistant", "earlier answer")

			outbound := runQueuedFeedbackTurn(t, al, msgBus, sessionKey, tc.content)

			if text := flattenMessages(provider.lastRequest()); !strings.Contains(text, tc.content) {
				t.Errorf("the provider never saw the literal feedback %q:\n%s", tc.content, text)
			}

			history := flattenMessages(agent.Sessions.GetHistory(sessionKey))
			if !strings.Contains(history, "earlier question") || !strings.Contains(history, "earlier answer") {
				t.Errorf("the session history was rewritten by %q:\n%s", tc.content, history)
			}
			if !strings.Contains(history, tc.content) {
				t.Errorf("the session history does not record the feedback %q:\n%s", tc.content, history)
			}

			for _, msg := range outbound {
				if strings.Contains(strings.ToLower(msg.Content), tc.forbidden) {
					t.Errorf("the feedback turn answered with a command response: %q", msg.Content)
				}
				if msg.Channel != feedbackChannel {
					t.Errorf("feedback response went out on channel %q, want %q", msg.Channel, feedbackChannel)
				}
			}
		})
	}
}

func TestSendFeedback_QueuedFeedbackSkipsHarnessCommands(t *testing.T) {
	al, provider, _, _ := perWorkspaceHarnessLoop(t)
	const sessionKey = "session-feedback-harness"

	runQueuedFeedbackTurn(t, al, al.bus, sessionKey, "/peek")

	if got := lastUserMessage(t, provider); got != "/peek" {
		t.Errorf("the provider saw %q, want the literal feedback", got)
	}
}

func TestSendFeedback_Queued_UsesSessionAgentNotRouteBinding(t *testing.T) {
	al, msgBus, providersByAgent := newFeedbackAgentLoop(t, []config.AgentBinding{
		{AgentID: "coder", Match: config.BindingMatch{Channel: "cli"}},
		{AgentID: "coder", Match: config.BindingMatch{Channel: feedbackChannel, AccountID: "*"}},
	})
	const sessionKey = "session-feedback-route-binding"

	runQueuedFeedbackTurn(t, al, msgBus, sessionKey, "steer the session")

	if got := providersByAgent["coder"].requestCount(); got != 0 {
		t.Errorf("coder answered %d feedback turns, want 0 — the feedback followed a route binding", got)
	}
	if got := providersByAgent["main"].requestCount(); got != 1 {
		t.Errorf("the session agent answered %d feedback turns, want 1", got)
	}
}

func TestSendFeedback_Queued_SessionAgentOverrideWins(t *testing.T) {
	al, msgBus, providersByAgent := newFeedbackAgentLoop(t, []config.AgentBinding{
		{AgentID: "main", Match: config.BindingMatch{Channel: "cli"}},
		{AgentID: "main", Match: config.BindingMatch{Channel: feedbackChannel, AccountID: "*"}},
	})
	const sessionKey = "session-feedback-override"
	al.setSessionAgent(sessionKey, "coder")

	runQueuedFeedbackTurn(t, al, msgBus, sessionKey, "stay on the session agent")

	if got := providersByAgent["main"].requestCount(); got != 0 {
		t.Errorf("main answered %d feedback turns, want 0 — the session override must win", got)
	}
	if got := providersByAgent["coder"].requestCount(); got != 1 {
		t.Errorf("coder answered %d feedback turns, want 1", got)
	}

	coder, ok := al.registry.GetAgent("coder")
	if !ok || coder == nil {
		t.Fatal("coder agent missing from the registry")
	}
	if history := flattenMessages(coder.Sessions.GetHistory(sessionKey)); !strings.Contains(history, "stay on the session agent") {
		t.Errorf("the feedback turn was not recorded on the session agent:\n%s", history)
	}
}

func TestSendFeedback_Queued_KeepsSessionOrigin(t *testing.T) {
	provider := newRequestRecordingProvider("parent answer")
	al, msgBus := newDurableInboundTestLoop(t, provider)
	const (
		sessionKey = "session-feedback-origin"
		origin     = "native:chat-42"
	)
	al.setSessionOrigin(sessionKey, origin)

	runQueuedFeedbackTurn(t, al, msgBus, sessionKey, "keep the origin")

	origins := al.sessionOriginsFor(sessionKey)
	if len(origins) != 1 || origins[0] != origin {
		t.Errorf("session origins = %v, want the preserved [%s]", origins, origin)
	}
}

func TestSendFeedback_RejectsMissingSessionKey(t *testing.T) {
	provider := newRequestRecordingProvider("parent answer")
	al, msgBus := newDurableInboundTestLoop(t, provider)

	for _, sessionKey := range []string{"", "   "} {
		delivery, err := al.SendFeedback(sessionKey, "guidance")
		if err == nil {
			t.Errorf("SendFeedback(%q) returned delivery %q and no error", sessionKey, delivery)
		}
	}
	assertNoInbound(t, msgBus, "feedback without a session key")
}

func TestSendSubagentFeedback_NeedsContext_ContinuationUsesParentSessionKey(t *testing.T) {
	const (
		originKey  = "native:parent-chat"
		spawnerKey = "native:parent-chat:chat:2"
	)

	cases := []struct {
		name      string
		origin    string
		spawner   string
		wantOwner string
	}{
		{name: "origin session key", origin: originKey, wantOwner: originKey},
		{name: "spawner session key", origin: originKey, spawner: spawnerKey, wantOwner: spawnerKey},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := newRequestRecordingProvider("STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted")
			al, msgBus := newDurableInboundTestLoop(t, provider)
			const taskID = "subagent-11"

			sm := requireSubagentManagerForTest(t, al)
			now := time.Now().UnixMilli()
			sm.AddTaskForTest(&tools.SubagentTask{
				ID:                taskID,
				Task:              "waiting subagent task",
				Label:             "waiting",
				AgentID:           al.getDefaultAgentID(),
				Status:            tools.SubagentStatusNeedsContext,
				Summary:           "needs context",
				OriginChannel:     "native",
				OriginChatID:      "parent-chat",
				OriginSessionKey:  tc.origin,
				SpawnerSessionKey: tc.spawner,
				Created:           now,
				Updated:           now,
			}, nil)

			delivery, err := al.SendSubagentFeedback(context.Background(), tc.origin, taskID, "keep going")
			if err != nil {
				t.Fatalf("SendSubagentFeedback returned error: %v", err)
			}
			if delivery != feedbackDeliveryContinued {
				t.Fatalf("delivery = %q, want %q", delivery, feedbackDeliveryContinued)
			}

			event := waitForOutboundEvent(t, msgBus, "subagent.result", 10*time.Second)
			if event.ChatID != tc.wantOwner {
				t.Errorf("subagent.result ChatID = %q, want the parent %q", event.ChatID, tc.wantOwner)
			}

			resumed, ok := recvInbound(t, msgBus, 5*time.Second)
			if !ok {
				t.Fatal("the continuation never resumed the parent session")
			}
			if resumed.SessionKey != tc.wantOwner {
				t.Errorf("resumed inbound SessionKey = %q, want the parent %q", resumed.SessionKey, tc.wantOwner)
			}
			if resumed.Channel != "system" {
				t.Errorf("resumed inbound Channel = %q, want the system channel", resumed.Channel)
			}
			if !strings.Contains(resumed.Content, "Completed") {
				t.Errorf("resumed inbound does not carry the task result: %q", resumed.Content)
			}
		})
	}
}

func TestQueueSubagentFeedback_ReportsTaskContextOnError(t *testing.T) {
	provider := newRequestRecordingProvider("parent answer")
	al, _ := newDurableInboundTestLoop(t, provider)
	const sessionKey = "session-subagent-queue-error"
	addSubagentTaskForTest(t, al, "subagent-7", sessionKey)

	_, err := al.toolCoordinator.queueSubagentFeedbackInSession(sessionKey, "subagent-7", "too late")
	if err == nil {
		t.Fatal("queueSubagentFeedback accepted feedback for a completed task")
	}
	if !strings.Contains(err.Error(), "queueing feedback for subagent task subagent-7") {
		t.Errorf("error = %q, want it to name the queued task", err.Error())
	}
	if !strings.Contains(err.Error(), tools.SubagentStatusCompleted) {
		t.Errorf("error = %q, want it to carry the manager error", err.Error())
	}
}
