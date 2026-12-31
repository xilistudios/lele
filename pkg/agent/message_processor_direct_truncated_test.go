package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/xilistudios/lele/pkg/notices"
	"github.com/xilistudios/lele/pkg/providers"
)

// TestProcessDirect_TruncatedResponseIncludesNoticeInReturnedText is the M3
// regression test: a truncated (finish_reason=length) turn through the CLI
// direct path must surface notices.TruncatedResponseMessage() in the string
// ProcessDirect returns (the CLI stdout), exactly once, without publishing
// anything on the outbound bus.
func TestProcessDirect_TruncatedResponseIncludesNoticeInReturnedText(t *testing.T) {
	const answer = "The answer is 42, and the explana"
	al, msgBus := newDirectTestLoop(t, answer)

	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("No default agent found")
	}
	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content:      answer,
			FinishReason: providers.FinishReasonLength,
			ToolCalls:    []providers.ToolCall{},
		},
	}

	resp, err := al.providable.ProcessDirect(context.Background(), "hello from the cli", "cli:default")
	if err != nil {
		t.Fatalf("ProcessDirect failed: %v", err)
	}
	if !strings.HasPrefix(resp, answer) {
		t.Fatalf("ProcessDirect returned %q, want it to start with the truncated answer %q", resp, answer)
	}
	notice := notices.TruncatedResponseMessage()
	if got := strings.Count(resp, notice); got != 1 {
		t.Fatalf("ProcessDirect returned %q, want exactly one occurrence of the truncation notice %q (got %d)", resp, notice, got)
	}
	if drained := drainOutbound(msgBus); len(drained) != 0 {
		t.Fatalf("ProcessDirect published %d outbound message(s) for a truncated turn, want 0 (CLI contract: return the text, publish nothing): %+v", len(drained), drained)
	}

	// The persisted history must keep exactly one ExcludeFromContext notice
	// (the DB side of #510 was already correct and must not regress).
	history := agent.Sessions.GetHistory("cli:default")
	stored := truncationNoticeMessages(history, answer)
	if len(stored) != 1 {
		t.Fatalf("stored truncation notices = %d, want 1; history: %+v", len(stored), history)
	}
	if !stored[0].ExcludeFromContext {
		t.Error("stored truncation notice is not excluded from context")
	}
}

// TestProcessDirect_CompleteResponseHasNoTruncationNotice pins the
// non-truncated counterpart: a complete turn must not gain a notice.
func TestProcessDirect_CompleteResponseHasNoTruncationNotice(t *testing.T) {
	const answer = "The answer is 42."
	al, _ := newDirectTestLoop(t, answer)

	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("No default agent found")
	}
	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content:      answer,
			FinishReason: "stop",
			ToolCalls:    []providers.ToolCall{},
		},
	}

	resp, err := al.providable.ProcessDirect(context.Background(), "hello from the cli", "cli:default")
	if err != nil {
		t.Fatalf("ProcessDirect failed: %v", err)
	}
	if resp != answer {
		t.Fatalf("ProcessDirect returned %q, want exactly %q (no truncation notice on a complete response)", resp, answer)
	}
}
