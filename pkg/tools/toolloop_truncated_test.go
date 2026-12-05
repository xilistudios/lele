package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/xilistudios/lele/pkg/notices"
	"github.com/xilistudios/lele/pkg/providers"
)

func TestRunToolLoop_TruncatedArgumentsAreNotExecuted(t *testing.T) {
	rec := &toolCallTestRecorder{}
	writer := &countingTool{name: "write_file"}
	provider := &toolCallScriptProvider{responses: []*providers.LLMResponse{
		{ToolCalls: []providers.ToolCall{{
			ID:   "call_cut",
			Type: "function",
			Function: &providers.FunctionCall{
				Name:      "write_file",
				Arguments: `{"path":"/tmp/big.go","content":"package main`,
			},
		}}},
		{Content: "done"},
	}}

	cfg := newToolCallLoopConfig(provider, writer)
	cfg.SessionRecorder = rec

	if _, err := RunToolLoop(context.Background(), cfg,
		[]providers.Message{{Role: "user", Content: "write it"}}, "cli", "direct"); err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}

	if got := writer.count(); got != 0 {
		t.Fatalf("a call with cut-off arguments reached the tool %d time(s)", got)
	}

	msgs := rec.all()
	var toolMsg *providers.Message
	for i := range msgs {
		if msgs[i].Role == "tool" {
			toolMsg = &msgs[i]
		}
	}
	if toolMsg == nil {
		t.Fatal("no tool result recorded: the model got no feedback about the call")
	}
	if toolMsg.ToolCallID != "call_cut" {
		t.Fatalf("tool result keyed to %q, want call_cut", toolMsg.ToolCallID)
	}
	for _, want := range []string{"cut off", "output token limit", "append"} {
		if !strings.Contains(toolMsg.Content, want) {
			t.Fatalf("tool result does not mention %q: %q", want, toolMsg.Content)
		}
	}
	if !strings.Contains(toolMsg.Content, "path") {
		t.Fatalf("tool result lost the surviving arguments: %q", toolMsg.Content)
	}

	assertNoPoisonedToolCalls(t, msgs)
}

func TestRunToolLoop_CompleteArgumentsAreExecuted(t *testing.T) {
	writer := &countingTool{name: "write_file"}
	provider := &toolCallScriptProvider{responses: []*providers.LLMResponse{
		{ToolCalls: []providers.ToolCall{{
			ID:   "call_ok",
			Type: "function",
			Function: &providers.FunctionCall{
				Name:      "write_file",
				Arguments: `{"path":"/tmp/a.go","content":"package main"}`,
			},
		}}},
		{Content: "done"},
	}}

	cfg := newToolCallLoopConfig(provider, writer)
	cfg.SessionRecorder = &toolCallTestRecorder{}

	if _, err := RunToolLoop(context.Background(), cfg,
		[]providers.Message{{Role: "user", Content: "write it"}}, "cli", "direct"); err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}
	if got := writer.count(); got != 1 {
		t.Fatalf("complete call executed %d times, want 1", got)
	}
}
func TestRunToolLoop_TruncatedFinalAnswerIsNoticedInTheSubagentSession(t *testing.T) {
	rec := &toolCallTestRecorder{}
	provider := &toolCallScriptProvider{responses: []*providers.LLMResponse{
		{Content: "The answer is 42, and the explana", FinishReason: providers.FinishReasonLength},
	}}

	cfg := newToolCallLoopConfig(provider)
	cfg.SessionRecorder = rec

	result, err := RunToolLoop(context.Background(), cfg,
		[]providers.Message{{Role: "user", Content: "answer me"}}, "cli", "direct")
	if err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}

	if !result.FinalAnswerTruncated {
		t.Fatal("the loop did not report the truncated final answer to its caller")
	}

	recorded := rec.all()
	found := 0
	for _, msg := range recorded {
		if !strings.Contains(msg.Content, notices.TruncatedResponse) {
			continue
		}
		found++
		if msg.Role != "user" {
			t.Errorf("notice role = %q, want user (a system notice)", msg.Role)
		}
		if !msg.ExcludeFromContext {
			t.Error("the notice is not excluded from context: the subagent would read it back on its next turn")
		}
	}
	if found != 1 {
		t.Fatalf("notices recorded in the subagent session = %d, want 1; recorded: %+v", found, recorded)
	}

	answers := 0
	for _, msg := range recorded {
		if msg.Role == "assistant" && msg.Content == "The answer is 42, and the explana" {
			answers++
		}
	}
	if answers != 1 {
		t.Fatalf("the truncated answer was stored %d time(s), want exactly 1: %+v", answers, recorded)
	}
}

func TestRunToolLoop_CompleteFinalAnswerIsNotMarkedTruncated(t *testing.T) {
	rec := &toolCallTestRecorder{}
	provider := &toolCallScriptProvider{responses: []*providers.LLMResponse{
		{Content: "The answer is 42.", FinishReason: "stop"},
	}}

	cfg := newToolCallLoopConfig(provider)
	cfg.SessionRecorder = rec

	result, err := RunToolLoop(context.Background(), cfg,
		[]providers.Message{{Role: "user", Content: "answer me"}}, "cli", "direct")
	if err != nil {
		t.Fatalf("RunToolLoop: %v", err)
	}

	if result.FinalAnswerTruncated {
		t.Fatal("a complete final answer was reported as truncated")
	}
	for _, msg := range rec.all() {
		if strings.Contains(msg.Content, notices.TruncatedResponse) {
			t.Fatalf("a notice was recorded for a complete answer: %+v", msg)
		}
	}
}
