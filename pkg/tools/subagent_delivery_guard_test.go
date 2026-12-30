package tools

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestContinueTask_WaitsForPreviousAttemptResultDelivery(t *testing.T) {
	provider := newContinuationProvider()
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)
	sm.RegisterTool(mockTool{})

	waiting := make(chan struct{})
	var waitOnce sync.Once
	sm.continueDeliveryWaitHook = func() { waitOnce.Do(func() { close(waiting) }) }

	callbackEntered := make(chan struct{})
	callbackRelease := make(chan struct{})
	releaseCallback := sync.OnceFunc(func() { close(callbackRelease) })
	t.Cleanup(func() {
		releaseCallback()
		provider.release()
	})

	var mu sync.Mutex
	var delivered []string
	var claims []bool
	callbackCalls := 0

	callback := func(_ context.Context, result *ToolResult) {
		mu.Lock()
		callbackCalls++
		call := callbackCalls
		delivered = append(delivered, result.ForLLM)
		mu.Unlock()

		if call == 1 {
			close(callbackEntered)
			<-callbackRelease
		}
		claimed := sm.ClaimResultForInjection(result.Metadata["task_id"])
		mu.Lock()
		claims = append(claims, claimed)
		mu.Unlock()
	}

	spawned, err := sm.SpawnWithOptions(context.Background(), "do the thing", "label", "main", "native", "chat-1", callback, SpawnOptions{})
	if err != nil {
		t.Fatalf("SpawnWithOptions: %v", err)
	}
	taskID := spawnTaskID(t, spawned)

	select {
	case <-callbackEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first attempt never delivered its result")
	}

	paused, ok := sm.GetTask(taskID)
	if !ok {
		t.Fatalf("task %s disappeared before the continuation", taskID)
	}
	if paused.Status != SubagentStatusNeedsContext {
		t.Fatalf("task status = %q, want %q before the continuation", paused.Status, SubagentStatusNeedsContext)
	}

	type continuationOutcome struct {
		message string
		err     error
	}
	continuation := make(chan continuationOutcome, 1)
	go func() {
		message, err := sm.ContinueTask(context.Background(), taskID, "use the orders table", callback)
		continuation <- continuationOutcome{message: message, err: err}
	}()

	select {
	case <-waiting:
	case outcome := <-continuation:
		t.Fatalf("ContinueTask returned (%q, %v) instead of waiting for the previous attempt's result delivery", outcome.message, outcome.err)
	case <-time.After(5 * time.Second):
		t.Fatal("ContinueTask never reached the delivery wait while the previous attempt was delivering its result")
	}

	if requests := len(provider.captured()); requests != 1 {
		t.Fatalf("provider requests = %d while the previous attempt was still delivering its result, want only the first attempt's", requests)
	}
	mu.Lock()
	deliveredWhileDelivering := len(delivered)
	mu.Unlock()
	if deliveredWhileDelivering != 1 {
		t.Fatalf("delivered results = %d before the callback was released, want only the first attempt's", deliveredWhileDelivering)
	}

	releaseCallback()

	select {
	case outcome := <-continuation:
		if outcome.err != nil {
			t.Fatalf("ContinueTask after delivery finished: %v", outcome.err)
		}
		if !strings.Contains(outcome.message, taskID) {
			t.Errorf("ContinueTask response = %q, want it to name task %s", outcome.message, taskID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ContinueTask never completed after the previous attempt finished delivering its result")
	}

	select {
	case <-provider.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the continuation never issued a provider request")
	}

	provider.release()

	task := awaitTaskDone(t, sm, taskID)
	if task.Status != SubagentStatusCompleted {
		t.Fatalf("task status = %q, want %q (result=%q)", task.Status, SubagentStatusCompleted, task.Result)
	}

	mu.Lock()
	deliveries := append([]string(nil), delivered...)
	gotClaims := append([]bool(nil), claims...)
	mu.Unlock()

	if len(gotClaims) != 2 {
		t.Fatalf("result claims = %v, want one claim per delivered result", gotClaims)
	}
	if !gotClaims[0] {
		t.Errorf("the superseded attempt's result claim = false, want true (%v)", gotClaims)
	}
	if !gotClaims[1] {
		t.Errorf("the continuation's result claim = false, want true: the previous attempt's callback claimed the fresh result slot (%v)", gotClaims)
	}
	if !strings.Contains(deliveries[0], SubagentStatusNeedsContext) {
		t.Errorf("first delivered result = %q, want the needs_context result of the first attempt", deliveries[0])
	}
	if !strings.Contains(deliveries[1], SubagentStatusCompleted) {
		t.Errorf("second delivered result = %q, want the completed result of the continuation", deliveries[1])
	}

	requests := provider.captured()
	if len(requests) < 2 {
		t.Fatalf("provider requests = %d, want at least 2 (the continuation must run)", len(requests))
	}
	if !hasGuidanceMessage(requests[1], "use the orders table") {
		t.Fatalf("the continuation request did not carry the accepted guidance: %+v", requests[1])
	}
}
