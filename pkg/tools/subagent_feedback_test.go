package tools

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/xilistudios/lele/pkg/providers"
)

const feedbackPrefix = "[System: feedback] "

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

func feedbackMessageIndex(messages []providers.Message, content string) int {
	for i, m := range messages {
		if m.Role == "user" && m.Content == feedbackPrefix+content {
			return i
		}
	}
	return -1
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
			if drained := sm.drainFeedback("subagent-1"); len(drained) != 0 {
				t.Errorf("feedback was queued on a %s task: %v", tc.status, drained)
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
	if drained := sm.drainFeedback("subagent-1"); len(drained) != 0 {
		t.Errorf("empty feedback was queued: %v", drained)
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
	if drained := sm.drainFeedback("subagent-1"); len(drained) != 0 {
		t.Errorf("pending-task feedback must live in Guidance, not the running queue: %v", drained)
	}

	sm.runTask(context.Background(), task, nil)

	if len(provider.msgs) == 0 {
		t.Fatal("provider was never called")
	}
	found := false
	for _, m := range provider.msgs[0] {
		if m.Role == "user" && strings.Contains(m.Content, "use the new schema") {
			found = true
		}
	}
	if !found {
		t.Errorf("task-start messages did not include the queued guidance: %+v", provider.msgs[0])
	}
	if snapshot, ok := sm.GetTask("subagent-1"); !ok || snapshot.Status != SubagentStatusCompleted {
		t.Errorf("task did not complete normally: ok=%v task=%+v", ok, snapshot)
	}
}

func TestDrainFeedback_IsExactlyOnce(t *testing.T) {
	sm := NewSubagentManager(nil, "test-model", t.TempDir(), nil, 5)
	task := &SubagentTask{ID: "subagent-1", Task: "x", Status: SubagentStatusRunning}
	task.InitDoneChannel()
	sm.AddTaskForTest(task, nil)

	if _, err := sm.QueueFeedback("subagent-1", "first"); err != nil {
		t.Fatalf("QueueFeedback first: %v", err)
	}
	if _, err := sm.QueueFeedback("subagent-1", "second"); err != nil {
		t.Fatalf("QueueFeedback second: %v", err)
	}

	first := sm.drainFeedback("subagent-1")
	if len(first) != 2 || first[0] != "first" || first[1] != "second" {
		t.Fatalf("first drain = %v, want [first second]", first)
	}

	if again := sm.drainFeedback("subagent-1"); len(again) != 0 {
		t.Errorf("second drain = %v, want empty", again)
	}

	if unknown := sm.drainFeedback("subagent-404"); unknown != nil {
		t.Errorf("drain of unknown task = %v, want nil", unknown)
	}
}

func TestRunToolLoop_DrainsFeedbackBetweenIterations(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(mockTool{})

	provider := &scriptedProvider{responses: []*providers.LLMResponse{
		{ToolCalls: []providers.ToolCall{{ID: "call-1", Name: "echo", Arguments: map[string]interface{}{}}}},
		{Content: "done"},
	}}
	recorder := &recordingSessionRecorder{}

	queued := []string{"steer left"}
	drains := 0
	_, err := RunToolLoop(context.Background(), ToolLoopConfig{
		Provider:        provider,
		Model:           "test-model",
		Tools:           reg,
		MaxIterations:   5,
		SessionRecorder: recorder,
		SessionKey:      "native:chat-1:subagent-1",
		DrainFeedback: func() []string {
			drains++
			items := queued
			queued = nil
			return items
		},
	}, []providers.Message{{Role: "user", Content: "go"}}, "native", "chat-1")
	if err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}

	if drains == 0 {
		t.Fatal("DrainFeedback was never called")
	}
	if len(provider.msgs) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(provider.msgs))
	}
	if idx := feedbackMessageIndex(provider.msgs[0], "steer left"); idx >= 0 {
		t.Errorf("first call already carried the feedback at index %d", idx)
	}
	idx := feedbackMessageIndex(provider.msgs[1], "steer left")
	if idx < 0 {
		t.Fatalf("second call did not carry the feedback: %+v", provider.msgs[1])
	}
	if toolIdx := lastToolResultIndex(provider.msgs[1]); idx <= toolIdx {
		t.Errorf("feedback at index %d must come after the tool results (last at %d)", idx, toolIdx)
	}

	recorded := recorder.History("native:chat-1:subagent-1")
	if feedbackMessageIndex(recorded, "steer left") < 0 {
		t.Errorf("feedback message was not recorded into the session: %+v", recorded)
	}
}
