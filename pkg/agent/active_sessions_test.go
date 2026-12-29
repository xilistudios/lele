package agent

import (
	"context"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/channels"
	"github.com/xilistudios/lele/pkg/tools"
)

func requireSubagentManagerForTest(t *testing.T, al *AgentLoop) *tools.SubagentManager {
	t.Helper()

	sm := al.GetSubagents()[al.getDefaultAgentID()]
	if sm == nil {
		t.Fatal("the default agent has no subagent manager")
	}
	return sm
}

func addSubagentTaskWithStatusForTest(t *testing.T, al *AgentLoop, taskID, sessionKey, status string, cancel context.CancelFunc) *tools.SubagentManager {
	t.Helper()

	sm := requireSubagentManagerForTest(t, al)
	now := time.Now().UnixMilli()
	sm.AddTaskForTest(&tools.SubagentTask{
		ID:                taskID,
		Task:              "test subagent task",
		Label:             "label " + taskID,
		AgentID:           al.getDefaultAgentID(),
		Status:            status,
		Summary:           "waiting",
		SpawnerSessionKey: sessionKey,
		OriginSessionKey:  sessionKey,
		Created:           now,
		Updated:           now,
	}, cancel)
	return sm
}

func activeSessionByKey(sessions []channels.ActiveSessionInfo, key string) (channels.ActiveSessionInfo, bool) {
	for _, session := range sessions {
		if session.SessionKey == key {
			return session, true
		}
	}
	return channels.ActiveSessionInfo{}, false
}

func TestActiveSessions_IncludesProcessingAndLiveSubagents(t *testing.T) {
	provider := newRequestRecordingProvider("parent answer")
	provider.blockFirst = make(chan struct{})
	al, msgBus := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("registry returned no default agent")
	}

	const (
		processingKey = "session-active-processing"
		subagentKey   = "session-active-subagents"
		idleKey       = "session-active-idle"
	)

	agent.Sessions.AddMessage(processingKey, "user", "do the work")
	if err := agent.Sessions.SetName(processingKey, "Busy Chat"); err != nil {
		t.Fatalf("SetName: %v", err)
	}

	agent.Sessions.AddMessage(subagentKey, "user", "spawn something")
	addSubagentTaskWithStatusForTest(t, al, "subagent-1", subagentKey, tools.SubagentStatusRunning, nil)
	addSubagentTaskWithStatusForTest(t, al, "subagent-2", subagentKey, tools.SubagentStatusCompleted, nil)

	agent.Sessions.AddMessage(idleKey, "user", "nothing happens here")

	cancel := startResumeLoop(t, al)
	defer cancel()

	publishUserTurn(t, msgBus, processingKey)
	select {
	case <-provider.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the initial turn never entered the provider")
	}
	defer close(provider.blockFirst)

	sessions := al.ActiveSessions()

	processing, ok := activeSessionByKey(sessions, processingKey)
	if !ok {
		t.Fatalf("the processing session is missing from %+v", sessions)
	}
	if !processing.Processing {
		t.Error("the processing session reports Processing = false")
	}
	if processing.Name != "Busy Chat" {
		t.Errorf("Name = %q, want %q", processing.Name, "Busy Chat")
	}
	if processing.AgentID != agent.ID {
		t.Errorf("AgentID = %q, want %q", processing.AgentID, agent.ID)
	}
	if processing.Model == "" {
		t.Error("Model is empty; the session model must be reported")
	}
	if processing.Updated.IsZero() {
		t.Error("Updated is zero; the session timestamp must be reported")
	}
	if len(processing.Subagents) != 0 {
		t.Errorf("the processing session reports %d subagents, want 0", len(processing.Subagents))
	}

	subagentSession, ok := activeSessionByKey(sessions, subagentKey)
	if !ok {
		t.Fatalf("the idle session with a live subagent is missing from %+v", sessions)
	}
	if subagentSession.Processing {
		t.Error("the idle session reports Processing = true")
	}
	if len(subagentSession.Subagents) != 1 {
		t.Fatalf("active subagents = %d, want 1 (only active statuses): %+v", len(subagentSession.Subagents), subagentSession.Subagents)
	}
	if subagentSession.Subagents[0].TaskID != "subagent-1" {
		t.Errorf("active subagent = %q, want %q", subagentSession.Subagents[0].TaskID, "subagent-1")
	}
	if subagentSession.Subagents[0].Status != tools.SubagentStatusRunning {
		t.Errorf("active subagent status = %q, want %q", subagentSession.Subagents[0].Status, tools.SubagentStatusRunning)
	}

	if _, ok := activeSessionByKey(sessions, idleKey); ok {
		t.Errorf("the fully idle session is listed in %+v", sessions)
	}

	for i := 1; i < len(sessions); i++ {
		if sessions[i-1].Updated.Before(sessions[i].Updated) {
			t.Errorf("sessions are not sorted by Updated descending: %v before %v", sessions[i-1].Updated, sessions[i].Updated)
		}
	}
}

func TestActiveSessions_NeedsContextSubagentCountsAsActive(t *testing.T) {
	provider := newRequestRecordingProvider("parent answer")
	al, _ := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("registry returned no default agent")
	}

	const sessionKey = "session-active-needs-context"
	agent.Sessions.AddMessage(sessionKey, "user", "spawn something")
	addSubagentTaskWithStatusForTest(t, al, "subagent-7", sessionKey, tools.SubagentStatusNeedsContext, nil)

	sessions := al.ActiveSessions()
	session, ok := activeSessionByKey(sessions, sessionKey)
	if !ok {
		t.Fatalf("the session with a needs_context subagent is missing from %+v", sessions)
	}
	if len(session.Subagents) != 1 || session.Subagents[0].TaskID != "subagent-7" {
		t.Errorf("active subagents = %+v, want subagent-7", session.Subagents)
	}
}

func TestActiveSessions_EmptyLoopReturnsNothing(t *testing.T) {
	if sessions := (&AgentLoop{}).ActiveSessions(); len(sessions) != 0 {
		t.Errorf("ActiveSessions on an unwired loop = %+v, want no sessions", sessions)
	}
}
