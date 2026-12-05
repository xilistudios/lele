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
