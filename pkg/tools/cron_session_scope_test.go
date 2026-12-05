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
func TestCronToolShowsOriginlessGlobalJobsToEverySession(t *testing.T) {
	tool, svc := newScopedCronTool(t)

	job, err := svc.AddJobWithOptions("cli reminder", cron.CronSchedule{Kind: "every", EveryMS: int64Ptr(3600_000)}, "cli task", false, "", "", "global", "")
	if err != nil {
		t.Fatalf("AddJobWithOptions: %v", err)
	}

	for _, caller := range []struct {
		name string
		ctx  context.Context
	}{
		{"telegram", callerCtx("telegram", "chat-A", "telegram:chat-A")},
		{"discord", callerCtx("discord", "chat-B", "discord:chat-B")},
	} {
		res := tool.Execute(caller.ctx, map[string]interface{}{"action": "list"})
		if res.IsError {
			t.Fatalf("%s list: %s", caller.name, res.ForLLM)
		}
		if !strings.Contains(res.ForLLM, "cli reminder") {
			t.Errorf("%s list = %q, want a global job without an origin", caller.name, res.ForLLM)
		}
	}

	discord := callerCtx("discord", "chat-B", "discord:chat-B")
	if res := tool.Execute(discord, map[string]interface{}{"action": "remove", "job_id": job.ID}); res.IsError {
		t.Fatalf("remove of an originless global job failed: %s", res.ForLLM)
	}
	if svc.GetJob(job.ID) != nil {
		t.Error("the originless global job was not removed")
	}
}

func TestCronToolShowsGlobalJobToMainScopedSession(t *testing.T) {
	tool, svc := newScopedCronTool(t)

	job, err := svc.AddJobWithOptions("reminder of chat-A", cron.CronSchedule{Kind: "every", EveryMS: int64Ptr(3600_000)}, "global task of chat-A", false, "telegram", "chat-A", "global", "")
	if err != nil {
		t.Fatalf("AddJobWithOptions: %v", err)
	}

	mainScoped := callerCtx("telegram", "chat-A", "agent:main:main")
	res := tool.Execute(mainScoped, map[string]interface{}{"action": "list"})
	if res.IsError {
		t.Fatalf("list: %s", res.ForLLM)
	}
	if !strings.Contains(res.ForLLM, "reminder of chat-A") {
		t.Errorf("list from a dm_scope=main session = %q, want the global job of the caller's chat", res.ForLLM)
	}
	if res := tool.Execute(mainScoped, map[string]interface{}{"action": "remove", "job_id": job.ID}); res.IsError {
		t.Fatalf("remove from a dm_scope=main session failed: %s", res.ForLLM)
	}
	if svc.GetJob(job.ID) != nil {
		t.Error("a dm_scope=main session could not remove the global job of its own chat")
	}

	if _, err := svc.AddJobWithOptions("reminder of chat-B", cron.CronSchedule{Kind: "every", EveryMS: int64Ptr(3600_000)}, "global task of chat-B", false, "telegram", "chat-B", "global", ""); err != nil {
		t.Fatalf("AddJobWithOptions: %v", err)
	}
	res = tool.Execute(mainScoped, map[string]interface{}{"action": "list"})
	if res.IsError {
		t.Fatalf("list: %s", res.ForLLM)
	}
	if strings.Contains(res.ForLLM, "reminder of chat-B") {
		t.Errorf("list = %q, must not expose the global job of another chat under dm_scope=main", res.ForLLM)
	}
}

func TestCronToolSessionJobVisibilityFollowsTheSessionHierarchy(t *testing.T) {
	tool, svc := newScopedCronTool(t)

	parent := callerCtx("telegram", "chat-A", "telegram:chat-A")
	childA := callerCtx("telegram", "chat-A", "telegram:chat-A:subagent-1")
	childB := callerCtx("telegram", "chat-A", "telegram:chat-A:subagent-2")

	addJobFromCaller(t, tool, parent, "task of the parent")
	addJobFromCaller(t, tool, childA, "task of subagent 1")
	addJobFromCaller(t, tool, childB, "task of subagent 2")

	listFor := func(ctx context.Context) string {
		t.Helper()
		res := tool.Execute(ctx, map[string]interface{}{"action": "list"})
		if res.IsError {
			t.Fatalf("list: %s", res.ForLLM)
		}
		return res.ForLLM
	}

	if got := listFor(parent); !strings.Contains(got, "task of the parent") ||
		!strings.Contains(got, "task of subagent 1") || !strings.Contains(got, "task of subagent 2") {
		t.Errorf("parent list = %q, want the parent's own jobs and its subagents'", got)
	}

	got := listFor(childA)
	if !strings.Contains(got, "task of the parent") {
		t.Errorf("child list = %q, want the parent's job", got)
	}
	if !strings.Contains(got, "task of subagent 1") {
		t.Errorf("child list = %q, want its own job", got)
	}
	if strings.Contains(got, "task of subagent 2") {
		t.Errorf("child list = %q, must not expose a sibling's job", got)
	}

	siblingJob := jobByMessage(t, svc, "task of subagent 2")
	if res := tool.Execute(childA, map[string]interface{}{"action": "remove", "job_id": siblingJob.ID}); !res.IsError {
		t.Errorf("remove of a sibling's job succeeded: %s", res.ForLLM)
	}
	if svc.GetJob(siblingJob.ID) == nil {
		t.Fatal("a sibling removed the job")
	}

	parentJob := jobByMessage(t, svc, "task of the parent")
	if res := tool.Execute(childA, map[string]interface{}{"action": "disable", "job_id": parentJob.ID}); res.IsError {
		t.Errorf("disable of the parent's job failed: %s", res.ForLLM)
	}
	if got := svc.GetJob(parentJob.ID); got == nil || got.Enabled {
		t.Error("a subagent could not disable its parent's job")
	}
}
