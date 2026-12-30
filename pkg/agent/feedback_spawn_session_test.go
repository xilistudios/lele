package agent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/providers"
	"github.com/xilistudios/lele/pkg/tools"
)

const (
	feedbackSpawnInstruction = "kick off the spawned work"
	feedbackSpawnTask        = "spawned work item"
	feedbackSpawnGuidance    = "here is the context you asked for"
)

type feedbackSpawnReply func(messages string) *providers.LLMResponse

func newFeedbackSpawnProvider(reply feedbackSpawnReply) *llmRunnerMockLLMProvider {
	var (
		mu          sync.Mutex
		spawnIssued bool
	)
	return &llmRunnerMockLLMProvider{onChatCalled: func(ctx context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
		text := flattenMessages(messages)
		if !strings.Contains(text, feedbackSpawnInstruction) {
			return reply(text), nil
		}

		mu.Lock()
		defer mu.Unlock()
		if spawnIssued {
			return &providers.LLMResponse{Content: "parent done"}, nil
		}
		spawnIssued = true
		return &providers.LLMResponse{ToolCalls: []providers.ToolCall{{
			ID:        "call_spawn",
			Type:      "function",
			Name:      "spawn",
			Arguments: map[string]interface{}{"task": feedbackSpawnTask, "label": "feedback spawned"},
		}}}, nil
	}}
}

func runFeedbackSpawnTurn(t *testing.T, reply feedbackSpawnReply) (*AgentLoop, *bus.MessageBus, string) {
	t.Helper()

	al, msgBus := newDurableInboundTestLoop(t, newFeedbackSpawnProvider(reply))
	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("registry returned no default agent")
	}

	const sessionKey = "session-feedback-spawn"
	delivery, err := al.SendFeedback(sessionKey, feedbackSpawnInstruction)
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
	drainOutboundNow(t, msgBus)

	tasks := requireSubagentManagerForTest(t, al).ListTasks()
	if len(tasks) != 1 {
		t.Fatalf("the feedback turn spawned %d subagent tasks, want 1", len(tasks))
	}
	return al, msgBus, tasks[0].ID
}

func TestFeedbackTurnSpawn_ListedAndControlledThroughTheParentSession(t *testing.T) {
	blocked := make(chan struct{})
	t.Cleanup(func() { close(blocked) })

	al, _, taskID := runFeedbackSpawnTurn(t, func(string) *providers.LLMResponse {
		<-blocked
		return &providers.LLMResponse{Content: "STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted"}
	})

	sm := requireSubagentManagerForTest(t, al)
	task, ok := sm.GetTask(taskID)
	if !ok {
		t.Fatalf("task %q is missing from the manager", taskID)
	}
	const parentKey = "session-feedback-spawn"
	if task.SpawnerSessionKey != parentKey {
		t.Fatalf("SpawnerSessionKey = %q, want the parent session %q", task.SpawnerSessionKey, parentKey)
	}
	if task.OriginSessionKey == parentKey || !strings.Contains(task.OriginSessionKey, parentKey) {
		t.Fatalf("OriginSessionKey = %q, want the synthetic feedback origin that hides the real parent", task.OriginSessionKey)
	}

	listed := al.subagentTasksBySessionKey()
	if _, synthetic := listed[task.OriginSessionKey]; synthetic {
		t.Errorf("the index groups the task under the synthetic origin %q: %+v", task.OriginSessionKey, listed[task.OriginSessionKey])
	}
	underParent := listed[parentKey]
	if len(underParent) != 1 || underParent[0].TaskID != taskID {
		t.Fatalf("subagents indexed under the parent session = %+v, want only task %q", underParent, taskID)
	}
	if want := parentKey + ":" + taskID; underParent[0].SessionKey != want {
		t.Errorf("indexed SessionKey = %q, want %q", underParent[0].SessionKey, want)
	}

	if _, found := al.toolCoordinator.subagentTaskInSession(parentKey, taskID); !found {
		t.Error("the scoped lookup of the parent session did not find the task it spawned")
	}
	if parent := al.GetSubagentParentSessionKey(task.OriginSessionKey + ":" + taskID); parent != parentKey {
		t.Errorf("GetSubagentParentSessionKey = %q, want the parent %q", parent, parentKey)
	}

	delivery, err := al.SendSubagentFeedback(context.Background(), parentKey, taskID, "steer the work")
	if err != nil {
		t.Fatalf("SendSubagentFeedback through the parent session returned error: %v", err)
	}
	if delivery != feedbackDeliveryQueued {
		t.Errorf("feedback delivery = %q, want %q", delivery, feedbackDeliveryQueued)
	}

	if !al.StopSubagentTask(parentKey, taskID) {
		t.Error("StopSubagentTask through the parent session = false, want the task stopped")
	}
	requireTaskStatus(t, sm, taskID, tools.SubagentStatusCancelled)
}

func TestFeedbackTurnSpawn_NeedsContextContinuesThroughTheParentSession(t *testing.T) {
	al, msgBus, taskID := runFeedbackSpawnTurn(t, func(messages string) *providers.LLMResponse {
		if strings.Contains(messages, feedbackSpawnGuidance) {
			return &providers.LLMResponse{Content: "STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted"}
		}
		return &providers.LLMResponse{Content: "STATUS: needs_context\nSUMMARY: Waiting\nCONTEXT_NEEDED: the staging key"}
	})

	const parentKey = "session-feedback-spawn"
	sm := requireSubagentManagerForTest(t, al)
	if !waitFor(t, 10*time.Second, func() bool {
		task, ok := sm.GetTask(taskID)
		return ok && task.Status == tools.SubagentStatusNeedsContext
	}) {
		t.Fatal("the spawned task never reached needs_context")
	}

	delivery, err := al.SendSubagentFeedback(context.Background(), parentKey, taskID, feedbackSpawnGuidance)
	if err != nil {
		t.Fatalf("SendSubagentFeedback through the parent session returned error: %v", err)
	}
	if delivery != feedbackDeliveryContinued {
		t.Fatalf("feedback delivery = %q, want %q", delivery, feedbackDeliveryContinued)
	}
	if !waitFor(t, 10*time.Second, func() bool {
		task, ok := sm.GetTask(taskID)
		return ok && task.IsTerminal()
	}) {
		t.Fatal("the waiting task never resumed to a terminal status")
	}

	resumed, ok := recvInbound(t, msgBus, 5*time.Second)
	if !ok {
		t.Fatal("the parent session received no resume inbound for the continued task")
	}
	if resumed.SessionKey != parentKey {
		t.Errorf("resumed inbound SessionKey = %q, want the parent %q", resumed.SessionKey, parentKey)
	}
}

func TestSubagentTaskInSession_LegacyTaskWithoutSpawnerResolvesViaOrigin(t *testing.T) {
	al, _ := newDurableInboundTestLoop(t, newRequestRecordingProvider("parent answer"))
	sm := requireSubagentManagerForTest(t, al)

	const (
		sessionKey = "session-legacy-origin"
		taskID     = "subagent-legacy"
		otherKey   = "session-legacy-origin-other"
	)
	now := time.Now().UnixMilli()
	sm.AddTaskForTest(&tools.SubagentTask{
		ID:               taskID,
		Task:             "legacy task",
		Label:            "legacy",
		AgentID:          al.getDefaultAgentID(),
		Status:           tools.SubagentStatusNeedsContext,
		Summary:          "seeded",
		OriginChannel:    "native",
		OriginChatID:     sessionKey,
		OriginSessionKey: sessionKey,
		Created:          now,
		Updated:          now,
	}, nil)

	listed := al.subagentTasksBySessionKey()
	if underParent := listed[sessionKey]; len(underParent) != 1 || underParent[0].TaskID != taskID {
		t.Fatalf("subagents indexed under the origin session = %+v, want only task %q", underParent, taskID)
	}
	if _, found := al.toolCoordinator.subagentTaskInSession(sessionKey, taskID); !found {
		t.Error("the scoped lookup did not find a task that only records its origin session")
	}
	if _, found := al.toolCoordinator.subagentTaskInSession(otherKey, taskID); found {
		t.Error("the scoped lookup found the task through an unrelated session key")
	}
}
