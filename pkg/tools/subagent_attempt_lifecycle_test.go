package tools

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/providers"
)

type blockingSaveRecorder struct {
	mu          sync.Mutex
	messages    map[string][]providers.Message
	entered     chan struct{}
	release     chan struct{}
	enterOnce   sync.Once
	releaseOnce sync.Once
}

func newBlockingSaveRecorder() *blockingSaveRecorder {
	return &blockingSaveRecorder{
		messages: make(map[string][]providers.Message),
		entered:  make(chan struct{}),
		release:  make(chan struct{}),
	}
}

func (r *blockingSaveRecorder) AddFullMessage(sessionKey string, msg providers.Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages[sessionKey] = append(r.messages[sessionKey], msg)
}

func (r *blockingSaveRecorder) Save(string) error {
	r.enterOnce.Do(func() { close(r.entered) })
	<-r.release
	return nil
}

func (r *blockingSaveRecorder) unblock() {
	r.releaseOnce.Do(func() { close(r.release) })
}

type continuationProvider struct {
	mu         sync.Mutex
	calls      int
	requests   [][]providers.Message
	reached    chan struct{}
	gate       chan struct{}
	reachedOne sync.Once
	gateOnce   sync.Once
	cancelErr  error
}

func newContinuationProvider() *continuationProvider {
	return &continuationProvider{reached: make(chan struct{}), gate: make(chan struct{})}
}

func (p *continuationProvider) Chat(ctx context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	snapshot := make([]providers.Message, len(messages))
	copy(snapshot, messages)
	p.requests = append(p.requests, snapshot)
	p.mu.Unlock()

	if call == 1 {
		return &providers.LLMResponse{Content: "STATUS: needs_context\nSUMMARY: need the schema\nCONTEXT_NEEDED: which table?"}, nil
	}

	p.reachedOne.Do(func() { close(p.reached) })
	select {
	case <-ctx.Done():
		p.mu.Lock()
		p.cancelErr = ctx.Err()
		p.mu.Unlock()
		return nil, ctx.Err()
	case <-p.gate:
	}
	return &providers.LLMResponse{Content: "STATUS: completed\nSUMMARY: Done\nDETAILS:\nCompleted"}, nil
}

func (p *continuationProvider) GetDefaultModel() string { return "test-model" }

func (p *continuationProvider) release() {
	p.gateOnce.Do(func() { close(p.gate) })
}

func (p *continuationProvider) captured() [][]providers.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([][]providers.Message, len(p.requests))
	copy(out, p.requests)
	return out
}

func (p *continuationProvider) continuationCancelErr() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cancelErr
}

type callbackRecorder struct {
	mu      sync.Mutex
	results []*ToolResult
}

func (c *callbackRecorder) fn(_ context.Context, result *ToolResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.results = append(c.results, result)
}

func (c *callbackRecorder) all() []*ToolResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*ToolResult, len(c.results))
	copy(out, c.results)
	return out
}

func TestContinueTask_NotCancelledByPreviousAttemptCleanup(t *testing.T) {
	provider := newContinuationProvider()
	recorder := newBlockingSaveRecorder()
	sm := NewSubagentManager(provider, "test-model", t.TempDir(), nil, 5)
	sm.RegisterTool(mockTool{})
	sm.SetSessionRecorder(recorder)

	attemptCleanup := make(chan struct{}, 2)
	sm.SetRegisterSessionCancelCallback(func(_ string, cancel context.CancelFunc) func() {
		return func() {
			cancel()
			select {
			case attemptCleanup <- struct{}{}:
			default:
			}
		}
	})

	t.Cleanup(func() {
		recorder.unblock()
		provider.release()
	})

	callbacks := &callbackRecorder{}
	result, err := sm.SpawnWithOptions(context.Background(), "do the thing", "label", "main", "native", "chat-1", callbacks.fn, SpawnOptions{})
	if err != nil {
		t.Fatalf("SpawnWithOptions: %v", err)
	}
	taskID := spawnTaskID(t, result)

	select {
	case <-recorder.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first attempt never reached the history save")
	}

	paused, ok := sm.GetTask(taskID)
	if !ok {
		t.Fatalf("task %s disappeared before the continuation", taskID)
	}
	if paused.Status != SubagentStatusNeedsContext {
		t.Fatalf("task status = %q, want %q before the continuation", paused.Status, SubagentStatusNeedsContext)
	}

	if _, err := sm.ContinueTask(context.Background(), taskID, "use the orders table", callbacks.fn); err != nil {
		t.Fatalf("ContinueTask: %v", err)
	}

	select {
	case <-provider.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the continuation never issued a provider request")
	}

	recorder.unblock()

	select {
	case <-attemptCleanup:
	case <-time.After(5 * time.Second):
		t.Fatal("the first attempt never finished its cleanup")
	}

	provider.release()

	task := awaitTaskDone(t, sm, taskID)
	if err := provider.continuationCancelErr(); err != nil {
		t.Fatalf("the continuation request was cancelled (%v) by the previous attempt cleanup", err)
	}
	if task.Status != SubagentStatusCompleted {
		t.Fatalf("task status = %q, want %q (result=%q)", task.Status, SubagentStatusCompleted, task.Result)
	}

	requests := provider.captured()
	if len(requests) < 2 {
		t.Fatalf("provider requests = %d, want at least 2 (the continuation must run)", len(requests))
	}
	if !hasGuidanceMessage(requests[1], "use the orders table") {
		t.Fatalf("the continuation request did not carry the accepted guidance: %+v", requests[1])
	}

	delivered := callbacks.all()
	if len(delivered) != 1 {
		t.Fatalf("result callbacks = %d, want exactly 1 (only the continuation owns delivery)", len(delivered))
	}
	if !strings.Contains(delivered[0].ForLLM, SubagentStatusCompleted) {
		t.Errorf("delivered result = %q, want the completed continuation result", delivered[0].ForLLM)
	}
	if strings.Contains(delivered[0].ForLLM, SubagentStatusNeedsContext) {
		t.Errorf("delivered result = %q, want no result from the superseded attempt", delivered[0].ForLLM)
	}
}
