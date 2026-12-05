package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/xilistudios/lele/pkg/cron"
)

func TestCronToolListShowsOnlyCallerSessions(t *testing.T) {
	tool, svc := newScopedCronTool(t)

	addJobFromCaller(t, tool, callerCtx("telegram", "chat-A", "telegram:chat-A"), "task of A")
	addJobFromCaller(t, tool, callerCtx("telegram", "chat-B", "telegram:chat-B"), "task of B")

	res := tool.Execute(callerCtx("telegram", "chat-A", "telegram:chat-A"), map[string]interface{}{"action": "list"})
	if res.IsError {
		t.Fatalf("list: %s", res.ForLLM)
	}
	if !strings.Contains(res.ForLLM, "task of A") {
		t.Errorf("list = %q, want the caller's own job", res.ForLLM)
	}
	if strings.Contains(res.ForLLM, "task of B") {
		t.Errorf("list = %q, must not expose another session's job", res.ForLLM)
	}
	if len(svc.ListJobs(true)) != 2 {
		t.Fatalf("service jobs = %d, want 2 (the filter must live in the tool)", len(svc.ListJobs(true)))
	}
}

func TestCronToolListIncludesGlobalJobsOfTheCallerChat(t *testing.T) {
	tool, svc := newScopedCronTool(t)

	addJobFromCaller(t, tool, callerCtx("telegram", "chat-A", "telegram:chat-A"), "task of A")
	if _, err := svc.AddJobWithOptions("global-of-A", cron.CronSchedule{Kind: "every", EveryMS: int64Ptr(3600_000)}, "global task of A", false, "telegram", "chat-A", "global", ""); err != nil {
		t.Fatalf("AddJobWithOptions: %v", err)
	}
	if _, err := svc.AddJobWithOptions("global-of-B", cron.CronSchedule{Kind: "every", EveryMS: int64Ptr(3600_000)}, "global task of B", false, "telegram", "chat-B", "global", ""); err != nil {
		t.Fatalf("AddJobWithOptions: %v", err)
	}

	res := tool.Execute(callerCtx("telegram", "chat-A", "telegram:chat-A"), map[string]interface{}{"action": "list"})
	if res.IsError {
		t.Fatalf("list: %s", res.ForLLM)
	}
	if !strings.Contains(res.ForLLM, "global-of-A") {
		t.Errorf("list = %q, want the global job created in the caller's chat", res.ForLLM)
	}
	if strings.Contains(res.ForLLM, "global-of-B") {
		t.Errorf("list = %q, must not expose a global job created in another chat", res.ForLLM)
	}
}

func TestCronToolRejectsMutationsOfOtherSessionsJobs(t *testing.T) {
	tool, svc := newScopedCronTool(t)

	addJobFromCaller(t, tool, callerCtx("telegram", "chat-A", "telegram:chat-A"), "task of A")
	addJobFromCaller(t, tool, callerCtx("telegram", "chat-B", "telegram:chat-B"), "task of B")
	victim := jobByMessage(t, svc, "task of A")
	own := jobByMessage(t, svc, "task of B")
	callerB := callerCtx("telegram", "chat-B", "telegram:chat-B")

	for _, action := range []string{"remove", "disable"} {
		res := tool.Execute(callerB, map[string]interface{}{"action": action, "job_id": victim.ID})
		if !res.IsError {
			t.Errorf("%s of another session's job succeeded: %s", action, res.ForLLM)
		}
	}

	still := svc.GetJob(victim.ID)
	if still == nil {
		t.Fatal("another session removed the job")
	}
	if !still.Enabled {
		t.Error("another session disabled the job")
	}

	res := tool.Execute(callerB, map[string]interface{}{"action": "disable", "job_id": own.ID})
	if res.IsError {
		t.Fatalf("disable of the caller's own job failed: %s", res.ForLLM)
	}
	if got := svc.GetJob(own.ID); got == nil || got.Enabled {
		t.Error("the caller's own job was not disabled")
	}

	res = tool.Execute(callerB, map[string]interface{}{"action": "remove", "job_id": own.ID})
	if res.IsError {
		t.Fatalf("remove of the caller's own job failed: %s", res.ForLLM)
	}
	if svc.GetJob(own.ID) != nil {
		t.Error("the caller's own job was not removed")
	}
}

func TestCronToolRejectsClaimingAnotherSessionsJob(t *testing.T) {
	tool, svc := newScopedCronTool(t)

	addJobFromCaller(t, tool, callerCtx("telegram", "chat-B", "telegram:chat-B"), "task of B")
	victim := jobByMessage(t, svc, "task of B")

	res := tool.Execute(callerCtx("telegram", "chat-A", "telegram:chat-A"), map[string]interface{}{"action": "enable", "job_id": victim.ID})
	if !res.IsError {
		t.Errorf("enable of another session's job succeeded: %s", res.ForLLM)
	}
}

func TestCronToolListWithoutSessionContextShowsEveryJob(t *testing.T) {
	tool, svc := newScopedCronTool(t)

	addJobFromCaller(t, tool, callerCtx("telegram", "chat-A", "telegram:chat-A"), "task of A")
	addJobFromCaller(t, tool, callerCtx("telegram", "chat-B", "telegram:chat-B"), "task of B")

	res := tool.Execute(context.Background(), map[string]interface{}{"action": "list"})
	if res.IsError {
		t.Fatalf("list: %s", res.ForLLM)
	}
	if !strings.Contains(res.ForLLM, "task of A") || !strings.Contains(res.ForLLM, "task of B") {
		t.Errorf("list without a session context = %q, want every job", res.ForLLM)
	}
	if len(svc.ListJobs(true)) != 2 {
		t.Errorf("service jobs = %d, want 2", len(svc.ListJobs(true)))
	}
}

func int64Ptr(v int64) *int64 {
	return &v
}
func TestCronToolGlobalJobOwnershipRequiresTheCallingChannel(t *testing.T) {
	tool, svc := newScopedCronTool(t)

	job, err := svc.AddJobWithOptions("reminder of telegram 42", cron.CronSchedule{Kind: "every", EveryMS: int64Ptr(3600_000)}, "telegram task", false, "telegram", "42", "global", "")
	if err != nil {
		t.Fatalf("AddJobWithOptions: %v", err)
	}

	discord := callerCtx("discord", "42", "discord:42")
	res := tool.Execute(discord, map[string]interface{}{"action": "list"})
	if res.IsError {
		t.Fatalf("list: %s", res.ForLLM)
	}
	if strings.Contains(res.ForLLM, "reminder of telegram 42") {
		t.Errorf("list on discord = %q, must not expose a global job of telegram chat 42", res.ForLLM)
	}

	res = tool.Execute(discord, map[string]interface{}{"action": "remove", "job_id": job.ID})
	if !res.IsError {
		t.Errorf("remove from another channel with the same chat id succeeded: %s", res.ForLLM)
	}
	if svc.GetJob(job.ID) == nil {
		t.Fatal("a caller on another channel removed the job")
	}

	telegram := callerCtx("telegram", "42", "telegram:42")
	res = tool.Execute(telegram, map[string]interface{}{"action": "list"})
	if res.IsError {
		t.Fatalf("list: %s", res.ForLLM)
	}
	if !strings.Contains(res.ForLLM, "reminder of telegram 42") {
		t.Errorf("list on telegram = %q, want the job created in telegram chat 42", res.ForLLM)
	}

	res = tool.Execute(telegram, map[string]interface{}{"action": "remove", "job_id": job.ID})
	if res.IsError {
		t.Fatalf("remove from the owning channel failed: %s", res.ForLLM)
	}
	if svc.GetJob(job.ID) != nil {
		t.Error("the owning channel could not remove its own global job")
	}
}
