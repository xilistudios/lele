package tools

import (
	"context"
	"strings"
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

const (
	scopedSessionA = "agent:main:telegram:direct:chat-A"
	scopedSessionB = "agent:main:telegram:direct:chat-B"
)

func addWithSessionKey(t *testing.T, ctx context.Context, sessionKey string) (*cron.CronService, *ToolResult) {
	t.Helper()
	tool, svc := newScopedCronTool(t)
	res := tool.Execute(ctx, map[string]interface{}{
		"action":      "add",
		"message":     "summarize this conversation",
		"at_seconds":  float64(600),
		"session_key": sessionKey,
	})
	return svc, res
}

func TestCronToolAddRejectsForeignSessionKey(t *testing.T) {
	t.Run("another session's key is rejected and nothing is stored", func(t *testing.T) {
		svc, res := addWithSessionKey(t, callerCtx("telegram", "chat-A", scopedSessionA), scopedSessionB)
		if !res.IsError {
			t.Fatalf("add with another session's key succeeded: %s", res.ForLLM)
		}
		if !strings.Contains(res.ForLLM, "session_key") {
			t.Errorf("error = %q, want it to name the rejected argument", res.ForLLM)
		}
		if jobs := svc.ListJobs(true); len(jobs) != 0 {
			t.Fatalf("jobs = %d, want nothing stored for a rejected session_key", len(jobs))
		}
	})

	t.Run("the caller's own key is accepted", func(t *testing.T) {
		svc, res := addWithSessionKey(t, callerCtx("telegram", "chat-A", scopedSessionA), scopedSessionA)
		if res.IsError {
			t.Fatalf("add with the caller's own key failed: %s", res.ForLLM)
		}
		job := jobByMessage(t, svc, "summarize this conversation")
		if job.Payload.SessionKey != scopedSessionA {
			t.Errorf("Payload.SessionKey = %q, want %q", job.Payload.SessionKey, scopedSessionA)
		}
		if job.Scope != "session" {
			t.Errorf("Scope = %q, want %q", job.Scope, "session")
		}
	})

	t.Run("a subagent key of the caller's session is accepted", func(t *testing.T) {
		child := scopedSessionA + ":subagent-1"
		svc, res := addWithSessionKey(t, callerCtx("telegram", "chat-A", scopedSessionA), child)
		if res.IsError {
			t.Fatalf("add with a subagent key of the caller failed: %s", res.ForLLM)
		}
		job := jobByMessage(t, svc, "summarize this conversation")
		if job.Payload.SessionKey != child {
			t.Errorf("Payload.SessionKey = %q, want %q", job.Payload.SessionKey, child)
		}
	})

	t.Run("an explicit key without a session context fails closed", func(t *testing.T) {
		svc, res := addWithSessionKey(t, callerCtx("telegram", "chat-A", ""), scopedSessionA)
		if !res.IsError {
			t.Fatalf("add with a session key and no session context succeeded: %s", res.ForLLM)
		}
		if jobs := svc.ListJobs(true); len(jobs) != 0 {
			t.Fatalf("jobs = %d, want nothing stored without a session context", len(jobs))
		}
	})
}
