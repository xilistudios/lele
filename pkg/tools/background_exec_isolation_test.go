package tools

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func registerIdleProcess(mgr *BackgroundProcessManager, command, owner string) *BackgroundProcess {
	var stdout, stderr threadSafeBuffer
	return mgr.Register(exec.Command("sleep", "30"), command, "/tmp", &stdout, &stderr, func() {}, owner)
}

func TestBackgroundProcessManager_ServesEveryProcess(t *testing.T) {
	mgr := NewBackgroundProcessManager()

	owned := registerIdleProcess(mgr, "sleep 30", "telegram:chat-1")
	ownedSub := registerIdleProcess(mgr, "sleep 30", "telegram:chat-1:subagent-1")
	foreign := registerIdleProcess(mgr, "sleep 30", "telegram:chat-2")
	unowned := registerIdleProcess(mgr, "sleep 30", "")

	all := []*BackgroundProcess{owned, ownedSub, foreign, unowned}

	listed := processIDs(mgr.List())
	running := processIDs(mgr.ListRunning())
	for _, p := range all {
		if !containsID(listed, p.ID) {
			t.Errorf("List() missing %s, got %v", p.ID, listed)
		}
		if !containsID(running, p.ID) {
			t.Errorf("ListRunning() missing %s, got %v", p.ID, running)
		}
		if _, ok := mgr.Get(p.ID); !ok {
			t.Errorf("Get(%s) = false, want the process of the runtime", p.ID)
		}
	}

	if _, ok := mgr.Get("bg-999"); ok {
		t.Error("Get() must still report a missing process")
	}
}

func TestBackgroundExecTools_CrossSessionParity(t *testing.T) {
	mgr := NewBackgroundProcessManager()

	var stdout, stderr threadSafeBuffer
	stdout.Write([]byte("shared output"))
	proc := mgr.Register(exec.Command("sleep", "30"), "sleep 30", "/tmp", &stdout, &stderr, func() {}, "telegram:chat-1")

	ownerCtx := WithAgentToolContext(context.Background(), "main", "telegram:chat-1")
	otherCtx := WithAgentToolContext(context.Background(), "main", "telegram:chat-2")
	keylessCtx := context.Background()

	listTool := NewListBackgroundExecsTool(mgr)
	getTool := NewGetBackgroundExecOutputTool(mgr)
	stopTool := NewStopBackgroundExecTool(mgr)

	for name, ctx := range map[string]context.Context{"other_session": otherCtx, "keyless": keylessCtx, "owner": ownerCtx} {
		res := listTool.Execute(ctx, map[string]interface{}{"include_completed": true})
		if res.IsError || !strings.Contains(res.ForLLM, proc.ID) {
			t.Errorf("%s list = error=%v: %s, want the running process %s", name, res.IsError, res.ForLLM, proc.ID)
		}

		res = getTool.Execute(ctx, map[string]interface{}{"id": proc.ID})
		if res.IsError || !strings.Contains(res.ForLLM, "shared output") {
			t.Errorf("%s get = error=%v: %s, want the process output", name, res.IsError, res.ForLLM)
		}
	}

	if res := getTool.Execute(otherCtx, map[string]interface{}{"id": "bg-999"}); !res.IsError || !strings.Contains(res.ForLLM, "not found") {
		t.Errorf("get of a missing process = error=%v: %s, want not found", res.IsError, res.ForLLM)
	}

	if res := stopTool.Execute(otherCtx, map[string]interface{}{"id": proc.ID}); res.IsError {
		t.Fatalf("stop from another session failed: %s", res.ForLLM)
	}
	if p, _ := mgr.Get(proc.ID); p.Status != BgExecStatusStopped {
		t.Errorf("stop from another session left status = %s, want %s", p.Status, BgExecStatusStopped)
	}

	if res := stopTool.Execute(ownerCtx, map[string]interface{}{"id": proc.ID}); !res.IsError || !strings.Contains(res.ForLLM, "not running") {
		t.Errorf("stop of a stopped process = error=%v: %s, want not running", res.IsError, res.ForLLM)
	}
}

func TestStopForSessionStopsOnlyItsOwnProcesses(t *testing.T) {
	mgr := NewBackgroundProcessManager()

	owned := registerIdleProcess(mgr, "sleep 30", "telegram:chat-1")
	ownedSub := registerIdleProcess(mgr, "sleep 30", "telegram:chat-1:subagent-1")
	foreign := registerIdleProcess(mgr, "sleep 30", "telegram:chat-2")
	unowned := registerIdleProcess(mgr, "sleep 30", "")

	if n := mgr.StopForSession("telegram:chat-1"); n != 2 {
		t.Fatalf("StopForSession() = %d, want 2 (the session and its subagent)", n)
	}

	for _, p := range []*BackgroundProcess{owned, ownedSub} {
		if p.Status != BgExecStatusStopped {
			t.Errorf("%s status = %s, want %s", p.ID, p.Status, BgExecStatusStopped)
		}
	}
	for _, p := range []*BackgroundProcess{foreign, unowned} {
		if p.Status != BgExecStatusRunning {
			t.Errorf("%s status = %s, want %s: stopping one session must not stop another session's process", p.ID, p.Status, BgExecStatusRunning)
		}
	}
}

func processIDs(procs []*BackgroundProcess) []string {
	ids := make([]string, 0, len(procs))
	for _, p := range procs {
		ids = append(ids, p.ID)
	}
	return ids
}

func containsID(ids []string, id string) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}
