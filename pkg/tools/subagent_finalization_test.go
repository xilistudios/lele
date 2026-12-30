package tools

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/providers"
)

func TestCleanupTerminalTasks_KeepsFinalizingTaskUntilDeliveryAndDone(t *testing.T) {
	provider := &scriptedSubagentProvider{responses: []string{
		"STATUS: completed\nSUMMARY: Done\nDETAILS:\nFinished the work.",
	}}
	recorder := newBlockingSaveRecorder()
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)
	sm.RegisterTool(mockTool{})
	sm.SetSessionRecorder(recorder)
	sm.SetRetentionPeriod(time.Millisecond)

	t.Cleanup(recorder.unblock)

	var evictedMu sync.Mutex
	var evicted []string
	sm.SetSessionEvictCallback(func(sessionKey string) {
		evictedMu.Lock()
		evicted = append(evicted, sessionKey)
		evictedMu.Unlock()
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
		t.Fatal("the attempt never reached the history save")
	}

	waitForCondition(t, 5*time.Second, "the finalizing task to age past the retention period", func() bool {
		snap, ok := sm.GetTask(taskID)
		return ok && time.Now().UnixMilli()-snap.Updated > int64(time.Millisecond/time.Millisecond)
	})

	if removed := sm.CleanupTerminalTasks(); removed != 0 {
		t.Fatalf("cleanup evicted %d task(s) while the attempt was still finalizing", removed)
	}
	if _, ok := sm.GetTask(taskID); !ok {
		t.Fatal("the finalizing task disappeared from the manager")
	}
	evictedMu.Lock()
	evictedWhileFinalizing := append([]string(nil), evicted...)
	evictedMu.Unlock()
	if len(evictedWhileFinalizing) != 0 {
		t.Fatalf("session evictions = %v while the attempt was still finalizing, want none", evictedWhileFinalizing)
	}

	recorder.unblock()

	task := awaitTaskDone(t, sm, taskID)
	if task.Status != SubagentStatusCompleted {
		t.Fatalf("task status = %q, want %q (result=%q)", task.Status, SubagentStatusCompleted, task.Result)
	}
	delivered := callbacks.all()
	if len(delivered) != 1 {
		t.Fatalf("result callbacks = %d, want exactly 1 after the finalizing attempt finished", len(delivered))
	}
	if !strings.Contains(delivered[0].ForLLM, SubagentStatusCompleted) {
		t.Errorf("delivered result = %q, want the completed result", delivered[0].ForLLM)
	}

	waitForCondition(t, 5*time.Second, "the finalized task to become evictable", func() bool {
		return sm.CleanupTerminalTasks() == 1
	})
	if _, ok := sm.GetTask(taskID); ok {
		t.Fatal("the finalized task is still tracked after the retention sweep")
	}
	evictedMu.Lock()
	defer evictedMu.Unlock()
	if len(evicted) != 1 || evicted[0] != "native:chat-1:"+taskID {
		t.Fatalf("session evictions = %v, want exactly [native:chat-1:%s]", evicted, taskID)
	}
}

func TestContinueTask_CallbackPanicReleasesDeliveryWaiters(t *testing.T) {
	provider := newContinuationProvider()
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)
	sm.RegisterTool(mockTool{})

	waiting := make(chan struct{})
	var waitOnce sync.Once
	sm.continueDeliveryWaitHook = func() { waitOnce.Do(func() { close(waiting) }) }

	callbackEntered := make(chan struct{})
	panicNow := make(chan struct{})
	panicked := sync.OnceFunc(func() { close(panicNow) })
	t.Cleanup(func() {
		panicked()
		provider.release()
	})

	var callsMu sync.Mutex
	callbackCalls := 0
	callback := func(_ context.Context, _ *ToolResult) {
		callsMu.Lock()
		callbackCalls++
		call := callbackCalls
		callsMu.Unlock()
		if call == 1 {
			close(callbackEntered)
			<-panicNow
			panic("callback exploded")
		}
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

	panicked()

	select {
	case outcome := <-continuation:
		if outcome.err == nil {
			t.Fatalf("ContinueTask = %q, want an error: the previous attempt panicked while delivering its result", outcome.message)
		}
		if !strings.Contains(outcome.err.Error(), SubagentStatusFailed) {
			t.Fatalf("ContinueTask error = %q, want it to report the %q status", outcome.err, SubagentStatusFailed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ContinueTask stayed blocked on the delivery wait after the callback panicked")
	}

	failed, ok := sm.GetTask(taskID)
	if !ok {
		t.Fatalf("task %s disappeared after the panicking callback", taskID)
	}
	if failed.Status != SubagentStatusFailed {
		t.Fatalf("task status = %q when ContinueTask returned, want %q: the waiter woke before the failure transition completed", failed.Status, SubagentStatusFailed)
	}
	if !strings.Contains(failed.Summary, "callback exploded") {
		t.Fatalf("task summary = %q, want the recovered panic", failed.Summary)
	}

	if requests := len(provider.captured()); requests != 1 {
		t.Fatalf("provider requests = %d, want only the first attempt's: no continuation may run after the panicking delivery", requests)
	}
	select {
	case <-provider.reached:
		t.Fatal("a continuation issued a provider request after the panicking delivery")
	default:
	}

	task := awaitTaskDone(t, sm, taskID)
	if task.Status != SubagentStatusFailed {
		t.Fatalf("task status = %q, want %q after a panicking callback (summary=%q)", task.Status, SubagentStatusFailed, task.Summary)
	}
	if !strings.Contains(task.Result, "callback exploded") {
		t.Fatalf("task result = %q, want the recovered panic", task.Result)
	}
}

type panickingSaveRecorder struct {
	entered  chan struct{}
	release  chan struct{}
	once     sync.Once
	released sync.Once
}

func newPanickingSaveRecorder() *panickingSaveRecorder {
	return &panickingSaveRecorder{entered: make(chan struct{}), release: make(chan struct{})}
}

func (r *panickingSaveRecorder) AddFullMessage(string, providers.Message) {}

func (r *panickingSaveRecorder) Save(string) error {
	first := false
	r.once.Do(func() {
		first = true
		close(r.entered)
	})
	if !first {
		return nil
	}
	<-r.release
	panic("history save exploded")
}

func (r *panickingSaveRecorder) releaseSave() {
	r.released.Do(func() { close(r.release) })
}

func TestContinueTask_SupersededAttemptPanicDoesNotClobberContinuation(t *testing.T) {
	provider := newContinuationProvider()
	recorder := newPanickingSaveRecorder()
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)
	sm.RegisterTool(mockTool{})
	sm.SetSessionRecorder(recorder)

	recoveryDone := make(chan struct{})
	var recoveryOnce sync.Once
	sm.panicRecoveryHook = func() { recoveryOnce.Do(func() { close(recoveryDone) }) }

	var mu sync.Mutex
	var reported []string
	sm.SetSessionStatusCallback(func(_ string, status string) {
		mu.Lock()
		defer mu.Unlock()
		reported = append(reported, status)
	})

	t.Cleanup(func() {
		recorder.releaseSave()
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

	if _, err := sm.ContinueTask(context.Background(), taskID, "use the orders table", callbacks.fn); err != nil {
		t.Fatalf("ContinueTask: %v", err)
	}

	select {
	case <-provider.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the continuation never issued a provider request")
	}

	recorder.releaseSave()

	select {
	case <-recoveryDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the superseded attempt never finished recovering from its panic")
	}

	snap, ok := sm.GetTask(taskID)
	if !ok {
		t.Fatalf("task %s disappeared while the continuation ran", taskID)
	}
	if snap.Status != SubagentStatusRunning {
		t.Fatalf("task status = %q after the superseded attempt panicked, want %q: a superseded panic must not clobber the running continuation", snap.Status, SubagentStatusRunning)
	}

	provider.release()

	task := awaitTaskDone(t, sm, taskID)
	if task.Status != SubagentStatusCompleted {
		t.Fatalf("task status = %q, want %q (result=%q)", task.Status, SubagentStatusCompleted, task.Result)
	}

	mu.Lock()
	statuses := append([]string(nil), reported...)
	mu.Unlock()
	for _, status := range statuses {
		if status == SubagentStatusFailed {
			t.Fatalf("reported statuses = %v, want no %q: the superseded attempt's panic reported a failure over the running continuation", statuses, SubagentStatusFailed)
		}
	}
}
