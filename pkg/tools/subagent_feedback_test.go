package tools

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/providers"
)

const feedbackPrefix = "[System: feedback] "

const guidancePrefix = "Additional guidance from the parent agent/user:"

type feedbackScriptProvider struct {
	mu       sync.Mutex
	calls    int
	messages [][]providers.Message
}

func (p *feedbackScriptProvider) Chat(_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.calls > 2 {
		return nil, fmt.Errorf("unexpected extra Chat call")
	}
	snapshot := make([]providers.Message, len(messages))
	copy(snapshot, messages)
	p.messages = append(p.messages, snapshot)
	if p.calls == 1 {
		return &providers.LLMResponse{ToolCalls: []providers.ToolCall{{
			ID:        "call-1",
			Name:      "feedbackprobe",
			Arguments: map[string]interface{}{},
		}}}, nil
	}
	return &providers.LLMResponse{Content: "STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted"}, nil
}

func (p *feedbackScriptProvider) GetDefaultModel() string { return "test-model" }

func (p *feedbackScriptProvider) captured() [][]providers.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([][]providers.Message, len(p.messages))
	copy(out, p.messages)
	return out
}

type feedbackProbeTool struct {
	sm      *SubagentManager
	content string
	mu      sync.Mutex
	err     error
	status  string
	taskID  string
}

func (t *feedbackProbeTool) Name() string { return "feedbackprobe" }
func (t *feedbackProbeTool) Description() string {
	return "queues operator feedback into the running subagent"
}
func (t *feedbackProbeTool) Parameters() map[string]interface{} {
	return map[string]interface{}{"type": "object"}
}

func (t *feedbackProbeTool) Execute(_ context.Context, _ map[string]interface{}) *ToolResult {
	tasks := t.sm.ListTasks()
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(tasks) != 1 {
		t.err = fmt.Errorf("expected 1 task, found %d", len(tasks))
		return &ToolResult{ForLLM: "probe failed"}
	}
	t.taskID = tasks[0].ID
	t.status, t.err = t.sm.QueueFeedback(t.taskID, t.content)
	return &ToolResult{ForLLM: "ok"}
}

func (t *feedbackProbeTool) outcome() (taskID, status string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.taskID, t.status, t.err
}

type feedbackScriptTool struct {
	sm      *SubagentManager
	batches [][]string
	mu      sync.Mutex
	calls   int
	errs    []error
}

func (t *feedbackScriptTool) Name() string        { return "feedbackscript" }
func (t *feedbackScriptTool) Description() string { return "queues scripted feedback batches" }
func (t *feedbackScriptTool) Parameters() map[string]interface{} {
	return map[string]interface{}{"type": "object"}
}

func (t *feedbackScriptTool) Execute(_ context.Context, _ map[string]interface{}) *ToolResult {
	tasks := t.sm.ListTasks()
	t.mu.Lock()
	batch := []string{}
	if t.calls < len(t.batches) {
		batch = t.batches[t.calls]
	}
	t.calls++
	t.mu.Unlock()
	for _, item := range batch {
		if len(tasks) != 1 {
			t.mu.Lock()
			t.errs = append(t.errs, fmt.Errorf("expected 1 task, found %d", len(tasks)))
			t.mu.Unlock()
			return &ToolResult{ForLLM: "script failed"}
		}
		if _, err := t.sm.QueueFeedback(tasks[0].ID, item); err != nil {
			t.mu.Lock()
			t.errs = append(t.errs, err)
			t.mu.Unlock()
		}
	}
	return &ToolResult{ForLLM: "ok"}
}

func (t *feedbackScriptTool) failures() []error {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]error, len(t.errs))
	copy(out, t.errs)
	return out
}

func feedbackMessageIndex(messages []providers.Message, content string) int {
	for i, m := range messages {
		if m.Role == "user" && m.Content == feedbackPrefix+content {
			return i
		}
	}
	return -1
}

func countFeedbackMessages(messages []providers.Message, content string) int {
	count := 0
	for _, m := range messages {
		if m.Role == "user" && m.Content == feedbackPrefix+content {
			count++
		}
	}
	return count
}

func hasGuidanceMessage(messages []providers.Message, content string) bool {
	for _, m := range messages {
		if m.Role == "user" && strings.HasPrefix(m.Content, guidancePrefix) && strings.Contains(m.Content, content) {
			return true
		}
	}
	return false
}

func lastToolResultIndex(messages []providers.Message) int {
	last := -1
	for i, m := range messages {
		if m.Role == "tool" {
			last = i
		}
	}
	return last
}

func TestQueueFeedback_RunningTaskReachesProviderOnLaterCall(t *testing.T) {
	provider := &feedbackScriptProvider{}
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)
	probe := &feedbackProbeTool{sm: sm, content: "focus on the parser"}
	sm.RegisterTool(probe)

	result, err := sm.SpawnWithOptions(context.Background(), "do the thing", "label", "main", "native", "chat-1", nil, SpawnOptions{})
	if err != nil {
		t.Fatalf("SpawnWithOptions: %v", err)
	}
	taskID := spawnTaskID(t, result)

	task := awaitTaskDone(t, sm, taskID)
	if task.Status != SubagentStatusCompleted {
		t.Fatalf("task status = %q, want %q (result=%q)", task.Status, SubagentStatusCompleted, task.Result)
	}

	probedID, status, queueErr := probe.outcome()
	if queueErr != nil {
		t.Fatalf("QueueFeedback from the tool: %v", queueErr)
	}
	if probedID != taskID {
		t.Errorf("tool queued feedback for %q, want %q", probedID, taskID)
	}
	if status != "queued" {
		t.Errorf("QueueFeedback status = %q, want %q", status, "queued")
	}

	calls := provider.captured()
	if len(calls) < 2 {
		t.Fatalf("provider calls = %d, want at least 2 (tool call then final answer)", len(calls))
	}

	if idx := feedbackMessageIndex(calls[0], "focus on the parser"); idx >= 0 {
		t.Errorf("first provider call already carried the feedback at index %d: %+v", idx, calls[0])
	}

	idx := feedbackMessageIndex(calls[1], "focus on the parser")
	if idx < 0 {
		t.Fatalf("second provider call did not carry the feedback; messages: %+v", calls[1])
	}
	if toolIdx := lastToolResultIndex(calls[1]); idx <= toolIdx {
		t.Errorf("feedback at index %d must come after the tool results (last tool result at %d)", idx, toolIdx)
	}
}

func TestQueueFeedback_QueuedDuringLastPermittedToolCallReachesProvider(t *testing.T) {
	provider := &scriptedProvider{responses: []*providers.LLMResponse{
		{ToolCalls: []providers.ToolCall{{ID: "call-1", Name: "feedbackprobe", Arguments: map[string]interface{}{}}}},
		{Content: "STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted"},
	}}
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 1)
	probe := &feedbackProbeTool{sm: sm, content: "keep the diff small"}
	sm.RegisterTool(probe)

	result, err := sm.SpawnWithOptions(context.Background(), "do the thing", "label", "main", "native", "chat-1", nil, SpawnOptions{})
	if err != nil {
		t.Fatalf("SpawnWithOptions: %v", err)
	}
	taskID := spawnTaskID(t, result)

	task := awaitTaskDone(t, sm, taskID)
	if task.Status != SubagentStatusCompleted {
		t.Fatalf("task status = %q, want %q (result=%q)", task.Status, SubagentStatusCompleted, task.Result)
	}
	if _, status, queueErr := probe.outcome(); queueErr != nil || status != "queued" {
		t.Fatalf("QueueFeedback from the last permitted tool call = (%q, %v), want (queued, nil)", status, queueErr)
	}

	calls := provider.msgs
	if len(calls) != 2 {
		t.Fatalf("provider calls = %d, want 2 (the feedback left pending at the iteration limit must force another request)", len(calls))
	}
	if got := countFeedbackMessages(calls[1], "keep the diff small"); got != 1 {
		t.Fatalf("the request after the limit carried %d feedback notices, want exactly 1: %+v", got, calls[1])
	}
}

func TestQueueFeedback_EachItemDeliveredOnceInOrder(t *testing.T) {
	provider := &scriptedProvider{responses: []*providers.LLMResponse{
		{ToolCalls: []providers.ToolCall{{ID: "call-1", Name: "feedbackscript", Arguments: map[string]interface{}{}}}},
		{ToolCalls: []providers.ToolCall{{ID: "call-2", Name: "feedbackscript", Arguments: map[string]interface{}{}}}},
		{Content: "STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted"},
	}}
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)
	tool := &feedbackScriptTool{sm: sm, batches: [][]string{{"first", "second"}}}
	sm.RegisterTool(tool)

	result, err := sm.SpawnWithOptions(context.Background(), "do the thing", "label", "main", "native", "chat-1", nil, SpawnOptions{})
	if err != nil {
		t.Fatalf("SpawnWithOptions: %v", err)
	}
	taskID := spawnTaskID(t, result)

	task := awaitTaskDone(t, sm, taskID)
	if task.Status != SubagentStatusCompleted {
		t.Fatalf("task status = %q, want %q (result=%q)", task.Status, SubagentStatusCompleted, task.Result)
	}
	if failures := tool.failures(); len(failures) != 0 {
		t.Fatalf("QueueFeedback failed: %v", failures)
	}

	calls := provider.msgs
	if len(calls) != 3 {
		t.Fatalf("provider calls = %d, want 3", len(calls))
	}

	if got := countFeedbackMessages(calls[0], "first") + countFeedbackMessages(calls[0], "second"); got != 0 {
		t.Errorf("first provider call carried %d feedback notices before any was queued", got)
	}

	for _, call := range []int{1, 2} {
		if got := countFeedbackMessages(calls[call], "first"); got != 1 {
			t.Errorf("call %d carried %d copies of the first feedback item, want exactly 1", call+1, got)
		}
		if got := countFeedbackMessages(calls[call], "second"); got != 1 {
			t.Errorf("call %d carried %d copies of the second feedback item, want exactly 1", call+1, got)
		}
		first := feedbackMessageIndex(calls[call], "first")
		second := feedbackMessageIndex(calls[call], "second")
		if first < 0 || second < 0 {
			t.Fatalf("call %d is missing feedback items: first=%d second=%d", call+1, first, second)
		}
		if first >= second {
			t.Errorf("call %d delivered feedback out of order: first at %d, second at %d", call+1, first, second)
		}
	}

	snapshot, ok := sm.GetTask(taskID)
	if !ok {
		t.Fatal("task disappeared after completion")
	}
	if len(snapshot.Guidance) != 2 || snapshot.Guidance[0] != "first" || snapshot.Guidance[1] != "second" {
		t.Errorf("Guidance = %v, want the drained feedback to be retained as [first second]", snapshot.Guidance)
	}
}

type feedbackGateProvider struct {
	mu          sync.Mutex
	calls       int
	msgs        [][]providers.Message
	reached     chan struct{}
	gate        chan struct{}
	reachedOnce sync.Once
	gateOnce    sync.Once
}

func newFeedbackGateProvider() *feedbackGateProvider {
	return &feedbackGateProvider{reached: make(chan struct{}), gate: make(chan struct{})}
}

func (p *feedbackGateProvider) release() {
	p.gateOnce.Do(func() { close(p.gate) })
}

func (p *feedbackGateProvider) Chat(ctx context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	snapshot := make([]providers.Message, len(messages))
	copy(snapshot, messages)
	p.msgs = append(p.msgs, snapshot)
	p.mu.Unlock()

	switch call {
	case 1:
		return &providers.LLMResponse{ToolCalls: []providers.ToolCall{{
			ID:        "call-1",
			Name:      "echo",
			Arguments: map[string]interface{}{},
		}}}, nil
	case 2:
		p.reachedOnce.Do(func() { close(p.reached) })
		select {
		case <-p.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &providers.LLMResponse{Content: "STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted"}, nil
}

func (p *feedbackGateProvider) GetDefaultModel() string { return "test-model" }

func (p *feedbackGateProvider) captured() [][]providers.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([][]providers.Message, len(p.msgs))
	copy(out, p.msgs)
	return out
}

func TestQueueFeedback_DeliveredWhenFinalRequestIsInFlight(t *testing.T) {
	provider := newFeedbackGateProvider()
	t.Cleanup(provider.release)
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)
	sm.RegisterTool(mockTool{})

	result, err := sm.SpawnWithOptions(context.Background(), "do the thing", "label", "main", "native", "chat-1", nil, SpawnOptions{})
	if err != nil {
		t.Fatalf("SpawnWithOptions: %v", err)
	}
	taskID := spawnTaskID(t, result)

	select {
	case <-provider.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("provider never received the final-answer request")
	}

	status, err := sm.QueueFeedback(taskID, "ship the diff only")
	if err != nil || status != "queued" {
		t.Fatalf("QueueFeedback = (%q, %v), want (queued, nil)", status, err)
	}

	provider.release()

	task := awaitTaskDone(t, sm, taskID)
	if task.Status != SubagentStatusCompleted {
		t.Fatalf("task status = %q, want %q (result=%q)", task.Status, SubagentStatusCompleted, task.Result)
	}

	calls := provider.captured()
	if len(calls) != 3 {
		t.Fatalf("provider calls = %d, want 3 (the accepted feedback must force another request)", len(calls))
	}
	if got := countFeedbackMessages(calls[1], "ship the diff only"); got != 0 {
		t.Errorf("the in-flight final-answer request already carried %d feedback notices", got)
	}
	if got := countFeedbackMessages(calls[2], "ship the diff only"); got != 1 {
		t.Fatalf("the request after the accepted feedback carried %d notices, want exactly 1", got)
	}
}

func TestQueueFeedback_DeliveredInFirstRequest(t *testing.T) {
	provider := &scriptedProvider{responses: []*providers.LLMResponse{
		{Content: "STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted"},
	}}
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)

	task := &SubagentTask{
		ID:               "subagent-1",
		Task:             "do the thing",
		AgentID:          "main",
		OriginChannel:    "native",
		OriginChatID:     "chat-1",
		OriginSessionKey: "native:chat-1",
		Status:           SubagentStatusRunning,
	}
	task.InitDoneChannel()
	sm.AddTaskForTest(task, nil)

	status, err := sm.QueueFeedback("subagent-1", "use the new schema")
	if err != nil || status != "queued" {
		t.Fatalf("QueueFeedback = (%q, %v), want (queued, nil)", status, err)
	}

	sm.runTask(context.Background(), task, nil)

	if len(provider.msgs) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(provider.msgs))
	}
	if got := countFeedbackMessages(provider.msgs[0], "use the new schema"); got != 1 {
		t.Fatalf("first provider request carried %d feedback notices, want exactly 1: %+v", got, provider.msgs[0])
	}
	snapshot, ok := sm.GetTask("subagent-1")
	if !ok || snapshot.Status != SubagentStatusCompleted {
		t.Fatalf("task did not complete: ok=%v task=%+v", ok, snapshot)
	}
}

type feedbackRetryProvider struct {
	mu    sync.Mutex
	calls int
	msgs  [][]providers.Message
}

func (p *feedbackRetryProvider) Chat(_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	snapshot := make([]providers.Message, len(messages))
	copy(snapshot, messages)
	p.msgs = append(p.msgs, snapshot)
	if p.calls == 1 {
		return &providers.LLMResponse{ToolCalls: []providers.ToolCall{{
			ID:        "call-1",
			Name:      "feedbackprobe",
			Arguments: map[string]interface{}{},
		}}}, nil
	}
	if !hasGuidanceMessage(snapshot, "keep the diff small") {
		return nil, transportErr()
	}
	return &providers.LLMResponse{Content: "STATUS: completed\nSUMMARY: Done after retry\nDETAILS:\nCompleted"}, nil
}

func (p *feedbackRetryProvider) GetDefaultModel() string { return "test-model" }

func (p *feedbackRetryProvider) lastRequest() []providers.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.msgs) == 0 {
		return nil
	}
	return p.msgs[len(p.msgs)-1]
}

func TestQueueFeedback_SurvivesAutomaticRetry(t *testing.T) {
	withNoRetrySleep(t)

	provider := &feedbackRetryProvider{}
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)
	sm.RegisterTool(&feedbackProbeTool{sm: sm, content: "keep the diff small"})

	task := &SubagentTask{
		ID:               "subagent-1",
		Task:             "do the thing",
		AgentID:          "main",
		OriginChannel:    "native",
		OriginChatID:     "chat-1",
		OriginSessionKey: "native:chat-1",
		Status:           SubagentStatusPending,
		MaxRetries:       1,
	}
	task.InitDoneChannel()
	sm.AddTaskForTest(task, nil)

	sm.runTask(context.Background(), task, nil)

	snapshot, ok := sm.GetTask("subagent-1")
	if !ok {
		t.Fatal("task disappeared")
	}
	if snapshot.Status != SubagentStatusCompleted {
		t.Fatalf("task status = %q, want %q (result=%q)", snapshot.Status, SubagentStatusCompleted, snapshot.Result)
	}
	if snapshot.RetryCount != 1 {
		t.Errorf("RetryCount = %d, want 1", snapshot.RetryCount)
	}
	if !hasGuidanceMessage(provider.lastRequest(), "keep the diff small") {
		t.Fatalf("the retry request did not replay the drained feedback: %+v", provider.lastRequest())
	}
}

func TestQueueFeedback_RejectsInactiveTask(t *testing.T) {
	cases := []struct {
		name   string
		status string
	}{
		{name: "completed", status: SubagentStatusCompleted},
		{name: "cancelled", status: SubagentStatusCancelled},
		{name: "failed", status: SubagentStatusFailed},
		{name: "not_done", status: SubagentStatusNotDone},
		{name: "needs_context", status: SubagentStatusNeedsContext},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sm := NewSubagentManager(nil, "test-model", t.TempDir(), nil, 5)
			task := &SubagentTask{ID: "subagent-1", Task: "x", Status: tc.status}
			task.InitDoneChannel()
			sm.AddTaskForTest(task, nil)

			_, err := sm.QueueFeedback("subagent-1", "steer left")
			if err == nil {
				t.Fatalf("QueueFeedback on a %s task returned no error", tc.status)
			}
			if !strings.Contains(err.Error(), tc.status) {
				t.Errorf("error = %q, want it to mention status %q", err.Error(), tc.status)
			}
			snapshot, ok := sm.GetTask("subagent-1")
			if !ok {
				t.Fatal("task disappeared after a rejected QueueFeedback")
			}
			if snapshot.Status != tc.status {
				t.Errorf("status = %q, want it unchanged at %q", snapshot.Status, tc.status)
			}
			if len(snapshot.Guidance) != 0 {
				t.Errorf("rejected feedback landed in Guidance: %v", snapshot.Guidance)
			}
			if len(snapshot.pendingFeedback) != 0 {
				t.Errorf("rejected feedback was queued for delivery: %v", snapshot.pendingFeedback)
			}
		})
	}
}

func TestQueueFeedback_UnknownTaskErrors(t *testing.T) {
	sm := NewSubagentManager(nil, "test-model", t.TempDir(), nil, 5)

	if _, err := sm.QueueFeedback("subagent-404", "steer left"); err == nil {
		t.Fatal("QueueFeedback on an unknown task returned no error")
	}
}

func TestQueueFeedback_EmptyContentErrors(t *testing.T) {
	sm := NewSubagentManager(nil, "test-model", t.TempDir(), nil, 5)
	task := &SubagentTask{ID: "subagent-1", Task: "x", Status: SubagentStatusRunning}
	task.InitDoneChannel()
	sm.AddTaskForTest(task, nil)

	for _, content := range []string{"", "   ", "\n\t"} {
		if _, err := sm.QueueFeedback("subagent-1", content); err == nil {
			t.Errorf("QueueFeedback(%q) returned no error", content)
		}
	}
	snapshot, ok := sm.GetTask("subagent-1")
	if !ok {
		t.Fatal("task disappeared after rejected QueueFeedback")
	}
	if len(snapshot.pendingFeedback) != 0 || len(snapshot.Guidance) != 0 {
		t.Errorf("empty feedback was queued: pending=%v guidance=%v", snapshot.pendingFeedback, snapshot.Guidance)
	}
}

func TestQueueFeedback_PendingTaskLandsInGuidance(t *testing.T) {
	provider := &scriptedProvider{responses: []*providers.LLMResponse{
		{Content: "STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted"},
	}}
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)

	task := &SubagentTask{
		ID:               "subagent-1",
		Task:             "do the thing",
		AgentID:          "main",
		OriginChannel:    "native",
		OriginChatID:     "chat-1",
		OriginSessionKey: "native:chat-1",
		Status:           SubagentStatusPending,
	}
	task.InitDoneChannel()
	sm.AddTaskForTest(task, nil)

	status, err := sm.QueueFeedback("subagent-1", "use the new schema")
	if err != nil {
		t.Fatalf("QueueFeedback on a pending task: %v", err)
	}
	if status != "queued" {
		t.Errorf("QueueFeedback status = %q, want %q", status, "queued")
	}

	snapshot, ok := sm.GetTask("subagent-1")
	if !ok {
		t.Fatal("task disappeared after QueueFeedback")
	}
	if len(snapshot.Guidance) != 1 || snapshot.Guidance[0] != "use the new schema" {
		t.Fatalf("Guidance = %v, want [%q]", snapshot.Guidance, "use the new schema")
	}

	sm.runTask(context.Background(), task, nil)

	if len(provider.msgs) == 0 {
		t.Fatal("provider was never called")
	}
	if !hasGuidanceMessage(provider.msgs[0], "use the new schema") {
		t.Errorf("task-start messages did not include the queued guidance: %+v", provider.msgs[0])
	}
	if got := countFeedbackMessages(provider.msgs[0], "use the new schema"); got != 0 {
		t.Errorf("pending feedback was also delivered as %d running-task notices", got)
	}
	if snapshot, ok := sm.GetTask("subagent-1"); !ok || snapshot.Status != SubagentStatusCompleted {
		t.Errorf("task did not complete normally: ok=%v task=%+v", ok, snapshot)
	}
}

func TestRunToolLoop_DrainsFeedbackBetweenIterations(t *testing.T) {
	reg := NewToolRegistry()

	provider := &scriptedProvider{responses: []*providers.LLMResponse{
		{ToolCalls: []providers.ToolCall{{ID: "call-1", Name: "echo", Arguments: map[string]interface{}{}}}},
		{Content: "done"},
	}}
	recorder := &recordingSessionRecorder{}

	var mu sync.Mutex
	var queued []string
	queue := func(items ...string) {
		mu.Lock()
		defer mu.Unlock()
		queued = append(queued, items...)
	}
	drain := func() []string {
		mu.Lock()
		defer mu.Unlock()
		items := queued
		queued = nil
		return items
	}

	reg.Register(&queueingMockTool{name: "queueprobe", queue: queue})
	provider.responses[0].ToolCalls[0].Name = "queueprobe"

	_, err := RunToolLoop(context.Background(), ToolLoopConfig{
		Provider:        provider,
		Model:           "test-model",
		Tools:           reg,
		MaxIterations:   5,
		SessionRecorder: recorder,
		SessionKey:      "native:chat-1:subagent-1",
		DrainFeedback:   drain,
	}, []providers.Message{{Role: "user", Content: "go"}}, "native", "chat-1")
	if err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}

	if len(provider.msgs) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(provider.msgs))
	}
	if idx := feedbackMessageIndex(provider.msgs[0], "steer left"); idx >= 0 {
		t.Errorf("first call already carried the feedback at index %d", idx)
	}
	if got := countFeedbackMessages(provider.msgs[1], "steer left"); got != 1 {
		t.Fatalf("second call carried %d feedback notices, want exactly 1: %+v", got, provider.msgs[1])
	}
	idx := feedbackMessageIndex(provider.msgs[1], "steer left")
	if toolIdx := lastToolResultIndex(provider.msgs[1]); idx <= toolIdx {
		t.Errorf("feedback at index %d must come after the tool results (last at %d)", idx, toolIdx)
	}

	recorded := recorder.History("native:chat-1:subagent-1")
	if feedbackMessageIndex(recorded, "steer left") < 0 {
		t.Errorf("feedback message was not recorded into the session: %+v", recorded)
	}
}

type queueingMockTool struct {
	name  string
	queue func(items ...string)
}

func (t *queueingMockTool) Name() string        { return t.name }
func (t *queueingMockTool) Description() string { return "queues feedback while it runs" }
func (t *queueingMockTool) Parameters() map[string]interface{} {
	return map[string]interface{}{"type": "object"}
}
func (t *queueingMockTool) Execute(_ context.Context, _ map[string]interface{}) *ToolResult {
	t.queue("steer left")
	return &ToolResult{ForLLM: "ok"}
}

func TestRunToolLoop_DeliversFeedbackAtFinalAnswerWithinIterationBudget(t *testing.T) {
	provider := &scriptedProvider{responses: []*providers.LLMResponse{
		{Content: "handled"},
		{Content: "final"},
	}}

	delivered := false
	result, err := RunToolLoop(context.Background(), ToolLoopConfig{
		Provider:      provider,
		Model:         "test-model",
		MaxIterations: 1,
		DrainFeedback: func() []string {
			if delivered || provider.callCount() == 0 {
				return nil
			}
			delivered = true
			return []string{"steer left"}
		},
	}, []providers.Message{{Role: "user", Content: "go"}}, "native", "chat-1")
	if err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}

	if len(provider.msgs) != 2 {
		t.Fatalf("provider calls = %d, want 2 (the queued feedback must be delivered)", len(provider.msgs))
	}
	if got := countFeedbackMessages(provider.msgs[1], "steer left"); got != 1 {
		t.Fatalf("second request carried %d feedback notices, want exactly 1: %+v", got, provider.msgs[1])
	}
	if result.Content != "final" {
		t.Errorf("final content = %q, want %q", result.Content, "final")
	}
	if result.Iterations != 1 {
		t.Errorf("iterations = %d, want 1 (the continuation must not consume the budget)", result.Iterations)
	}
}

func TestClaimCompletion_KeepsTaskRunningWhileFeedbackIsPending(t *testing.T) {
	sm := NewSubagentManager(nil, "test-model", t.TempDir(), nil, 5)
	task := &SubagentTask{ID: "subagent-1", Task: "do the thing", Status: SubagentStatusRunning}
	task.InitDoneChannel()
	sm.AddTaskForTest(task, nil)

	status, err := sm.QueueFeedback("subagent-1", "ship the diff only")
	if err != nil || status != "queued" {
		t.Fatalf("QueueFeedback = (%q, %v), want (queued, nil)", status, err)
	}

	loopResult := &ToolLoopResult{
		Content:    "STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted",
		Iterations: 2,
	}
	outcome := parseSubagentOutcome(loopResult.Content)

	feedback, done := sm.claimCompletion(task, outcome, loopResult)
	if done {
		t.Fatal("claimCompletion let the task complete with feedback still pending")
	}
	if len(feedback) != 1 || feedback[0] != "ship the diff only" {
		t.Fatalf("claimCompletion feedback = %v, want [ship the diff only]", feedback)
	}
	snapshot, ok := sm.GetTask("subagent-1")
	if !ok {
		t.Fatal("task disappeared")
	}
	if snapshot.Status != SubagentStatusRunning {
		t.Errorf("status = %q, want it kept at %q for the feedback continuation", snapshot.Status, SubagentStatusRunning)
	}
	if len(snapshot.Guidance) != 1 || snapshot.Guidance[0] != "ship the diff only" {
		t.Errorf("Guidance = %v, want the drained feedback retained", snapshot.Guidance)
	}

	feedback, done = sm.claimCompletion(task, outcome, loopResult)
	if !done || len(feedback) != 0 {
		t.Fatalf("second claimCompletion = (%v, %v), want (nil, true)", feedback, done)
	}
	snapshot, ok = sm.GetTask("subagent-1")
	if !ok {
		t.Fatal("task disappeared")
	}
	if snapshot.Status != SubagentStatusCompleted {
		t.Errorf("status = %q, want %q", snapshot.Status, SubagentStatusCompleted)
	}
	if snapshot.Iterations != 2 {
		t.Errorf("Iterations = %d, want 2", snapshot.Iterations)
	}
	if _, err := sm.QueueFeedback("subagent-1", "too late"); err == nil {
		t.Error("QueueFeedback succeeded after the completion claim")
	}
}
