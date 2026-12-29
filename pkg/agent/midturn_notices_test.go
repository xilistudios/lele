package agent

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/providers"
	"github.com/xilistudios/lele/pkg/tools"
)

func newMidTurnQueueTestLoop() *AgentLoop {
	return &AgentLoop{}
}

func TestMidTurnNotices_EnqueueRequiresActiveQueue(t *testing.T) {
	al := newMidTurnQueueTestLoop()
	const key = "session-notice"

	if al.enqueueMidTurnNotice(key, "result", "subagent-1") {
		t.Fatal("enqueue on an inactive queue returned true; an idle parent must use the inbound path")
	}

	queue := al.activateMidTurnNotices(key)
	if queue == nil {
		t.Fatal("activateMidTurnNotices returned no queue for a real session key")
	}
	if notices := queue.drain(); len(notices) != 0 {
		t.Fatalf("drained %d notices from an empty queue, want 0", len(notices))
	}
	if !al.enqueueMidTurnNotice(key, "result", "subagent-1") {
		t.Fatal("enqueue on an active queue returned false")
	}
}

func TestMidTurnNotices_DrainKeepsQueueActive(t *testing.T) {
	al := newMidTurnQueueTestLoop()
	const key = "session-drain"
	queue := al.activateMidTurnNotices(key)

	if !al.enqueueMidTurnNotice(key, "first", "subagent-1") {
		t.Fatal("enqueue failed on an active queue")
	}
	notices := queue.drain()
	if len(notices) != 1 {
		t.Fatalf("drained %d notices, want 1", len(notices))
	}
	if notices[0].content != "first" || notices[0].taskID != "subagent-1" {
		t.Errorf("drained notice = %+v, want {content:first task_id:subagent-1}", notices[0])
	}
	if got := queue.drain(); len(got) != 0 {
		t.Fatalf("second drain returned %d notices, want 0", len(got))
	}

	if !al.enqueueMidTurnNotice(key, "second", "subagent-2") {
		t.Fatal("enqueue after a plain drain returned false; the queue must stay active")
	}
}

func TestMidTurnNotices_DrainOrDeactivate(t *testing.T) {
	t.Run("with items keeps the queue active", func(t *testing.T) {
		al := newMidTurnQueueTestLoop()
		const key = "session-drain-items"
		queue := al.activateMidTurnNotices(key)
		if !al.enqueueMidTurnNotice(key, "payload", "subagent-1") {
			t.Fatal("enqueue failed on an active queue")
		}

		notices := queue.drainOrDeactivate()
		if len(notices) != 1 || notices[0].content != "payload" {
			t.Fatalf("drainOrDeactivate = %+v, want one notice with content payload", notices)
		}
		if !al.enqueueMidTurnNotice(key, "later", "subagent-2") {
			t.Fatal("drainOrDeactivate deactivated a non-empty queue; the loop would lose later notices")
		}
	})

	t.Run("empty deactivates", func(t *testing.T) {
		al := newMidTurnQueueTestLoop()
		const key = "session-drain-empty"
		queue := al.activateMidTurnNotices(key)

		if notices := queue.drainOrDeactivate(); len(notices) != 0 {
			t.Fatalf("drainOrDeactivate returned %d notices, want 0", len(notices))
		}
		if al.enqueueMidTurnNotice(key, "late", "subagent-3") {
			t.Fatal("enqueue succeeded after drainOrDeactivate reported the queue empty: a claimed result could be lost")
		}
	})
}

func TestMidTurnNotices_DeactivateFlushesRemaining(t *testing.T) {
	al := newMidTurnQueueTestLoop()
	const key = "session-flush"
	queue := al.activateMidTurnNotices(key)

	if !al.enqueueMidTurnNotice(key, "first", "subagent-1") {
		t.Fatal("enqueue failed on an active queue")
	}
	remaining := queue.deactivate()
	if len(remaining) != 1 || remaining[0].content != "first" {
		t.Fatalf("deactivate = %+v, want the queued notice", remaining)
	}
	if al.enqueueMidTurnNotice(key, "after", "subagent-2") {
		t.Fatal("enqueue succeeded after deactivate")
	}
	if again := queue.deactivate(); len(again) != 0 {
		t.Fatalf("second deactivate returned %d notices, want 0", len(again))
	}
}
func TestMidTurnNotices_CapturedQueueSurvivesAliasRemap(t *testing.T) {
	al := newMidTurnQueueTestLoop()
	const baseKey = "base-session"
	al.sessionAliases.Store(baseKey, "base-session:chat:1")

	queue := al.activateMidTurnNotices(baseKey)
	if queue == nil {
		t.Fatal("activateMidTurnNotices returned no queue")
	}

	al.setSessionAlias(baseKey, "base-session:chat:2")

	if al.enqueueMidTurnNotice(baseKey, "post-remap result", "subagent-2") {
		t.Fatal("enqueue landed in the post-remap queue, which no running turn drains")
	}

	if !al.enqueueMidTurnNotice("base-session:chat:1", "in-flight result", "subagent-1") {
		t.Fatal("enqueue through the activated key did not reach the captured queue")
	}
	notices := queue.drain()
	if len(notices) != 1 || notices[0].content != "in-flight result" {
		t.Fatalf("drain through the captured queue = %+v, want the in-flight notice", notices)
	}
}

func TestMidTurnNotices_RejectsEmptyInput(t *testing.T) {
	al := newMidTurnQueueTestLoop()

	if al.enqueueMidTurnNotice("", "payload", "subagent-1") {
		t.Error("enqueue accepted an empty session key")
	}
	al.activateMidTurnNotices("session-empty-content")
	if al.enqueueMidTurnNotice("session-empty-content", "", "subagent-1") {
		t.Error("enqueue accepted an empty content")
	}
	if queue := al.activateMidTurnNotices(""); queue != nil {
		t.Error("activate returned a queue for an empty session key")
	}
	var noQueue *midTurnNoticeQueue
	if notices := noQueue.drain(); len(notices) != 0 {
		t.Errorf("drain on a nil queue returned %d notices", len(notices))
	}
	if notices := noQueue.drainOrDeactivate(); len(notices) != 0 {
		t.Errorf("drainOrDeactivate on a nil queue returned %d notices", len(notices))
	}
	if notices := noQueue.deactivate(); len(notices) != 0 {
		t.Errorf("deactivate on a nil queue returned %d notices", len(notices))
	}
}

func TestMidTurnNotices_DeliveredNoticeContent(t *testing.T) {
	cases := []struct {
		name    string
		enqueue func(al *AgentLoop, sessionKey string) bool
		want    string
	}{
		{
			name: "single subagent notice",
			enqueue: func(al *AgentLoop, key string) bool {
				return al.enqueueMidTurnNotice(key, "the subagent result", "subagent-1")
			},
			want: "[System: subagent] the subagent result",
		},
		{
			name: "single operator feedback",
			enqueue: func(al *AgentLoop, key string) bool {
				return al.enqueueMidTurnFeedback(key, "steer the task")
			},
			want: "[System: feedback] steer the task",
		},
		{
			name: "subagent batch shares a single prefix",
			enqueue: func(al *AgentLoop, key string) bool {
				return al.enqueueMidTurnNotice(key, "first", "subagent-1") &&
					al.enqueueMidTurnNotice(key, "second", "subagent-2")
			},
			want: "[System: subagent] first" + midTurnNoticeSeparator + "second",
		},
		{
			name: "mixed batch prefixes every notice",
			enqueue: func(al *AgentLoop, key string) bool {
				return al.enqueueMidTurnNotice(key, "first", "subagent-1") &&
					al.enqueueMidTurnFeedback(key, "operator guidance")
			},
			want: "[System: subagent] first" + midTurnNoticeSeparator + "[System: feedback] operator guidance",
		},
		{
			name:    "no notices add no message",
			enqueue: nil,
			want:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			log, agent, opts := runMidTurnDeliveryTurn(t, tc.enqueue)

			delivered := deliveredSystemNotices(log.requests[len(log.requests)-1])
			persisted := persistedSystemNotices(agent, opts.SessionKey)

			if tc.want == "" {
				if len(delivered) != 0 {
					t.Errorf("the last request carries %d notice messages, want none: %v", len(delivered), delivered)
				}
				if len(persisted) != 0 {
					t.Errorf("persisted %d notice messages, want none: %+v", len(persisted), persisted)
				}
				return
			}

			if len(delivered) != 1 {
				t.Fatalf("the last request carries %d notice messages, want exactly 1:\n%s", len(delivered), log.lastText())
			}
			if delivered[0] != tc.want {
				t.Errorf("delivered notice = %q, want %q", delivered[0], tc.want)
			}
			if len(persisted) != 1 {
				t.Fatalf("persisted notices = %d, want 1", len(persisted))
			}
			if persisted[0].Content != tc.want {
				t.Errorf("persisted notice = %q, want %q", persisted[0].Content, tc.want)
			}
		})
	}
}

func runMidTurnDeliveryTurn(t *testing.T, enqueue func(al *AgentLoop, sessionKey string) bool) (*midTurnRequestLog, *AgentInstance, processOptions) {
	t.Helper()

	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	t.Cleanup(al.Stop)
	t.Cleanup(func() { os.RemoveAll(tmpDir) })

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.Tools.Register(&llmRunnerMockCustomTool{
		name: "read_file",
		executeFunc: func(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
			return tools.SilentResult("File contents: test data")
		},
	})

	log := &midTurnRequestLog{}
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			log.record(messages)
			if len(log.requests) == 1 {
				return &providers.LLMResponse{ToolCalls: []providers.ToolCall{midTurnTestToolCall("read_file", "call_1")}}, nil
			}
			return &providers.LLMResponse{Content: "done"}, nil
		},
	}

	opts := withMidTurnQueue(al, processOptions{
		SessionKey:   "test-midturn-delivered",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	})
	if enqueue != nil && !enqueue(al, opts.SessionKey) {
		t.Fatal("enqueue on the active queue returned false")
	}

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Read the file"},
	}
	if _, _, err := runner.runLLMIteration(context.Background(), agent, messages, opts); err != nil {
		t.Fatalf("runLLMIteration returned error: %v", err)
	}
	return log, agent, opts
}

const systemNoticeMarker = "[System: "

func deliveredSystemNotices(messages []providers.Message) []string {
	var found []string
	for _, msg := range messages {
		if msg.Role == "user" && strings.HasPrefix(msg.Content, systemNoticeMarker) {
			found = append(found, msg.Content)
		}
	}
	return found
}

func persistedSystemNotices(agent *AgentInstance, sessionKey string) []providers.Message {
	var found []providers.Message
	for _, msg := range agent.Sessions.GetHistory(sessionKey) {
		if msg.Role == "user" && strings.HasPrefix(msg.Content, systemNoticeMarker) {
			found = append(found, msg)
		}
	}
	return found
}

func TestMidTurnNotices_EnqueueFeedback(t *testing.T) {
	al := newMidTurnQueueTestLoop()
	const key = "session-feedback-queue"

	if al.enqueueMidTurnFeedback(key, "operator guidance") {
		t.Fatal("enqueueMidTurnFeedback on an inactive queue returned true")
	}

	queue := al.activateMidTurnNotices(key)
	if al.enqueueMidTurnFeedback(key, "") {
		t.Fatal("enqueueMidTurnFeedback accepted empty content")
	}
	if !al.enqueueMidTurnFeedback(key, "operator guidance") {
		t.Fatal("enqueueMidTurnFeedback on an active queue returned false")
	}

	if notices := queue.drain(); len(notices) != 1 {
		t.Fatalf("drained %d notices, want 1: the accepted feedback was dropped", len(notices))
	}
	if notices := queue.drain(); len(notices) != 0 {
		t.Fatalf("second drain returned %d notices, want 0", len(notices))
	}
}

func TestMidTurnFeedback_FlushKeepsRawContentWithoutTaskAttribution(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	t.Cleanup(al.Stop)
	t.Cleanup(func() { os.RemoveAll(tmpDir) })

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.Provider = &failingMockProvider{err: errors.New("invalid request format: feedback flush test")}

	opts := processOptions{
		SessionKey:      "test-feedback-flush",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Do the work",
		DefaultResponse: "default",
		SendResponse:    false,
	}

	queue := al.activateMidTurnNotices(opts.SessionKey)
	if !al.enqueueMidTurnFeedback(opts.SessionKey, "operator guidance") {
		t.Fatal("enqueueMidTurnFeedback on the active queue returned false")
	}

	if _, err := runner.runAgentLoop(context.Background(), agent, opts); err == nil {
		t.Fatal("runAgentLoop succeeded with a failing provider, want an error")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	msg, ok := al.bus.ConsumeInbound(ctx)
	if !ok {
		t.Fatal("no inbound was published; the queued feedback was lost on the abnormal exit")
	}
	if msg.Channel != "system" || msg.SenderID != midTurnFeedbackSender {
		t.Errorf("flushed inbound = channel %q sender %q, want system/%s", msg.Channel, msg.SenderID, midTurnFeedbackSender)
	}
	if msg.Content != "operator guidance" {
		t.Errorf("flushed content = %q, want the raw feedback text", msg.Content)
	}
	if got := msg.Metadata["task_id"]; got != "" {
		t.Errorf("flushed task_id = %q, want it absent: feedback is not a subagent result", got)
	}
	if al.enqueueMidTurnFeedback(opts.SessionKey, "late guidance") {
		t.Error("enqueue succeeded after the safety flush; the queue must be inactive")
	}
	if notices := queue.drain(); len(notices) != 0 {
		t.Errorf("the flushed queue still holds %d notices", len(notices))
	}
}
func TestMidTurnNotices_StressNoNoticeLost(t *testing.T) {
	al := newMidTurnQueueTestLoop()
	const (
		key       = "session-stress"
		producers = 4
		perProd   = 50
	)

	queue := al.activateMidTurnNotices(key)

	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		delivered int
		accepted  int
	)

	stop := make(chan struct{})
	var consumerWG sync.WaitGroup
	consumerWG.Add(1)
	go func() {
		defer consumerWG.Done()
		for {
			select {
			case <-stop:
				remaining := queue.deactivate()
				mu.Lock()
				delivered += len(remaining)
				mu.Unlock()
				return
			default:
				notices := queue.drain()
				if len(notices) > 0 {
					mu.Lock()
					delivered += len(notices)
					mu.Unlock()
					continue
				}
				runtime.Gosched()
			}
		}
	}()

	for p := 0; p < producers; p++ {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			for i := 0; i < perProd; i++ {
				if al.enqueueMidTurnNotice(key, "notice", "subagent") {
					mu.Lock()
					accepted++
					mu.Unlock()
				}
			}
		}(p)
	}
	wg.Wait()
	close(stop)
	consumerWG.Wait()

	mu.Lock()
	defer mu.Unlock()
	if accepted != delivered {
		t.Fatalf("accepted %d notices but delivered %d: a claimed result was lost", accepted, delivered)
	}
	if accepted == 0 {
		t.Fatal("no enqueue succeeded; the test exercised nothing")
	}
}
