package tools

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/providers"
)

var subagentIDPattern = regexp.MustCompile(`subagent-[0-9]+`)

type blockingLoopProvider struct {
	entered atomic.Int32
}

func (p *blockingLoopProvider) Chat(ctx context.Context, _ []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	p.entered.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (p *blockingLoopProvider) GetDefaultModel() string { return "test-model" }

func waitProviderEntered(t *testing.T, p *blockingLoopProvider) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for p.entered.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("provider never entered Chat")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func newBlockingSubagentManager(t *testing.T) (*SubagentManager, *blockingLoopProvider) {
	t.Helper()
	p := &blockingLoopProvider{}
	sm := NewSubagentManager(p, "test-model", t.TempDir(), nil, 5)
	sm.SetRetentionPeriod(0)
	return sm, p
}

func TestStopRunningSubagentRecordsCancelled(t *testing.T) {
	sm, p := newBlockingSubagentManager(t)

	var mu sync.Mutex
	var reported []string
	sm.SetSessionStatusCallback(func(_ string, status string) {
		mu.Lock()
		defer mu.Unlock()
		reported = append(reported, status)
	})

	var delivered *ToolResult
	var cbMu sync.Mutex
	callback := func(_ context.Context, res *ToolResult) {
		cbMu.Lock()
		defer cbMu.Unlock()
		delivered = res
	}

	msg, err := sm.Spawn(context.Background(), "block forever", "cancel-me", "agent", "native", "chat-cancel", callback)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	id := subagentIDFromSpawnMessage(t, msg)
	waitProviderEntered(t, p)

	if !sm.StopTask(id) {
		t.Fatal("StopTask returned false for a running task")
	}

	waitForCallbackResult(t, &delivered, &cbMu)

	task := readTerminalTask(t, sm, id)

	if task.Status != SubagentStatusCancelled {
		t.Fatalf("status = %q (summary %q), want %q", task.Status, task.Summary, SubagentStatusCancelled)
	}
	if task.Summary != "Task cancelled during execution" {
		t.Errorf("summary = %q, want the cancellation summary", task.Summary)
	}
	assertNoStatus(t, reported, SubagentStatusFailed, &mu)

	cbMu.Lock()
	defer cbMu.Unlock()
	if !strings.Contains(delivered.ForLLM, "Status: "+SubagentStatusCancelled) {
		t.Errorf("callback result does not report cancellation: %q", delivered.ForLLM)
	}
}

func TestTimedOutSubagentRecordsTimeoutOutcome(t *testing.T) {
	sm, p := newBlockingSubagentManager(t)
	sm.SetTimeout(150 * time.Millisecond)

	var mu sync.Mutex
	var reported []string
	sm.SetSessionStatusCallback(func(_ string, status string) {
		mu.Lock()
		defer mu.Unlock()
		reported = append(reported, status)
	})

	msg, err := sm.Spawn(context.Background(), "block forever", "timeout-me", "agent", "native", "chat-timeout", nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	id := subagentIDFromSpawnMessage(t, msg)
	waitProviderEntered(t, p)

	task := waitForTerminalTask(t, sm, id)

	if task.Status == SubagentStatusCancelled {
		t.Fatalf("timed out task recorded as cancelled: %q", task.Status)
	}
	if task.Status != SubagentStatusFailed {
		t.Fatalf("status = %q, want %q", task.Status, SubagentStatusFailed)
	}
	if task.Summary != "Subagent timed out" {
		t.Errorf("summary = %q, want %q", task.Summary, "Subagent timed out")
	}
	if !strings.Contains(task.Result, "time limit") {
		t.Errorf("result does not mention the time limit: %q", task.Result)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(reported) == 0 || reported[len(reported)-1] != SubagentStatusFailed {
		t.Errorf("reported statuses = %v, want the final one to be %q", reported, SubagentStatusFailed)
	}
}

func subagentIDFromSpawnMessage(t *testing.T, msg string) string {
	t.Helper()
	for _, field := range strings.Fields(msg) {
		if parsed := subagentIDPattern.FindString(field); parsed != "" {
			return parsed
		}
	}
	t.Fatalf("no task ID in spawn message %q", msg)
	return ""
}

func waitForCallbackResult(t *testing.T, delivered **ToolResult, mu *sync.Mutex) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		mu.Lock()
		got := *delivered
		mu.Unlock()
		if got != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("parent callback never received a result")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readTerminalTask(t *testing.T, sm *SubagentManager, id string) *SubagentTask {
	t.Helper()
	task, ok := sm.GetTask(id)
	if !ok || task == nil {
		t.Fatalf("task %s vanished", id)
	}
	return task
}

func waitForTerminalTask(t *testing.T, sm *SubagentManager, id string) *SubagentTask {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		task, ok := sm.GetTask(id)
		if ok && task != nil && isSubagentTerminal(task.Status) {
			return task
		}
		if time.Now().After(deadline) {
			status := ""
			if ok && task != nil {
				status = task.Status
			}
			t.Fatalf("task %s did not reach a terminal status (last %q)", id, status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func assertNoStatus(t *testing.T, statuses []string, unwanted string, mu *sync.Mutex) {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	for _, status := range statuses {
		if status == unwanted {
			t.Fatalf("reported statuses %v contain %q", statuses, unwanted)
		}
	}
}
