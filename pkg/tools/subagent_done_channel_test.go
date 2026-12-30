package tools

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/providers"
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

const continuationDetails = "Continued on the orders table"

type gatedContinuationProvider struct {
	mu               sync.Mutex
	calls            int
	firstAttempt     chan struct{}
	continuation     chan struct{}
	reached          chan struct{}
	firstOnce        sync.Once
	continuationOnce sync.Once
	reachedOnce      sync.Once
}

func newGatedContinuationProvider() *gatedContinuationProvider {
	return &gatedContinuationProvider{
		firstAttempt: make(chan struct{}),
		continuation: make(chan struct{}),
		reached:      make(chan struct{}),
	}
}

func (p *gatedContinuationProvider) Chat(ctx context.Context, _ []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.mu.Unlock()

	if call == 1 {
		<-p.firstAttempt
		return &providers.LLMResponse{Content: "STATUS: needs_context\nSUMMARY: need the schema\nCONTEXT_NEEDED: which table?"}, nil
	}

	p.reachedOnce.Do(func() { close(p.reached) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.continuation:
	}
	return &providers.LLMResponse{Content: "STATUS: completed\nSUMMARY: Done\nDETAILS:\n" + continuationDetails}, nil
}

func (p *gatedContinuationProvider) GetDefaultModel() string {
	return "test-model"
}

func (p *gatedContinuationProvider) startFirstAttempt() {
	p.firstOnce.Do(func() { close(p.firstAttempt) })
}

func (p *gatedContinuationProvider) releaseContinuation() {
	p.continuationOnce.Do(func() { close(p.continuation) })
}

type waiterAcrossContinuation struct {
	sm        *SubagentManager
	taskID    string
	provider  *gatedContinuationProvider
	callbacks *callbackRecorder
	results   chan *ToolResult
	cancel    context.CancelFunc
}

func newWaiterAcrossContinuation(t *testing.T) *waiterAcrossContinuation {
	t.Helper()

	provider := newGatedContinuationProvider()
	recorder := newBlockingSaveRecorder()
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)
	sm.RegisterTool(mockTool{})
	sm.SetSessionRecorder(recorder)

	registered := make(chan struct{})
	var registeredOnce sync.Once
	sm.waiterRegisteredHook = func() { registeredOnce.Do(func() { close(registered) }) }

	rewait := make(chan struct{})
	var rewaitOnce sync.Once
	sm.rewaitCheckpointHook = func() { rewaitOnce.Do(func() { close(rewait) }) }

	ctx, cancel := context.WithCancel(context.Background())

	t.Cleanup(func() {
		cancel()
		provider.startFirstAttempt()
		provider.releaseContinuation()
		recorder.unblock()
	})

	callbacks := &callbackRecorder{}
	spawned, err := sm.SpawnWithOptions(context.Background(), "do the thing", "label", "main", "native", "chat-1", callbacks.fn, SpawnOptions{})
	if err != nil {
		t.Fatalf("SpawnWithOptions: %v", err)
	}
	taskID := spawnTaskID(t, spawned)

	results := make(chan *ToolResult, 1)
	go func() {
		results <- NewWaitForSubagentTool(sm).Execute(ctx, map[string]interface{}{
			"task_id":         taskID,
			"timeout_seconds": float64(30),
		})
	}()

	select {
	case <-registered:
	case <-time.After(5 * time.Second):
		t.Fatal("wait_for_subagent never registered a result waiter")
	}

	provider.startFirstAttempt()

	select {
	case <-recorder.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first attempt never reached the history save")
	}

	if _, err := sm.ContinueTask(context.Background(), taskID, "use the orders table", callbacks.fn); err != nil {
		t.Fatalf("ContinueTask: %v", err)
	}

	select {
	case <-rewait:
	case <-time.After(5 * time.Second):
		t.Fatal("wait_for_subagent never re-read the live done channel after the continuation replaced it")
	}

	select {
	case <-provider.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the continuation never issued a provider request")
	}

	recorder.unblock()

	return &waiterAcrossContinuation{
		sm:        sm,
		taskID:    taskID,
		provider:  provider,
		callbacks: callbacks,
		results:   results,
		cancel:    cancel,
	}
}

func TestWaitForSubagentTool_ReplacedDoneChannelIsNotCompletion(t *testing.T) {
	flow := newWaiterAcrossContinuation(t)

	select {
	case res := <-flow.results:
		t.Fatalf("wait_for_subagent returned %q while the continuation was still running: a replaced done channel must not be read as completion", res.ForLLM)
	default:
	}

	flow.provider.releaseContinuation()

	var res *ToolResult
	select {
	case res = <-flow.results:
	case <-time.After(5 * time.Second):
		t.Fatal("wait_for_subagent never returned after the continuation finished")
	}
	if res == nil {
		t.Fatal("wait_for_subagent returned nothing")
	}
	if res.IsError {
		t.Fatalf("wait_for_subagent returned an error: %s", res.ForLLM)
	}
	if !strings.Contains(res.ForLLM, SubagentStatusCompleted) {
		t.Fatalf("result = %q, want the completed status of the continuation", res.ForLLM)
	}
	if !strings.Contains(res.ForLLM, continuationDetails) {
		t.Fatalf("result = %q, want the continuation's details %q", res.ForLLM, continuationDetails)
	}
	if strings.Contains(res.ForLLM, SubagentStatusRunning) {
		t.Fatalf("result = %q, want no running status: the superseded done channel must not be reported as completion", res.ForLLM)
	}
}

func TestWaitForSubagent_WaiterSurvivesContinuation(t *testing.T) {
	flow := newWaiterAcrossContinuation(t)

	if flow.sm.ClaimResultForInjection(flow.taskID) {
		t.Fatal("ClaimResultForInjection = true while the waiter was active across the continuation, want false: the parent would inject a result the waiter also delivers")
	}

	flow.provider.releaseContinuation()

	var res *ToolResult
	select {
	case res = <-flow.results:
	case <-time.After(5 * time.Second):
		t.Fatal("wait_for_subagent never returned after the continuation finished")
	}
	if res == nil || res.IsError {
		t.Fatalf("wait result = %+v, want the continuation's result", res)
	}
	if !strings.Contains(res.ForLLM, continuationDetails) {
		t.Fatalf("wait result = %q, want the continuation's result %q", res.ForLLM, continuationDetails)
	}

	if flow.sm.ClaimResultForInjection(flow.taskID) {
		t.Fatal("ClaimResultForInjection = true after the waiter delivered the continuation result, want false")
	}
	delivered := flow.callbacks.all()
	if len(delivered) != 1 {
		t.Fatalf("result callbacks = %d, want exactly 1: the waiter's delivery is the only one the parent receives", len(delivered))
	}
	if !strings.Contains(delivered[0].ForLLM, continuationDetails) {
		t.Fatalf("delivered result = %q, want the continuation's result %q", delivered[0].ForLLM, continuationDetails)
	}
}

func TestWaitForSubagent_CancelledWaiterReleasesResultForInjection(t *testing.T) {
	flow := newWaiterAcrossContinuation(t)

	if flow.sm.ClaimResultForInjection(flow.taskID) {
		t.Fatal("ClaimResultForInjection = true while the waiter was active across the continuation, want false")
	}

	flow.cancel()

	var interrupted *ToolResult
	select {
	case interrupted = <-flow.results:
	case <-time.After(5 * time.Second):
		t.Fatal("wait_for_subagent never returned after its context was cancelled")
	}
	if interrupted == nil || !interrupted.IsError {
		t.Fatalf("wait result = %+v, want an interruption error", interrupted)
	}
	if !strings.Contains(interrupted.ForLLM, "interrupted") {
		t.Fatalf("wait result = %q, want it to report the interruption", interrupted.ForLLM)
	}

	flow.provider.releaseContinuation()

	task := awaitTaskDone(t, flow.sm, flow.taskID)
	if task.Status != SubagentStatusCompleted {
		t.Fatalf("task status = %q, want %q after the continuation completed", task.Status, SubagentStatusCompleted)
	}

	if !flow.sm.ClaimResultForInjection(flow.taskID) {
		t.Fatal("ClaimResultForInjection = false after the interrupted waiter released its registration and the continuation completed, want true: the completion must still be injectable by the parent")
	}

	delivered := flow.callbacks.all()
	if len(delivered) != 1 {
		t.Fatalf("result callbacks = %d, want exactly 1: the interrupted waiter must not deliver a result", len(delivered))
	}
	if !strings.Contains(delivered[0].ForLLM, continuationDetails) {
		t.Fatalf("delivered result = %q, want the continuation's result %q", delivered[0].ForLLM, continuationDetails)
	}
}
