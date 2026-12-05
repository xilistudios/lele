package tools

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/xilistudios/lele/pkg/providers"
)

type loopingProvider struct {
	mu        sync.Mutex
	calls     int
	msgs      [][]providers.Message
	buildCall func(iteration int) []providers.ToolCall
	finalAt   int
}

func (p *loopingProvider) Chat(_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	snapshot := make([]providers.Message, len(messages))
	copy(snapshot, messages)
	p.msgs = append(p.msgs, snapshot)
	p.calls++
	if p.finalAt > 0 && p.calls >= p.finalAt {
		return &providers.LLMResponse{Content: "STATUS: completed\nSUMMARY: finished\nDETAILS:\n-"}, nil
	}
	return &providers.LLMResponse{ToolCalls: p.buildCall(p.calls)}, nil
}

func (p *loopingProvider) GetDefaultModel() string { return "test-model" }

func (p *loopingProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *loopingProvider) messagesSeen() [][]providers.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([][]providers.Message, len(p.msgs))
	copy(out, p.msgs)
	return out
}

func echoRegistry() *ToolRegistry {
	registry := NewToolRegistry()
	registry.Register(mockTool{})
	return registry
}

func varyingEchoCall(iteration int) []providers.ToolCall {
	return []providers.ToolCall{{
		ID:        fmt.Sprintf("call-%d", iteration),
		Name:      "echo",
		Arguments: map[string]interface{}{"iteration": float64(iteration)},
	}}
}

func fixedEchoCall(int) []providers.ToolCall {
	return []providers.ToolCall{{
		ID:        "call-fixed",
		Name:      "echo",
		Arguments: map[string]interface{}{"path": "/tmp/unchanged"},
	}}
}

func TestRunToolLoopAppliesDefaultIterationCap(t *testing.T) {
	provider := &loopingProvider{buildCall: varyingEchoCall}

	result, err := RunToolLoop(context.Background(), ToolLoopConfig{
		Provider: provider,
		Model:    "test-model",
		Tools:    echoRegistry(),
	}, []providers.Message{{Role: "user", Content: "go"}}, "cli", "direct")
	if err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}

	if provider.callCount() != defaultToolLoopMaxIterations {
		t.Errorf("provider calls = %d, want %d (zero MaxIterations must fall back to the default cap)", provider.callCount(), defaultToolLoopMaxIterations)
	}
	if result.Iterations != defaultToolLoopMaxIterations {
		t.Errorf("iterations = %d, want %d", result.Iterations, defaultToolLoopMaxIterations)
	}
	if result.Content != toolLoopMaxIterationsContent {
		t.Errorf("content = %q, want the max-iterations notice", result.Content)
	}
}

func TestRunToolLoopNegativeMaxIterationsDisablesCap(t *testing.T) {
	provider := &loopingProvider{buildCall: varyingEchoCall, finalAt: defaultToolLoopMaxIterations + 5}

	result, err := RunToolLoop(context.Background(), ToolLoopConfig{
		Provider:      provider,
		Model:         "test-model",
		Tools:         echoRegistry(),
		MaxIterations: toolLoopUnlimitedIterations,
	}, []providers.Message{{Role: "user", Content: "go"}}, "cli", "direct")
	if err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}

	if provider.callCount() != defaultToolLoopMaxIterations+5 {
		t.Errorf("provider calls = %d, want %d past the default cap", provider.callCount(), defaultToolLoopMaxIterations+5)
	}
	if !strings.Contains(result.Content, "STATUS: completed") {
		t.Errorf("content = %q, want the provider's final answer", result.Content)
	}
}

func TestRunToolLoopStopsRepeatedToolCalls(t *testing.T) {
	provider := &loopingProvider{buildCall: fixedEchoCall}

	result, err := RunToolLoop(context.Background(), ToolLoopConfig{
		Provider: provider,
		Model:    "test-model",
		Tools:    echoRegistry(),
	}, []providers.Message{{Role: "user", Content: "go"}}, "cli", "direct")
	if err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}

	if provider.callCount() != toolLoopRepeatStopAt {
		t.Errorf("provider calls = %d, want %d (repeated identical calls must stop the loop)", provider.callCount(), toolLoopRepeatStopAt)
	}
	if result.Iterations != toolLoopRepeatStopAt {
		t.Errorf("iterations = %d, want %d", result.Iterations, toolLoopRepeatStopAt)
	}
	if result.Content != toolLoopRepeatedCallsContent {
		t.Errorf("content = %q, want the repeated-calls notice", result.Content)
	}

	seen := provider.messagesSeen()
	if len(seen) == 0 {
		t.Fatal("provider never called")
	}
	guidanceSeen := 0
	for _, msg := range seen[len(seen)-1] {
		if msg.Role == "user" && strings.Contains(msg.Content, "GUIDANCE: You have sent the same tool calls repeatedly") {
			guidanceSeen++
		}
	}
	wantGuidance := (toolLoopRepeatStopAt - 1) / toolLoopRepeatGuidanceAt
	if guidanceSeen != wantGuidance {
		t.Errorf("guidance injected %d times, want %d", guidanceSeen, wantGuidance)
	}
}

func TestRunToolLoopDoesNotStopOnDistinctToolCalls(t *testing.T) {
	provider := &loopingProvider{buildCall: varyingEchoCall, finalAt: 6}

	result, err := RunToolLoop(context.Background(), ToolLoopConfig{
		Provider: provider,
		Model:    "test-model",
		Tools:    echoRegistry(),
	}, []providers.Message{{Role: "user", Content: "go"}}, "cli", "direct")
	if err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}

	if result.Content != "STATUS: completed\nSUMMARY: finished\nDETAILS:\n-" {
		t.Errorf("content = %q, want the provider's final answer", result.Content)
	}
	if provider.callCount() != 6 {
		t.Errorf("provider calls = %d, want 6", provider.callCount())
	}
}
func waitOnlyRegistry(sm *SubagentManager) *ToolRegistry {
	registry := NewToolRegistry()
	registry.Register(NewWaitForSubagentTool(sm))
	return registry
}

func fixedWaitCall(taskID string) func(int) []providers.ToolCall {
	return func(int) []providers.ToolCall {
		return []providers.ToolCall{{
			ID:        "call-wait",
			Name:      "wait_for_subagent",
			Arguments: map[string]interface{}{"task_id": taskID, "timeout_seconds": float64(1)},
		}}
	}
}

func TestRunToolLoopDoesNotStopRepeatedWaitForSubagent(t *testing.T) {
	sm, provider := newBlockingSubagentManager(t)
	t.Cleanup(func() { sm.StopAll() })

	msg, err := sm.Spawn(context.Background(), "block forever", "wait-me", "agent", "native", "chat-wait", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	taskID := subagentIDFromSpawnMessage(t, msg)
	waitProviderEntered(t, provider)

	const waitCalls = 20
	llm := &loopingProvider{buildCall: fixedWaitCall(taskID), finalAt: waitCalls + 1}

	result, err := RunToolLoop(context.Background(), ToolLoopConfig{
		Provider: llm,
		Model:    "test-model",
		Tools:    waitOnlyRegistry(sm),
	}, []providers.Message{{Role: "user", Content: "wait for the child"}}, "cli", "direct")
	if err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}

	if strings.Contains(result.Content, "same tool calls kept repeating") {
		t.Fatalf("a polling waiter was stopped by the repeated-call guard: %q", result.Content)
	}
	if llm.callCount() != waitCalls+1 {
		t.Errorf("provider calls = %d, want %d (identical wait_for_subagent calls must not stop the loop)", llm.callCount(), waitCalls+1)
	}
	if !strings.Contains(result.Content, "STATUS: completed") {
		t.Errorf("content = %q, want the provider's final answer", result.Content)
	}

	task, ok := sm.GetTask(taskID)
	if !ok || task == nil {
		t.Fatalf("child task %s vanished", taskID)
	}
	if task.Status != SubagentStatusRunning {
		t.Errorf("child status = %q, want %q (the waiter must not disturb the child)", task.Status, SubagentStatusRunning)
	}

	for _, seen := range llm.messagesSeen() {
		for _, message := range seen {
			if message.Role == "user" && strings.Contains(message.Content, "GUIDANCE: You have sent the same tool calls repeatedly") {
				t.Fatalf("loop guidance was injected into a polling waiter")
			}
		}
	}
}

func TestRunToolLoopStopsRepeatedMixedWaitAndWorkCalls(t *testing.T) {
	registry := NewToolRegistry()
	registry.Register(namedMockTool{toolName: "sleep"})
	registry.Register(mockTool{})

	provider := &loopingProvider{buildCall: func(int) []providers.ToolCall {
		return []providers.ToolCall{
			{ID: "call-sleep", Name: "sleep", Arguments: map[string]interface{}{"seconds": float64(1)}},
			{ID: "call-echo", Name: "echo", Arguments: map[string]interface{}{"path": "/tmp/unchanged"}},
		}
	}}

	result, err := RunToolLoop(context.Background(), ToolLoopConfig{
		Provider: provider,
		Model:    "test-model",
		Tools:    registry,
	}, []providers.Message{{Role: "user", Content: "go"}}, "cli", "direct")
	if err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}

	if provider.callCount() != toolLoopRepeatStopAt {
		t.Errorf("provider calls = %d, want %d (a signature that mixes a poll with real work must still stop)", provider.callCount(), toolLoopRepeatStopAt)
	}
	if result.Content != toolLoopRepeatedCallsContent {
		t.Errorf("content = %q, want the repeated-calls notice", result.Content)
	}
}

func TestToolLoopWaitPollToolSetCoversEveryPollingTool(t *testing.T) {
	tools := []Tool{
		NewWaitForSubagentTool(nil),
		NewSleepTool(),
		NewGetBackgroundExecOutputTool(nil),
		NewListBackgroundExecsTool(nil),
		NewListSubagentsTool(nil),
	}
	for _, tool := range tools {
		if _, ok := toolLoopWaitPollTools[tool.Name()]; !ok {
			t.Errorf("polling tool %q is missing from toolLoopWaitPollTools", tool.Name())
		}
	}
	for _, name := range []string{"read_file", "write_file", "edit_file", "bash", "subagent", "echo", ""} {
		if _, ok := toolLoopWaitPollTools[name]; ok {
			t.Errorf("%q must not be treated as a polling tool", name)
		}
	}
}
func TestDefaultToolLoopCapLeavesRoomForLongCodingRuns(t *testing.T) {
	if defaultToolLoopMaxIterations < 100 {
		t.Errorf("defaultToolLoopMaxIterations = %d, want at least 100 so a multi-file coding run is not truncated by the last-resort cap", defaultToolLoopMaxIterations)
	}
	if defaultToolLoopMaxIterations <= toolLoopRepeatStopAt {
		t.Errorf("defaultToolLoopMaxIterations = %d must sit well above the repeat guard threshold %d", defaultToolLoopMaxIterations, toolLoopRepeatStopAt)
	}
}
