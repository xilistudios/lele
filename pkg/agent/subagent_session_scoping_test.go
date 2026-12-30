package agent

import (
	"context"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/providers"
	"github.com/xilistudios/lele/pkg/tools"
)

func newCollidingSubagentManagers(t *testing.T, al *AgentLoop) (*tools.SubagentManager, *tools.SubagentManager) {
	t.Helper()

	primary := requireSubagentManagerForTest(t, al)
	secondary := tools.NewSubagentManager(nil, "test-model", t.TempDir(), nil, 10)
	al.toolCoordinator = newToolCoordinatorWithSubagents(al, map[string]*tools.SubagentManager{
		"primary":   primary,
		"secondary": secondary,
	}, nil, nil)
	return primary, secondary
}

func seedScopedSubagentTask(sm *tools.SubagentManager, taskID, sessionKey, status string) {
	seedScopedSubagentTaskForAgent(sm, taskID, sessionKey, status, "coder")
}

func seedScopedSubagentTaskForAgent(sm *tools.SubagentManager, taskID, sessionKey, status, agentID string) {
	now := time.Now().UnixMilli()
	sm.AddTaskForTest(&tools.SubagentTask{
		ID:                taskID,
		Task:              "scoped task " + taskID,
		Label:             taskID,
		AgentID:           agentID,
		Status:            status,
		Summary:           "seeded",
		OriginChannel:     "native",
		OriginChatID:      sessionKey,
		OriginSessionKey:  sessionKey,
		SpawnerSessionKey: sessionKey,
		Created:           now,
		Updated:           now,
	}, nil)
}

func requireTaskStatus(t *testing.T, sm *tools.SubagentManager, taskID, want string) *tools.SubagentTask {
	t.Helper()

	task, ok := sm.GetTask(taskID)
	if !ok {
		t.Fatalf("task %s is missing from the manager", taskID)
	}
	if task.Status != want {
		t.Errorf("task %s status = %q, want %q", taskID, task.Status, want)
	}
	return task
}

func TestStopSubagentTask_ScopesToTheParentSession(t *testing.T) {
	al, _ := newDurableInboundTestLoop(t, newRequestRecordingProvider("parent answer"))
	primary, secondary := newCollidingSubagentManagers(t, al)

	const (
		sessionA = "session-scope-stop-a"
		sessionB = "session-scope-stop-b"
	)
	seedScopedSubagentTask(primary, "subagent-1", sessionA, tools.SubagentStatusPending)
	seedScopedSubagentTask(secondary, "subagent-1", sessionB, tools.SubagentStatusPending)
	seedScopedSubagentTask(secondary, "subagent-2", sessionB, tools.SubagentStatusPending)

	if !al.StopSubagentTask(sessionA, "subagent-1") {
		t.Fatal("StopSubagentTask(sessionA, subagent-1) = false, want the task owned by session A stopped")
	}
	requireTaskStatus(t, primary, "subagent-1", tools.SubagentStatusCancelled)
	requireTaskStatus(t, secondary, "subagent-1", tools.SubagentStatusPending)

	if al.StopSubagentTask(sessionA, "subagent-2") {
		t.Error("StopSubagentTask(sessionA, subagent-2) = true, want another session's task untouched")
	}
	requireTaskStatus(t, secondary, "subagent-2", tools.SubagentStatusPending)

	if al.StopSubagentTask(sessionA, "subagent-404") {
		t.Error("StopSubagentTask(sessionA, subagent-404) = true, want false for an unknown task")
	}
}

func TestSendSubagentFeedback_ScopesToTheParentSession(t *testing.T) {
	al, _ := newDurableInboundTestLoop(t, newRequestRecordingProvider("parent answer"))
	primary, secondary := newCollidingSubagentManagers(t, al)

	const (
		sessionA = "session-scope-feedback-a"
		sessionB = "session-scope-feedback-b"
	)
	seedScopedSubagentTask(primary, "subagent-1", sessionA, tools.SubagentStatusPending)
	seedScopedSubagentTask(secondary, "subagent-1", sessionB, tools.SubagentStatusPending)
	seedScopedSubagentTask(secondary, "subagent-2", sessionB, tools.SubagentStatusNeedsContext)

	delivery, err := al.SendSubagentFeedback(context.Background(), sessionA, "subagent-1", "focus on the parser")
	if err != nil {
		t.Fatalf("SendSubagentFeedback: %v", err)
	}
	if delivery != feedbackDeliveryQueued {
		t.Fatalf("delivery = %q, want %q", delivery, feedbackDeliveryQueued)
	}

	steered := requireTaskStatus(t, primary, "subagent-1", tools.SubagentStatusPending)
	if len(steered.Guidance) != 1 || steered.Guidance[0] != "focus on the parser" {
		t.Errorf("session A guidance = %v, want the feedback queued on its own task", steered.Guidance)
	}
	untouched := requireTaskStatus(t, secondary, "subagent-1", tools.SubagentStatusPending)
	if len(untouched.Guidance) != 0 {
		t.Errorf("session B guidance = %v, want the other session's task untouched", untouched.Guidance)
	}

	_, err = al.SendSubagentFeedback(context.Background(), sessionA, "subagent-2", "keep going")
	if err == nil {
		t.Fatal("SendSubagentFeedback(sessionA, subagent-2) = nil, want a not-found error for another session's task")
	}
	if err.Error() != "subagent task not found: subagent-2" {
		t.Errorf("error = %q, want the generic not-found error", err.Error())
	}
	waiting := requireTaskStatus(t, secondary, "subagent-2", tools.SubagentStatusNeedsContext)
	if len(waiting.Guidance) != 0 {
		t.Errorf("session B needs_context guidance = %v, want no continuation started", waiting.Guidance)
	}
}

func TestSendSubagentFeedback_NeedsContextContinuesTheValidatedManager(t *testing.T) {
	provider := newRequestRecordingProvider("STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted")
	al, _ := newDurableInboundTestLoop(t, provider)
	primary, secondary := newCollidingSubagentManagers(t, al)

	const (
		sessionA = "session-scope-continue-a"
		sessionB = "session-scope-continue-b"
	)
	seedScopedSubagentTask(primary, "subagent-3", sessionA, tools.SubagentStatusNeedsContext)
	seedScopedSubagentTask(secondary, "subagent-3", sessionB, tools.SubagentStatusNeedsContext)

	delivery, err := al.SendSubagentFeedback(context.Background(), sessionA, "subagent-3", "use the staging key")
	if err != nil {
		t.Fatalf("SendSubagentFeedback: %v", err)
	}
	if delivery != feedbackDeliveryContinued {
		t.Fatalf("delivery = %q, want %q", delivery, feedbackDeliveryContinued)
	}

	if !waitFor(t, 10*time.Second, func() bool {
		task, ok := primary.GetTask("subagent-3")
		return ok && task.IsTerminal()
	}) {
		t.Fatal("the task of session A never resumed to a terminal status")
	}
	other := requireTaskStatus(t, secondary, "subagent-3", tools.SubagentStatusNeedsContext)
	if len(other.Guidance) != 0 {
		t.Errorf("session B guidance = %v, want the colliding task left waiting", other.Guidance)
	}
}

type collidingClaimCoordinator struct {
	toolCoordinator
	colliding *tools.SubagentManager
}

func (c *collidingClaimCoordinator) claimSubagentResultForInjection(taskID string) bool {
	if _, ok := c.colliding.GetTask(taskID); ok {
		return c.colliding.ClaimResultForInjection(taskID)
	}
	return c.toolCoordinator.claimSubagentResultForInjection(taskID)
}

func TestContinueSubagentTask_ClaimsTheResultInTheValidatedManager(t *testing.T) {
	provider := newRequestRecordingProvider("STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted")
	al, msgBus := newDurableInboundTestLoop(t, provider)
	primary, secondary := newCollidingSubagentManagers(t, al)

	const (
		sessionA = "session-claim-a"
		sessionB = "session-claim-b"
		taskID   = "subagent-1"
	)
	seedScopedSubagentTaskForAgent(primary, taskID, sessionA, tools.SubagentStatusNeedsContext, al.getDefaultAgentID())
	seedScopedSubagentTaskForAgent(secondary, taskID, sessionB, tools.SubagentStatusCompleted, al.getDefaultAgentID())
	if !secondary.ClaimResultForInjection(taskID) {
		t.Fatal("the colliding task could not be pre-claimed")
	}

	al.toolCoordinator = &collidingClaimCoordinator{toolCoordinator: al.toolCoordinator, colliding: secondary}

	if _, err := al.toolCoordinator.continueSubagentTaskInSession(context.Background(), sessionA, taskID, "carry on"); err != nil {
		t.Fatalf("continueSubagentTaskInSession returned error: %v", err)
	}

	event := waitForOutboundEvent(t, msgBus, "subagent.result", 10*time.Second)
	if got := event.Metadata["resumed"]; got != "true" {
		t.Fatalf("subagent.result resumed = %q, want %q: a colliding manager must not decide the resume of the validated one", got, "true")
	}
	if event.ChatID != sessionA {
		t.Errorf("subagent.result ChatID = %q, want the parent %q", event.ChatID, sessionA)
	}

	resumed, ok := recvInbound(t, msgBus, 5*time.Second)
	if !ok {
		t.Fatal("the parent of the continued task received no resume inbound")
	}
	if resumed.SessionKey != sessionA {
		t.Errorf("resumed inbound SessionKey = %q, want the parent %q", resumed.SessionKey, sessionA)
	}
	if got := resumed.Metadata["task_id"]; got != taskID {
		t.Errorf("resumed inbound task_id = %q, want %q", got, taskID)
	}
}

func TestSpawnAsyncResult_ClaimsTheResultInTheSpawningManager(t *testing.T) {
	provider := newRequestRecordingProvider("STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted")
	al, msgBus := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("registry returned no default agent")
	}

	const (
		sessionKey = "session-spawn-claim"
		taskID     = "subagent-1"
	)
	primary := requireSubagentManagerForTest(t, al)
	secondary := tools.NewSubagentManager(nil, "test-model", t.TempDir(), nil, 10)
	seedScopedSubagentTaskForAgent(secondary, taskID, "session-spawn-claim-other", tools.SubagentStatusCompleted, agent.ID)
	if !secondary.ClaimResultForInjection(taskID) {
		t.Fatal("the colliding task could not be pre-claimed")
	}

	al.toolCoordinator = &collidingClaimCoordinator{
		toolCoordinator: newToolCoordinatorWithSubagents(al, map[string]*tools.SubagentManager{
			agent.ID:    primary,
			"secondary": secondary,
		}, nil, nil),
		colliding: secondary,
	}
	if _, err := newToolExecutor(al).Execute(toolExecOptions{
		ctx:        context.Background(),
		agent:      agent,
		registry:   agent.Tools,
		tc:         providers.ToolCall{ID: "call_spawn", Name: "spawn", Arguments: map[string]interface{}{"task": "do the work"}},
		channel:    "native",
		chatID:     "chat-1",
		sessionKey: sessionKey,
	}); err != nil {
		t.Fatalf("spawn execution returned error: %v", err)
	}

	event := waitForOutboundEvent(t, msgBus, "subagent.result", 10*time.Second)
	if got := event.Metadata["task_id"]; got != taskID {
		t.Fatalf("subagent.result task_id = %q, want %q", got, taskID)
	}
	if got := event.Metadata["resumed"]; got != "true" {
		t.Fatalf("subagent.result resumed = %q, want %q: the spawning manager owns the task of its own agent", got, "true")
	}

	resumed, ok := recvInbound(t, msgBus, 5*time.Second)
	if !ok {
		t.Fatal("the spawning session received no resume inbound")
	}
	if resumed.SessionKey != sessionKey {
		t.Errorf("resumed inbound SessionKey = %q, want %q", resumed.SessionKey, sessionKey)
	}
	if _, ok := primary.GetTask(taskID); !ok {
		t.Errorf("the spawned task %q is missing from the spawning manager", taskID)
	}
}
