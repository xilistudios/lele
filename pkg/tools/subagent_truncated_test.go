package tools

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/xilistudios/lele/pkg/notices"
	"github.com/xilistudios/lele/pkg/providers"
)

type subagentTruncationProvider struct {
	response *providers.LLMResponse
}

func (p subagentTruncationProvider) Chat(_ context.Context, _ []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	return p.response, nil
}

func (subagentTruncationProvider) GetDefaultModel() string { return "test-model" }

type sessionKeyedRecorder struct {
	mu        sync.Mutex
	bySession map[string][]providers.Message
}

func newSessionKeyedRecorder() *sessionKeyedRecorder {
	return &sessionKeyedRecorder{bySession: map[string][]providers.Message{}}
}

func (r *sessionKeyedRecorder) AddFullMessage(sessionKey string, msg providers.Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bySession[sessionKey] = append(r.bySession[sessionKey], msg)
}

func (r *sessionKeyedRecorder) Save(string) error { return nil }

func (r *sessionKeyedRecorder) messages(sessionKey string) []providers.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]providers.Message(nil), r.bySession[sessionKey]...)
}

func (r *sessionKeyedRecorder) sessions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.bySession))
	for key := range r.bySession {
		out = append(out, key)
	}
	return out
}

func spawnTruncatedSubagent(t *testing.T, response *providers.LLMResponse) (*SubagentManager, *sessionKeyedRecorder, *SubagentTask, string) {
	t.Helper()

	sm := NewSubagentManager(subagentTruncationProvider{response: response}, "test-model", t.TempDir(), nil, 10)
	recorder := newSessionKeyedRecorder()
	sm.SetSessionRecorder(recorder)

	ack, err := sm.SpawnWithOptions(context.Background(), "answer me", "label", "main", "telegram", "42", nil, SpawnOptions{})
	if err != nil {
		t.Fatalf("SpawnWithOptions: %v", err)
	}
	taskID := spawnTaskID(t, ack)
	task := awaitTaskDone(t, sm, taskID)
	return sm, recorder, task, taskID
}

func waitForSubagentResult(t *testing.T, sm *SubagentManager, taskID string) string {
	t.Helper()
	result := NewWaitForSubagentTool(sm).Execute(context.Background(), map[string]interface{}{"task_id": taskID})
	if result == nil {
		t.Fatal("wait_for_subagent returned no result")
	}
	if result.IsError {
		t.Fatalf("wait_for_subagent failed: %s", result.ForLLM)
	}
	return result.ForLLM
}

func TestSubagentTruncatedAnswer_NoticedInItsSessionAndMarkedForTheParent(t *testing.T) {
	sm, recorder, task, taskID := spawnTruncatedSubagent(t, &providers.LLMResponse{
		Content:      "STATUS: completed\nSUMMARY: Done\nDETAILS:\nThe answer is 42, and the explana",
		FinishReason: providers.FinishReasonLength,
	})

	if !task.FinalAnswerTruncated {
		t.Fatal("the finished task does not carry the truncated-answer fact")
	}

	sessions := recorder.sessions()
	if len(sessions) != 1 {
		t.Fatalf("recorded %d sessions, want 1 (the subagent's own): %v", len(sessions), sessions)
	}
	subagentSession := sessions[0]
	if !strings.HasSuffix(subagentSession, ":"+taskID) {
		t.Fatalf("recorded session %q is not the subagent session of %q", subagentSession, taskID)
	}

	found := 0
	for _, msg := range recorder.messages(subagentSession) {
		if !strings.Contains(msg.Content, notices.TruncatedResponse) {
			continue
		}
		found++
		if msg.Role != "user" {
			t.Errorf("notice role = %q, want user (a system notice)", msg.Role)
		}
		if !msg.ExcludeFromContext {
			t.Error("the notice is not excluded from context: the subagent would read it back")
		}
	}
	if found != 1 {
		t.Fatalf("notices in the subagent session = %d, want 1: %+v", found, recorder.messages(subagentSession))
	}

	parentResult := waitForSubagentResult(t, sm, taskID)
	if !strings.Contains(parentResult, notices.SubagentTruncatedAnswerMessage()) {
		t.Fatalf("the parent result does not mark the truncated answer: %q", parentResult)
	}
}

func TestSubagentCompleteAnswer_HasNoNoticeAndNoMarker(t *testing.T) {
	sm, recorder, task, taskID := spawnTruncatedSubagent(t, &providers.LLMResponse{
		Content:      "STATUS: completed\nSUMMARY: Done\nDETAILS:\nThe answer is 42.",
		FinishReason: "stop",
	})

	if task.FinalAnswerTruncated {
		t.Fatal("a complete answer was reported as truncated")
	}
	for _, session := range recorder.sessions() {
		for _, msg := range recorder.messages(session) {
			if strings.Contains(msg.Content, notices.TruncatedResponse) {
				t.Fatalf("a notice was recorded for a complete answer: %+v", msg)
			}
		}
	}

	parentResult := waitForSubagentResult(t, sm, taskID)
	if strings.Contains(parentResult, notices.SubagentTruncatedAnswerMessage()) {
		t.Fatalf("a complete answer was marked as truncated for the parent: %q", parentResult)
	}
}
