package tools

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestContinueTask_ClosesSupersededDoneChannel(t *testing.T) {
	provider := newContinuationProvider()
	recorder := newBlockingSaveRecorder()
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)
	sm.RegisterTool(mockTool{})
	sm.SetSessionRecorder(recorder)

	t.Cleanup(func() {
		recorder.unblock()
		provider.release()
	})

	callbacks := &callbackRecorder{}
	spawned, err := sm.SpawnWithOptions(context.Background(), "do the thing", "label", "main", "native", "chat-1", callbacks.fn, SpawnOptions{})
	if err != nil {
		t.Fatalf("SpawnWithOptions: %v", err)
	}
	taskID := spawnTaskID(t, spawned)

	select {
	case <-recorder.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first attempt never reached the history save")
	}

	paused, ok := sm.GetTask(taskID)
	if !ok {
		t.Fatalf("task %s disappeared before the continuation", taskID)
	}
	stale := paused.DoneChannel()
	if stale == nil {
		t.Fatal("the first attempt has no done channel")
	}
	select {
	case <-stale:
		t.Fatal("the first attempt's done channel was already closed while its attempt was still finalizing")
	default:
	}

	if _, err := sm.ContinueTask(context.Background(), taskID, "use the orders table", callbacks.fn); err != nil {
		t.Fatalf("ContinueTask: %v", err)
	}

	select {
	case <-stale:
	case <-time.After(5 * time.Second):
		t.Fatal("the superseded attempt's done channel stayed open after the continuation replaced it")
	}

	running, ok := sm.GetTask(taskID)
	if !ok {
		t.Fatalf("task %s disappeared after the continuation", taskID)
	}
	if running.Status != SubagentStatusRunning {
		t.Fatalf("task status = %q, want %q while the continuation runs", running.Status, SubagentStatusRunning)
	}
	next := running.DoneChannel()
	if next == nil {
		t.Fatal("the continuation installed no done channel")
	}
	if next == stale {
		t.Fatal("the continuation reused the superseded attempt's done channel")
	}
	select {
	case <-next:
		t.Fatal("the continuation's done channel was already closed while the continuation runs")
	default:
	}

	recorder.unblock()

	select {
	case <-provider.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the continuation never issued a provider request")
	}

	provider.release()

	select {
	case <-next:
	case <-time.After(5 * time.Second):
		t.Fatal("the continuation's done channel never closed after the continuation finished")
	}

	final, ok := sm.GetTask(taskID)
	if !ok {
		t.Fatalf("task %s disappeared after the continuation finished", taskID)
	}
	if final.Status != SubagentStatusCompleted {
		t.Fatalf("task status = %q, want %q (result=%q)", final.Status, SubagentStatusCompleted, final.Result)
	}
}

func TestWaitForSubagentTool_ReplacedDoneChannelIsNotCompletion(t *testing.T) {
	sm := NewSubagentManager(&scriptedSubagentProvider{}, "test-model", t.TempDir(), nil, 5)
	now := time.Now().UnixMilli()
	task := &SubagentTask{
		ID:               "subagent-1",
		Task:             "waiting task",
		AgentID:          "main",
		OriginChannel:    "native",
		OriginChatID:     "chat-1",
		OriginSessionKey: "native:chat-1",
		Status:           SubagentStatusRunning,
		Created:          now,
		Updated:          now,
	}
	sm.AddTaskForTest(task, nil)

	stale := task.DoneChannel()
	task.startAttempt()
	next := task.DoneChannel()

	tool := NewWaitForSubagentTool(sm)
	results := make(chan *ToolResult, 1)
	go func() {
		results <- tool.waitForDoneChannel(context.Background(), task.ID, stale, time.NewTimer(10*time.Second), 10)
	}()

	select {
	case res := <-results:
		t.Fatalf("wait_for_subagent returned %q while the task was still running: a replaced done channel must not be read as completion", res.ForLLM)
	case <-time.After(20 * time.Millisecond):
	}

	sm.mu.Lock()
	task.Status = SubagentStatusCompleted
	task.Summary = "finished after the replacement"
	sm.mu.Unlock()
	task.SignalDone()

	select {
	case res := <-results:
		if res == nil {
			t.Fatal("wait_for_subagent returned nothing")
		}
		if res.IsError {
			t.Fatalf("wait_for_subagent returned an error: %s", res.ForLLM)
		}
		if !strings.Contains(res.ForLLM, SubagentStatusCompleted) {
			t.Fatalf("result = %q, want the completed status of the continuation", res.ForLLM)
		}
		if !strings.Contains(res.ForLLM, "finished after the replacement") {
			t.Fatalf("result = %q, want the continuation's summary", res.ForLLM)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wait_for_subagent never returned after the live done channel closed")
	}

	select {
	case <-next:
	default:
		t.Fatal("the live done channel was not the one that carried the completion")
	}
}
