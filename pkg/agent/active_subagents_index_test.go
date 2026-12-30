package agent

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/xilistudios/lele/pkg/channels"
	"github.com/xilistudios/lele/pkg/session"
	"github.com/xilistudios/lele/pkg/store"
	"github.com/xilistudios/lele/pkg/tools"
)

type activeSessionsCountingCoordinator struct {
	toolCoordinator
	subagentCalls int
}

func (c *activeSessionsCountingCoordinator) GetSubagents() map[string]*tools.SubagentManager {
	c.subagentCalls++
	return c.toolCoordinator.GetSubagents()
}

func activeSessionsTestStore(t *testing.T) *store.Store {
	t.Helper()

	st, err := store.Open(filepath.Join(t.TempDir(), "active-sessions.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func seedSubagentSessionRecord(t *testing.T, sessions *session.SessionManager, parentKey, taskID, status string) string {
	t.Helper()

	key := parentKey + ":" + taskID
	sessions.AddMessage(key, "user", "do the thing")
	sessions.AddMessage(key, "assistant", "done: "+taskID)
	if err := sessions.Save(key); err != nil {
		t.Fatalf("Save(%q): %v", key, err)
	}
	if status != "" {
		sessions.SetSubagentStatus(key, status)
	}
	return key
}

func requireSubagentByTaskID(t *testing.T, session channels.ActiveSessionInfo, taskID string) channels.SubagentTaskInfo {
	t.Helper()

	for _, task := range session.Subagents {
		if task.TaskID == taskID {
			return task
		}
	}
	t.Fatalf("subagent %q missing from %+v", taskID, session.Subagents)
	return channels.SubagentTaskInfo{}
}

func TestActiveSessions_SubagentStatusMembership(t *testing.T) {
	cases := []struct {
		name   string
		status string
		active bool
	}{
		{name: "running is active", status: tools.SubagentStatusRunning, active: true},
		{name: "pending is active", status: tools.SubagentStatusPending, active: true},
		{name: "needs_context is active", status: tools.SubagentStatusNeedsContext, active: true},
		{name: "completed is terminal", status: tools.SubagentStatusCompleted, active: false},
		{name: "failed is terminal", status: tools.SubagentStatusFailed, active: false},
		{name: "cancelled is terminal", status: tools.SubagentStatusCancelled, active: false},
		{name: "not_done is terminal", status: tools.SubagentStatusNotDone, active: false},
		{name: "unknown is not active", status: tools.SubagentStatusUnknown, active: false},
		{name: "empty status is not active", status: "", active: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			al, _ := newDurableInboundTestLoop(t, newRequestRecordingProvider("parent answer"))
			agent := al.registry.GetDefaultAgent()
			if agent == nil {
				t.Fatal("registry returned no default agent")
			}

			const sessionKey = "session-status-membership"
			agent.Sessions.AddMessage(sessionKey, "user", "spawn something")
			addSubagentTaskWithStatusForTest(t, al, "subagent-7", sessionKey, tc.status, nil)

			session, ok := activeSessionByKey(al.ActiveSessions(), sessionKey)
			if !tc.active {
				if ok {
					t.Fatalf("session with a %q subagent is listed as active: %+v", tc.status, session)
				}
				return
			}
			if !ok {
				t.Fatalf("session with a %q subagent is missing from ActiveSessions", tc.status)
			}
			if len(session.Subagents) != 1 {
				t.Fatalf("active subagents = %+v, want only subagent-7", session.Subagents)
			}
			if got := session.Subagents[0]; got.TaskID != "subagent-7" || got.Status != tc.status {
				t.Errorf("active subagent = %+v, want task subagent-7 with status %q", got, tc.status)
			}
		})
	}
}

func TestActiveSessions_PastSubagentStatusMembership(t *testing.T) {
	cases := []struct {
		name   string
		status string
		active bool
	}{
		{name: "running past record is active", status: tools.SubagentStatusRunning, active: true},
		{name: "pending past record is active", status: tools.SubagentStatusPending, active: true},
		{name: "needs_context past record is active", status: tools.SubagentStatusNeedsContext, active: true},
		{name: "completed past record is terminal", status: tools.SubagentStatusCompleted, active: false},
		{name: "failed past record is terminal", status: tools.SubagentStatusFailed, active: false},
		{name: "cancelled past record is terminal", status: tools.SubagentStatusCancelled, active: false},
		{name: "not_done past record is terminal", status: tools.SubagentStatusNotDone, active: false},
		{name: "empty status defaults to completed", status: "", active: false},
	}

	for _, tc := range cases {
		for _, cold := range []bool{false, true} {
			name := tc.name + " (resident)"
			if cold {
				name = tc.name + " (metadata only)"
			}
			t.Run(name, func(t *testing.T) {
				al, _ := newDurableInboundTestLoop(t, newRequestRecordingProvider("parent answer"))
				agent := al.registry.GetDefaultAgent()
				if agent == nil {
					t.Fatal("registry returned no default agent")
				}
				agent.Sessions.SetSessionRepo(activeSessionsTestStore(t).Sessions())

				const parentKey = "native:past-status-membership"
				agent.Sessions.AddMessage(parentKey, "user", "spawn something")
				key := seedSubagentSessionRecord(t, agent.Sessions, parentKey, "subagent-7", tc.status)
				if cold && !agent.Sessions.EvictSession(key) {
					t.Fatalf("EvictSession(%q) = false", key)
				}

				session, ok := activeSessionByKey(al.ActiveSessions(), parentKey)
				if !tc.active {
					if ok {
						t.Fatalf("session with a %q past subagent record is listed as active: %+v", tc.status, session)
					}
					return
				}
				if !ok {
					t.Fatalf("session with a %q past subagent record is missing from ActiveSessions", tc.status)
				}
				if len(session.Subagents) != 1 {
					t.Fatalf("active subagents = %+v, want only subagent-7", session.Subagents)
				}
				got := session.Subagents[0]
				if got.TaskID != "subagent-7" || got.SessionKey != key {
					t.Errorf("active subagent identity = %+v, want task subagent-7 of %q", got, key)
				}
				if got.Status != tc.status {
					t.Errorf("active subagent status = %q, want %q", got.Status, tc.status)
				}
			})
		}
	}
}

func TestActiveSessions_PastSubagentSessionRecordFields(t *testing.T) {
	al, _ := newDurableInboundTestLoop(t, newRequestRecordingProvider("parent answer"))
	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("registry returned no default agent")
	}
	agent.Sessions.SetSessionRepo(activeSessionsTestStore(t).Sessions())

	const pinnedParent = "native:past-fields"
	agent.Sessions.AddMessage(pinnedParent, "user", "spawn something")
	pinnedKey := pinnedParent + ":subagent-4"
	agent.Sessions.AddMessage(pinnedKey, "user", "do the thing")
	agent.Sessions.AddMessage(pinnedKey, "assistant", "first draft")
	agent.Sessions.AddMessage(pinnedKey, "assistant", "final answer")
	if err := agent.Sessions.SetName(pinnedKey, "Research helper"); err != nil {
		t.Fatalf("SetName: %v", err)
	}
	agent.Sessions.SetSubagentStatus(pinnedKey, tools.SubagentStatusNeedsContext)
	al.setSubagentSessionAgent(pinnedKey, "pinned-agent")

	const defaultParent = "native:past-default-agent"
	agent.Sessions.AddMessage(defaultParent, "user", "spawn something")
	defaultKey := seedSubagentSessionRecord(t, agent.Sessions, defaultParent, "subagent-6", tools.SubagentStatusPending)

	sessions := al.ActiveSessions()

	pinnedSession, ok := activeSessionByKey(sessions, pinnedParent)
	if !ok {
		t.Fatalf("the session with the pinned past subagent is missing from %+v", sessions)
	}
	pinned := requireSubagentByTaskID(t, pinnedSession, "subagent-4")
	if pinned.SessionKey != pinnedKey {
		t.Errorf("SessionKey = %q, want %q", pinned.SessionKey, pinnedKey)
	}
	if pinned.Label != "Research helper" {
		t.Errorf("Label = %q, want the session name %q", pinned.Label, "Research helper")
	}
	if pinned.AgentID != "pinned-agent" {
		t.Errorf("AgentID = %q, want the pinned executor %q", pinned.AgentID, "pinned-agent")
	}
	if pinned.Status != tools.SubagentStatusNeedsContext {
		t.Errorf("Status = %q, want %q", pinned.Status, tools.SubagentStatusNeedsContext)
	}
	if pinned.Summary != "final answer" {
		t.Errorf("Summary = %q, want the last assistant message %q", pinned.Summary, "final answer")
	}
	if pinned.Iterations != 2 {
		t.Errorf("Iterations = %d, want 2", pinned.Iterations)
	}
	if pinned.Created == 0 || pinned.Updated == 0 {
		t.Errorf("timestamps = %d/%d, want unix milliseconds", pinned.Created, pinned.Updated)
	}

	defaultSession, ok := activeSessionByKey(sessions, defaultParent)
	if !ok {
		t.Fatalf("the session with the unpinned past subagent is missing from %+v", sessions)
	}
	fallback := requireSubagentByTaskID(t, defaultSession, "subagent-6")
	if fallback.SessionKey != defaultKey {
		t.Errorf("SessionKey = %q, want %q", fallback.SessionKey, defaultKey)
	}
	if fallback.AgentID != agent.ID {
		t.Errorf("AgentID = %q, want the registry agent %q", fallback.AgentID, agent.ID)
	}
}

func TestActiveSessions_MatchesPerSessionSubagentLookup(t *testing.T) {
	al, _ := newDurableInboundTestLoop(t, newRequestRecordingProvider("parent answer"))
	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("registry returned no default agent")
	}
	agent.Sessions.SetSessionRepo(activeSessionsTestStore(t).Sessions())

	const (
		liveParent   = "native:index-live"
		terminalOnly = "native:index-terminal-only"
		idleParent   = "native:index-idle"
		coldActive   = "native:index-cold-active"
		coldTerminal = "native:index-cold-terminal"
		aliasParent  = "native:index-alias-parent"
		aliasedKey   = "native:index-alias"
	)

	for _, key := range []string{liveParent, terminalOnly, idleParent, coldActive, coldTerminal, aliasParent, aliasedKey} {
		agent.Sessions.AddMessage(key, "user", "spawn something")
	}

	addSubagentTaskWithStatusForTest(t, al, "subagent-1", liveParent, tools.SubagentStatusRunning, nil)
	addSubagentTaskWithStatusForTest(t, al, "subagent-2", liveParent, tools.SubagentStatusCompleted, nil)
	addSubagentTaskWithStatusForTest(t, al, "subagent-3", terminalOnly, tools.SubagentStatusFailed, nil)
	addSubagentTaskWithStatusForTest(t, al, "subagent-8", aliasedKey, tools.SubagentStatusPending, nil)

	seedSubagentSessionRecord(t, agent.Sessions, liveParent, "subagent-7", tools.SubagentStatusNeedsContext)
	seedSubagentSessionRecord(t, agent.Sessions, coldActive, "subagent-5", tools.SubagentStatusNeedsContext)
	seedSubagentSessionRecord(t, agent.Sessions, coldTerminal, "subagent-6", tools.SubagentStatusCompleted)
	for _, key := range []string{coldActive + ":subagent-5", coldTerminal + ":subagent-6"} {
		if !agent.Sessions.EvictSession(key) {
			t.Fatalf("EvictSession(%q) = false", key)
		}
	}

	al.sessionAliases.Store(aliasedKey, aliasParent)

	got := al.ActiveSessions()
	listed := make(map[string]channels.ActiveSessionInfo, len(got))
	for _, entry := range got {
		listed[entry.SessionKey] = entry
	}

	ap := al.providable
	for _, entry := range ap.ListAllSessions() {
		wantSubagents := activeSubagentTasks(ap.GetSessionSubagents(entry.Key))
		wantActive := ap.IsSessionProcessing(entry.Key) || len(wantSubagents) > 0
		info, ok := listed[entry.Key]
		if !wantActive {
			if ok {
				t.Errorf("session %q is listed in ActiveSessions without active subagents or a running turn: %+v", entry.Key, info)
			}
			continue
		}
		if !ok {
			t.Fatalf("session %q is active (%d subagents) but missing from ActiveSessions", entry.Key, len(wantSubagents))
		}
		if len(info.Subagents) != len(wantSubagents) {
			t.Fatalf("session %q active subagents = %+v, want %+v", entry.Key, info.Subagents, wantSubagents)
		}
		gotByTaskID := make(map[string]channels.SubagentTaskInfo, len(info.Subagents))
		for _, task := range info.Subagents {
			if _, duplicate := gotByTaskID[task.TaskID]; duplicate {
				t.Errorf("session %q reports subagent %q more than once", entry.Key, task.TaskID)
			}
			gotByTaskID[task.TaskID] = task
		}
		for _, want := range wantSubagents {
			gotTask, found := gotByTaskID[want.TaskID]
			if !found {
				t.Errorf("session %q is missing subagent %q", entry.Key, want.TaskID)
				continue
			}
			if gotTask != want {
				t.Errorf("session %q subagent %q = %+v, want %+v", entry.Key, want.TaskID, gotTask, want)
			}
		}
	}

	if info, ok := listed[idleParent]; ok {
		t.Errorf("the idle session is listed in ActiveSessions: %+v", info)
	}
	if info, ok := listed[terminalOnly]; ok {
		t.Errorf("the session whose subagents are all terminal is listed in ActiveSessions: %+v", info)
	}

	liveSession, ok := activeSessionByKey(got, liveParent)
	if !ok {
		t.Fatalf("the session with live and past subagents is missing from %+v", got)
	}
	if len(liveSession.Subagents) != 2 {
		t.Fatalf("active subagents for %q = %+v, want the live task and the needs_context past record", liveParent, liveSession.Subagents)
	}
	if liveSession.Subagents[0].TaskID != "subagent-1" || liveSession.Subagents[1].TaskID != "subagent-7" {
		t.Errorf("subagent order for %q = %q then %q, want the live task before the past session record",
			liveParent, liveSession.Subagents[0].TaskID, liveSession.Subagents[1].TaskID)
	}
}

func TestActiveSessions_ScansSubagentManagersOncePerRequest(t *testing.T) {
	al, _ := newDurableInboundTestLoop(t, newRequestRecordingProvider("parent answer"))
	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("registry returned no default agent")
	}

	const sessionCount = 25
	for i := 0; i < sessionCount; i++ {
		key := fmt.Sprintf("session-index-%02d", i)
		agent.Sessions.AddMessage(key, "user", "spawn something")
		addSubagentTaskWithStatusForTest(t, al, fmt.Sprintf("subagent-%d", i+1), key, tools.SubagentStatusRunning, nil)
	}

	counting := &activeSessionsCountingCoordinator{toolCoordinator: al.toolCoordinator}
	al.toolCoordinator = counting

	sessions := al.ActiveSessions()
	if len(sessions) != sessionCount {
		t.Fatalf("active sessions = %d, want %d", len(sessions), sessionCount)
	}
	if counting.subagentCalls != 1 {
		t.Errorf("the subagent managers were scanned %d times for %d sessions, want a single scan", counting.subagentCalls, sessionCount)
	}

	al.ActiveSessions()
	if counting.subagentCalls != 2 {
		t.Errorf("scan count after a second ActiveSessions request = %d, want 2", counting.subagentCalls)
	}
}

func TestActiveSessions_MetadataOnlySubagentRecordWithoutStore(t *testing.T) {
	al, _ := newDurableInboundTestLoop(t, newRequestRecordingProvider("parent answer"))
	agent := al.registry.GetDefaultAgent()
	if agent == nil {
		t.Fatal("registry returned no default agent")
	}
	agent.Sessions.SetSessionRepo(nil)

	const parentKey = "native:past-status-without-store"
	agent.Sessions.AddMessage(parentKey, "user", "spawn something")
	key := seedSubagentSessionRecord(t, agent.Sessions, parentKey, "subagent-4", tools.SubagentStatusNeedsContext)
	if !agent.Sessions.EvictSession(key) {
		t.Fatalf("EvictSession(%q) = false", key)
	}

	if info, ok := activeSessionByKey(al.ActiveSessions(), parentKey); ok {
		t.Errorf("a metadata-only subagent record without a session store is listed as active: %+v", info)
	}
	if got := activeSubagentTasks(al.providable.GetSessionSubagents(parentKey)); len(got) != 0 {
		t.Errorf("GetSessionSubagents = %+v, want none without a session store", got)
	}
}
