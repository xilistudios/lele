package tools

import (
	"context"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/cron"
)

func newScopedCronTool(t *testing.T) (*CronTool, *cron.CronService) {
	t.Helper()
	svc := cron.NewCronService(t.TempDir()+"/jobs.json", nil)
	return NewCronTool(svc, nil, nil, t.TempDir(), false, time.Second, nil), svc
}

func callerCtx(channel, chatID, sessionKey string) context.Context {
	return WithToolContext(WithAgentToolContext(context.Background(), "main", sessionKey), channel, chatID)
}

func addJobFromCaller(t *testing.T, tool *CronTool, ctx context.Context, message string) *ToolResult {
	t.Helper()
	res := tool.Execute(ctx, map[string]interface{}{
		"action":     "add",
		"message":    message,
		"at_seconds": float64(600),
	})
	if res.IsError {
		t.Fatalf("add %q: %s", message, res.ForLLM)
	}
	return res
}

func jobByMessage(t *testing.T, svc *cron.CronService, message string) cron.CronJob {
	t.Helper()
	for _, job := range svc.ListJobs(true) {
		if job.Payload.Message == message {
			return job
		}
	}
	t.Fatalf("job with message %q not found (jobs: %d)", message, len(svc.ListJobs(true)))
	return cron.CronJob{}
}

func TestCronToolAddBindsJobToCallSession(t *testing.T) {
	tool, svc := newScopedCronTool(t)

	tool.SetSessionContext("telegram", "chat-A", "telegram:chat-A")
	tool.SetSessionContext("telegram", "chat-B", "telegram:chat-B")

	addJobFromCaller(t, tool, callerCtx("telegram", "chat-A", "telegram:chat-A"), "reminder for A")

	job := jobByMessage(t, svc, "reminder for A")
	if job.Payload.SessionKey != "telegram:chat-A" {
		t.Errorf("Payload.SessionKey = %q, want the calling session %q", job.Payload.SessionKey, "telegram:chat-A")
	}
	if job.Payload.To != "chat-A" {
		t.Errorf("Payload.To = %q, want the calling chat %q", job.Payload.To, "chat-A")
	}
}

func TestCronToolAddUsesCallContextWithoutSharedState(t *testing.T) {
	tool, svc := newScopedCronTool(t)

	addJobFromCaller(t, tool, callerCtx("telegram", "chat-A", "telegram:chat-A"), "context only")

	job := jobByMessage(t, svc, "context only")
	if job.Payload.SessionKey != "telegram:chat-A" {
		t.Errorf("Payload.SessionKey = %q, want %q taken from the call context", job.Payload.SessionKey, "telegram:chat-A")
	}
	if job.Scope != "session" {
		t.Errorf("Scope = %q, want %q", job.Scope, "session")
	}
}
