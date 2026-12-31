package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/xilistudios/lele/pkg/providers"
	"github.com/xilistudios/lele/pkg/store"
	"github.com/xilistudios/lele/pkg/tools"
)

func TestRunLLMIteration_PersistsToolStepsIncrementally(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	s, err := store.Open(filepath.Join(tmpDir, "live-trace.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()
	agent.Sessions.SetSessionRepo(s.Sessions())

	sessionKey := "live-trace-session"

	countPersisted := func(role string) int {
		t.Helper()
		var n int
		if err := s.DB().QueryRow(
			"SELECT COUNT(*) FROM session_messages WHERE session_key = ? AND role = ?",
			sessionKey, role,
		).Scan(&n); err != nil {
			t.Fatalf("count persisted %s rows: %v", role, err)
		}
		return n
	}

	agent.Sessions.AddMessage(sessionKey, "user", "run it")
	if err := agent.Sessions.Save(sessionKey); err != nil {
		t.Fatalf("save user message: %v", err)
	}

	assistantCallsDuringTool := -1
	toolResultsBeforeNextLLM := -1

	agent.Tools.Register(&llmRunnerMockCustomTool{
		name: "exec",
		executeFunc: func(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
			assistantCallsDuringTool = countPersisted("assistant")
			return tools.SilentResult("done")
		},
	})

	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, toolDefs []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			if callCount == 1 {
				return &providers.LLMResponse{
					ToolCalls: []providers.ToolCall{
						{ID: "call_live", Type: "function", Name: "exec",
							Function:  &providers.FunctionCall{Name: "exec", Arguments: `{"command":"sleep 25"}`},
							Arguments: map[string]interface{}{"command": "sleep 25"}},
					},
				}, nil
			}
			toolResultsBeforeNextLLM = countPersisted("tool")
			return &providers.LLMResponse{Content: "OK"}, nil
		},
	}

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "run it"},
	}
	opts := processOptions{
		SessionKey:   sessionKey,
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	content, _, err := runner.runLLMIteration(context.Background(), agent, messages, opts)
	if err != nil {
		t.Fatalf("runLLMIteration: %v", err)
	}
	if content != "OK" {
		t.Fatalf("unexpected final content %q", content)
	}

	if assistantCallsDuringTool < 1 {
		t.Fatalf("assistant tool-call message was not persisted before/during tool execution (persisted assistant rows: %d); traces only appear at turn end", assistantCallsDuringTool)
	}
	if toolResultsBeforeNextLLM < 1 {
		t.Fatalf("tool result was not persisted before the next LLM iteration (persisted tool rows: %d); traces only appear at turn end", toolResultsBeforeNextLLM)
	}

	if err := agent.Sessions.Save(sessionKey); err != nil {
		t.Fatalf("final save: %v", err)
	}

	var total, distinctSeq int
	if err := s.DB().QueryRow(
		"SELECT COUNT(*), COUNT(DISTINCT seq) FROM session_messages WHERE session_key = ?",
		sessionKey,
	).Scan(&total, &distinctSeq); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if total != 4 || distinctSeq != 4 {
		t.Fatalf("expected exactly 4 unique rows (user, assistant tool_calls, tool, assistant final), got total=%d distinct=%d", total, distinctSeq)
	}
	if n := countPersisted("tool"); n != 1 {
		t.Fatalf("tool result duplicated: %d rows", n)
	}
}
