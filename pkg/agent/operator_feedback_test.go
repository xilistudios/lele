package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/providers"
	"github.com/xilistudios/lele/pkg/tools"
)

func releaseBlockedProviderOnCleanup(t *testing.T, provider *requestRecordingProvider) func() {
	t.Helper()
	var once sync.Once
	release := func() {
		once.Do(func() { close(provider.blockFirst) })
	}
	t.Cleanup(release)
	return release
}

func TestSendFeedback_MidTurn_InjectsNotice(t *testing.T) {
	provider := newRequestRecordingProvider("parent answer")
	provider.blockFirst = make(chan struct{})
	al, msgBus := newDurableInboundTestLoop(t, provider)
	const sessionKey = "session-feedback-midturn"
	cancel := startResumeLoop(t, al)
	defer cancel()
	releaseProvider := releaseBlockedProviderOnCleanup(t, provider)

	publishUserTurn(t, msgBus, sessionKey)
	select {
	case <-provider.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the initial turn never entered the provider")
	}
	if !al.isSessionProcessing(sessionKey) {
		t.Fatal("the session is not processing while the turn blocks in the provider")
	}

	delivery, err := al.SendFeedback(sessionKey, "  steer the parser work  ")
	if err != nil {
		t.Fatalf("SendFeedback returned error: %v", err)
	}
	if delivery != feedbackDeliveryInjected {
		t.Fatalf("delivery = %q, want %q", delivery, feedbackDeliveryInjected)
	}

	releaseProvider()

	if !waitFor(t, 10*time.Second, func() bool { return provider.requestCount() >= 2 }) {
		t.Fatalf("provider calls = %d, want at least 2 (the feedback must reach the running turn)", provider.requestCount())
	}

	const wantNotice = "[System: feedback] steer the parser work"
	index := -1
	request := provider.request(1)
	for i, msg := range request {
		if msg.Role == "user" && msg.Content == wantNotice {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatalf("the second request carries no feedback notice:\n%s", flattenMessages(request))
	}
	if index > 0 && request[index-1].Role == "user" {
		t.Errorf("the notice was injected next to a user message, breaking role alternation: %+v", request[index-1])
	}

	drainUntil(t, msgBus, 10*time.Second, "parent answer")

	persisted := 0
	for _, msg := range al.registry.GetDefaultAgent().Sessions.GetHistory(sessionKey) {
		if msg.Role == "user" && msg.Content == wantNotice {
			persisted++
		}
	}
	if persisted != 1 {
		t.Errorf("persisted feedback notices = %d, want 1", persisted)
	}
}

func TestSendFeedback_IdleSession_QueuesInbound(t *testing.T) {
	provider := newRequestRecordingProvider("parent answer")
	al, msgBus := newDurableInboundTestLoop(t, provider)
	const sessionKey = "session-feedback-idle"

	delivery, err := al.SendFeedback(sessionKey, "  focus on the diff  ")
	if err != nil {
		t.Fatalf("SendFeedback returned error: %v", err)
	}
	if delivery != feedbackDeliveryQueued {
		t.Fatalf("delivery = %q, want %q", delivery, feedbackDeliveryQueued)
	}

	msg, ok := recvInbound(t, msgBus, 2*time.Second)
	if !ok {
		t.Fatal("no inbound was published; an idle session would never see the feedback")
	}
	if msg.Channel != feedbackChannel || msg.SenderID != feedbackSenderID {
		t.Errorf("inbound = channel %q sender %q, want %s/%s", msg.Channel, msg.SenderID, feedbackChannel, feedbackSenderID)
	}
	if msg.Content != "focus on the diff" {
		t.Errorf("inbound content = %q, want the trimmed feedback", msg.Content)
	}
	if msg.SessionKey != sessionKey || msg.ChatID != sessionKey {
		t.Errorf("inbound coordinates = (%q, %q), want (%q, %q)", msg.SessionKey, msg.ChatID, sessionKey, sessionKey)
	}
}

func TestSendFeedback_ResolvesAliasedSessionKey(t *testing.T) {
	provider := newRequestRecordingProvider("parent answer")
	al, msgBus := newDurableInboundTestLoop(t, provider)
	const (
		baseKey = "session-feedback-alias"
		realKey = "session-feedback-alias:chat:1"
	)
	al.setSessionAlias(baseKey, realKey)

	delivery, err := al.SendFeedback(baseKey, "keep going")
	if err != nil {
		t.Fatalf("SendFeedback returned error: %v", err)
	}
	if delivery != feedbackDeliveryQueued {
		t.Fatalf("delivery = %q, want %q", delivery, feedbackDeliveryQueued)
	}

	msg, ok := recvInbound(t, msgBus, 2*time.Second)
	if !ok {
		t.Fatal("no inbound was published for the aliased session")
	}
	if msg.SessionKey != realKey {
		t.Errorf("inbound session key = %q, want the resolved %q", msg.SessionKey, realKey)
	}
}

func TestSendFeedback_EmptyContentErrors(t *testing.T) {
	provider := newRequestRecordingProvider("parent answer")
	al, msgBus := newDurableInboundTestLoop(t, provider)

	for _, content := range []string{"", "   ", "\n\t"} {
		delivery, err := al.SendFeedback("session-feedback-empty", content)
		if err == nil {
			t.Errorf("SendFeedback(%q) returned delivery %q and no error", content, delivery)
		}
	}

	assertNoInbound(t, msgBus, "rejected feedback")
}

type operatorFeedbackProbeTool struct {
	sm         *tools.SubagentManager
	al         *AgentLoop
	sessionKey string
	content    string

	mu       sync.Mutex
	taskID   string
	delivery string
	err      error
}

func (t *operatorFeedbackProbeTool) probeTool() *llmRunnerMockCustomTool {
	return &llmRunnerMockCustomTool{
		name:        "operatorfeedbackprobe",
		executeFunc: t.execute,
	}
}

func (t *operatorFeedbackProbeTool) execute(ctx context.Context, _ map[string]interface{}) *tools.ToolResult {
	tasks := t.sm.ListTasks()
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(tasks) != 1 {
		t.err = fmt.Errorf("expected 1 task, found %d", len(tasks))
		return &tools.ToolResult{ForLLM: "probe failed"}
	}
	t.taskID = tasks[0].ID
	t.delivery, t.err = t.al.SendSubagentFeedback(ctx, t.sessionKey, t.taskID, t.content)
	return &tools.ToolResult{ForLLM: "ok"}
}

func (t *operatorFeedbackProbeTool) outcome() (taskID, delivery string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.taskID, t.delivery, t.err
}

type subagentFeedbackProvider struct {
	mu       sync.Mutex
	calls    int
	requests [][]providers.Message
}

func (p *subagentFeedbackProvider) Chat(_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.requests = append(p.requests, append([]providers.Message(nil), messages...))
	p.mu.Unlock()

	if call == 1 {
		return &providers.LLMResponse{ToolCalls: []providers.ToolCall{{
			ID:        "call-1",
			Type:      "function",
			Name:      "operatorfeedbackprobe",
			Arguments: map[string]interface{}{},
		}}}, nil
	}
	return &providers.LLMResponse{Content: "STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted", ToolCalls: []providers.ToolCall{}}, nil
}

func (p *subagentFeedbackProvider) GetDefaultModel() string { return "mock-feedback-model" }

func (p *subagentFeedbackProvider) request(i int) []providers.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	if i < 0 || i >= len(p.requests) {
		return nil
	}
	return p.requests[i]
}

func TestSendSubagentFeedback_Running_QueuesToProvider(t *testing.T) {
	provider := &subagentFeedbackProvider{}
	al, _ := newDurableInboundTestLoop(t, provider)
	const (
		originChannel = "native"
		originChatID  = "chat-feedback"
	)
	parentKey := originChannel + ":" + originChatID

	sm := requireSubagentManagerForTest(t, al)
	probe := &operatorFeedbackProbeTool{
		sm:         sm,
		al:         al,
		sessionKey: parentKey,
		content:    "focus on the parser",
	}
	sm.RegisterTool(probe.probeTool())

	result, err := sm.Spawn(context.Background(), "do the thing", "feedback-label", al.getDefaultAgentID(), originChannel, originChatID, nil)
	if err != nil {
		t.Fatalf("Spawn returned error: %v", err)
	}
	taskID := extractSpawnTaskIDForTest(result)
	if taskID == "" {
		t.Fatalf("could not extract a task ID from the spawn result: %q", result)
	}

	if !waitFor(t, 10*time.Second, func() bool {
		task, ok := sm.GetTask(taskID)
		return ok && task.IsTerminal()
	}) {
		t.Fatalf("subagent task %s never reached a terminal status", taskID)
	}

	_, delivery, probeErr := probe.outcome()
	if probeErr != nil {
		t.Fatalf("SendSubagentFeedback returned error: %v", probeErr)
	}
	if delivery != feedbackDeliveryQueued {
		t.Errorf("delivery = %q, want %q", delivery, feedbackDeliveryQueued)
	}

	const wantNotice = "[System: feedback] focus on the parser"
	found := false
	for _, msg := range provider.request(1) {
		if msg.Role == "user" && msg.Content == wantNotice {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("the second subagent request carries no feedback notice:\n%s", flattenMessages(provider.request(1)))
	}
}

func TestSendSubagentFeedback_NeedsContext_Continues(t *testing.T) {
	provider := newRequestRecordingProvider("STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted")
	al, _ := newDurableInboundTestLoop(t, provider)
	const sessionKey = "session-subagent-continue"

	sm := addSubagentTaskWithStatusForTest(t, al, "subagent-9", sessionKey, tools.SubagentStatusNeedsContext, nil)

	delivery, err := al.SendSubagentFeedback(context.Background(), sessionKey, "subagent-9", "keep going with the tests")
	if err != nil {
		t.Fatalf("SendSubagentFeedback returned error: %v", err)
	}
	if delivery != feedbackDeliveryContinued {
		t.Fatalf("delivery = %q, want %q", delivery, feedbackDeliveryContinued)
	}

	if !waitFor(t, 10*time.Second, func() bool {
		task, ok := sm.GetTask("subagent-9")
		return ok && task.IsTerminal()
	}) {
		t.Fatal("the needs_context task never resumed to a terminal status")
	}

	if !waitFor(t, 10*time.Second, func() bool { return provider.requestCount() >= 1 }) {
		t.Fatal("the resumed subagent never reached the provider")
	}
	if text := provider.lastRequestText(); !strings.Contains(text, "keep going with the tests") {
		t.Errorf("the resumed request does not carry the guidance:\n%s", text)
	}
}

func TestSendSubagentFeedback_TerminalTaskErrors(t *testing.T) {
	provider := newRequestRecordingProvider("parent answer")
	al, _ := newDurableInboundTestLoop(t, provider)
	const sessionKey = "session-subagent-terminal"
	addSubagentTaskForTest(t, al, "subagent-3", sessionKey)

	delivery, err := al.SendSubagentFeedback(context.Background(), sessionKey, "subagent-3", "too late")
	if err == nil {
		t.Fatalf("SendSubagentFeedback on a completed task returned %q and no error", delivery)
	}
	if !strings.Contains(err.Error(), tools.SubagentStatusCompleted) {
		t.Errorf("error = %q, want it to name the status %q", err.Error(), tools.SubagentStatusCompleted)
	}
}

func TestSendSubagentFeedback_UnknownTaskErrors(t *testing.T) {
	provider := newRequestRecordingProvider("parent answer")
	al, _ := newDurableInboundTestLoop(t, provider)

	for _, content := range []string{"guidance", "   "} {
		delivery, err := al.SendSubagentFeedback(context.Background(), "session-unknown-task", "subagent-404", content)
		if err == nil {
			t.Errorf("SendSubagentFeedback(%q) on an unknown task returned %q and no error", content, delivery)
		}
	}
}

func TestStopSubagentTask_CancelsRunningTask(t *testing.T) {
	provider := newRequestRecordingProvider("parent answer")
	al, _ := newDurableInboundTestLoop(t, provider)
	const sessionKey = "session-subagent-stop"

	ctx, cancel := context.WithCancel(context.Background())
	sm := addSubagentTaskWithStatusForTest(t, al, "subagent-5", sessionKey, tools.SubagentStatusRunning, cancel)
	defer cancel()

	if !al.StopSubagentTask(sessionKey, "subagent-5") {
		t.Fatal("StopSubagentTask returned false for a running task")
	}

	task, ok := sm.GetTask("subagent-5")
	if !ok {
		t.Fatal("the stopped task disappeared from the manager")
	}
	if task.Status != tools.SubagentStatusCancelled {
		t.Errorf("task status = %q, want %q", task.Status, tools.SubagentStatusCancelled)
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Error("StopSubagentTask did not cancel the task context")
	}

	if al.StopSubagentTask(sessionKey, "subagent-404") {
		t.Error("StopSubagentTask returned true for an unknown task")
	}
}
