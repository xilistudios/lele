package agent

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/providers"
)

const busFillerChannel = "bus-filler"

func fillInboundBus(t *testing.T, msgBus *bus.MessageBus) int {
	t.Helper()

	const probeLimit = 100000
	for published := 0; published < probeLimit; published++ {
		if !msgBus.PublishInbound(bus.InboundMessage{Channel: busFillerChannel}) {
			return published
		}
	}
	t.Fatal("the inbound bus never reported being full")
	return 0
}

func drainInbound(t *testing.T, msgBus *bus.MessageBus, count int) {
	t.Helper()

	for i := 0; i < count; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		msg, ok := msgBus.ConsumeInbound(ctx)
		cancel()
		if !ok {
			t.Fatalf("the inbound bus is empty after %d of %d messages", i, count)
		}
		if msg.Channel != busFillerChannel {
			t.Fatalf("drained a non-filler inbound %+v; the notice was published while the bus was full", msg)
		}
	}
}

func countNoticeOccurrences(log *midTurnRequestLog, text string) int {
	total := 0
	for _, request := range log.requests {
		for _, content := range deliveredSystemNotices(request) {
			total += strings.Count(content, text)
		}
	}
	return total
}

func maxNoticeOccurrencesInRequest(log *midTurnRequestLog, text string) int {
	highest := 0
	for _, request := range log.requests {
		inRequest := 0
		for _, content := range deliveredSystemNotices(request) {
			inRequest += strings.Count(content, text)
		}
		if inRequest > highest {
			highest = inRequest
		}
	}
	return highest
}

type recoveryTurnHarness struct {
	al         *AgentLoop
	msgBus     *bus.MessageBus
	runner     *llmRunnerImpl
	agent      *AgentInstance
	sessionKey string
}

func newRecoveryTurnHarness(t *testing.T, sessionKey string) *recoveryTurnHarness {
	t.Helper()

	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	t.Cleanup(func() { os.RemoveAll(tmpDir) })
	t.Cleanup(al.Stop)

	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait

	return &recoveryTurnHarness{
		al:         al,
		msgBus:     al.bus,
		runner:     runner,
		agent:      agent,
		sessionKey: sessionKey,
	}
}

func (h *recoveryTurnHarness) runTurn(t *testing.T, maxIterations int, log *midTurnRequestLog, duringFirstRequest func()) {
	t.Helper()

	h.agent.MaxIterations = maxIterations
	h.agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, toolDefs []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			log.record(messages)
			if duringFirstRequest != nil && len(log.requests) == 1 {
				duringFirstRequest()
			}
			return &providers.LLMResponse{Content: "an answer"}, nil
		},
	}

	_, err := h.runner.runAgentLoop(context.Background(), h.agent, processOptions{
		SessionKey:      h.sessionKey,
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Do the work",
		DefaultResponse: "default",
		SendResponse:    false,
	})
	if err != nil {
		t.Fatalf("runAgentLoop returned error: %v", err)
	}
}

func TestRecoveryNotice_BusRejectedPublishIsDeliveredOnNextTurn(t *testing.T) {
	const sessionKey = "session-recovery-next-turn"
	h := newRecoveryTurnHarness(t, sessionKey)

	filled := fillInboundBus(t, h.msgBus)

	firstLog := &midTurnRequestLog{}
	h.runTurn(t, 1, firstLog, func() {
		if !h.al.enqueueMidTurnFeedback(sessionKey, "operator guidance") {
			t.Error("enqueueMidTurnFeedback during the running turn returned false")
		}
	})

	if got := countNoticeOccurrences(firstLog, "operator guidance"); got != 0 {
		t.Fatalf("the first turn delivered %d feedback notices, want 0: the iteration budget was already spent", got)
	}
	if persisted := persistedSystemNotices(h.agent, sessionKey); len(persisted) != 0 {
		t.Fatalf("persisted %d notices in a turn that never injected them: %+v", len(persisted), persisted)
	}

	drainInbound(t, h.msgBus, filled)

	recoveryLog := &midTurnRequestLog{}
	h.runTurn(t, 3, recoveryLog, nil)

	if got := countNoticeOccurrences(recoveryLog, "operator guidance"); got != 1 {
		t.Fatalf("the recovery turn delivered the retained feedback %d times, want exactly 1:\n%s", got, recoveryLog.lastText())
	}
	want := "[System: feedback] operator guidance"
	delivered := deliveredSystemNotices(recoveryLog.requests[len(recoveryLog.requests)-1])
	if len(delivered) != 1 || delivered[0] != want {
		t.Fatalf("the recovery turn carries %v, want exactly [%q]:\n%s", delivered, want, recoveryLog.lastText())
	}
	if persisted := persistedSystemNotices(h.agent, sessionKey); len(persisted) != 1 {
		t.Fatalf("persisted notices = %d, want 1", len(persisted))
	}
	if msg, ok := recvInbound(t, h.msgBus, 200*time.Millisecond); ok {
		t.Errorf("the retained feedback was also published inbound, duplicating the delivery: %+v", msg)
	}

	followUpLog := &midTurnRequestLog{}
	h.runTurn(t, 3, followUpLog, nil)

	if got := maxNoticeOccurrencesInRequest(followUpLog, "operator guidance"); got > 1 {
		t.Fatalf("a later turn replays the recovered feedback %d times in a single request, want it only in the session history:\n%s", got, followUpLog.lastText())
	}
	if persisted := persistedSystemNotices(h.agent, sessionKey); len(persisted) != 1 {
		t.Fatalf("persisted notices = %d, want 1: the recovered feedback was delivered a second time", len(persisted))
	}
}

func TestRecoveryNotice_SurvivesRepeatedBusRejection(t *testing.T) {
	const sessionKey = "session-recovery-repeated"
	h := newRecoveryTurnHarness(t, sessionKey)

	filled := fillInboundBus(t, h.msgBus)

	h.runTurn(t, 1, &midTurnRequestLog{}, func() {
		if !h.al.enqueueMidTurnFeedback(sessionKey, "operator guidance") {
			t.Error("enqueueMidTurnFeedback during the running turn returned false")
		}
	})

	retryLog := &midTurnRequestLog{}
	h.runTurn(t, 1, retryLog, nil)

	if got := countNoticeOccurrences(retryLog, "operator guidance"); got != 0 {
		t.Fatalf("the second turn delivered the feedback %d times while the bus was still full, want 0:\n%s", got, retryLog.lastText())
	}
	if persisted := persistedSystemNotices(h.agent, sessionKey); len(persisted) != 0 {
		t.Fatalf("persisted %d notices while the outbound delivery was still failing: %+v", len(persisted), persisted)
	}

	drainInbound(t, h.msgBus, filled)

	recoveryLog := &midTurnRequestLog{}
	h.runTurn(t, 3, recoveryLog, nil)

	if got := countNoticeOccurrences(recoveryLog, "operator guidance"); got != 1 {
		t.Fatalf("the recovery turn delivered the retained feedback %d times, want exactly 1:\n%s", got, recoveryLog.lastText())
	}
	if persisted := persistedSystemNotices(h.agent, sessionKey); len(persisted) != 1 {
		t.Fatalf("persisted notices = %d, want 1: repeated rejections must not duplicate the feedback", len(persisted))
	}
}

func TestRecoveryNotice_MidTurnDeliveryLeavesNothingToRedeliver(t *testing.T) {
	const sessionKey = "session-recovery-normal-path"
	h := newRecoveryTurnHarness(t, sessionKey)

	firstLog := &midTurnRequestLog{}
	h.runTurn(t, 3, firstLog, func() {
		if !h.al.enqueueMidTurnNotice(sessionKey, "the subagent result", "subagent-1") {
			t.Error("enqueueMidTurnNotice during the running turn returned false")
		}
	})

	if got := countNoticeOccurrences(firstLog, "the subagent result"); got != 1 {
		t.Fatalf("the running turn delivered the notice %d times, want exactly 1:\n%s", got, firstLog.lastText())
	}

	secondLog := &midTurnRequestLog{}
	h.runTurn(t, 3, secondLog, nil)

	if got := maxNoticeOccurrencesInRequest(secondLog, "the subagent result"); got > 1 {
		t.Fatalf("the next turn carries the notice %d times, want it only once in the replayed session history:\n%s", got, secondLog.lastText())
	}
	if persisted := persistedSystemNotices(h.agent, sessionKey); len(persisted) != 1 {
		t.Fatalf("persisted notices = %d, want 1: a mid-turn delivery must not be retained for a later turn", len(persisted))
	}
	if msg, ok := recvInbound(t, h.msgBus, 200*time.Millisecond); ok {
		t.Errorf("a delivered notice was also published inbound: %+v", msg)
	}
}

func TestRecoveryNotice_RetainedNoticesReachInboundInOrder(t *testing.T) {
	const sessionKey = "session-recovery-order"
	h := newRecoveryTurnHarness(t, sessionKey)

	filled := fillInboundBus(t, h.msgBus)

	firstLog := &midTurnRequestLog{}
	h.runTurn(t, 1, firstLog, func() {
		if !h.al.enqueueMidTurnNotice(sessionKey, "first result", "subagent-1") {
			t.Error("enqueue of the first notice returned false")
		}
		if !h.al.enqueueMidTurnNotice(sessionKey, "second result", "subagent-2") {
			t.Error("enqueue of the second notice returned false")
		}
	})

	if got := countNoticeOccurrences(firstLog, "result"); got != 0 {
		t.Fatalf("the first turn delivered %d notices, want 0: the iteration budget was already spent", got)
	}

	drainInbound(t, h.msgBus, filled)

	recoveryLog := &midTurnRequestLog{}
	h.runTurn(t, 1, recoveryLog, nil)

	if got := countNoticeOccurrences(recoveryLog, "result"); got != 0 {
		t.Fatalf("the recovery turn injected %d retained notices despite having no iteration budget:\n%s", got, recoveryLog.lastText())
	}

	first, ok := recvInbound(t, h.msgBus, 2*time.Second)
	if !ok {
		t.Fatal("no inbound was published; the retained notices were lost")
	}
	if first.Content != "first result" || first.Metadata["task_id"] != "subagent-1" {
		t.Errorf("first recovered inbound = content %q task_id %q, want the oldest notice with its task id",
			first.Content, first.Metadata["task_id"])
	}
	second, ok := recvInbound(t, h.msgBus, 2*time.Second)
	if !ok {
		t.Fatal("the second retained notice was lost")
	}
	if second.Content != "second result" || second.Metadata["task_id"] != "subagent-2" {
		t.Errorf("second recovered inbound = content %q task_id %q, want the newer notice with its task id",
			second.Content, second.Metadata["task_id"])
	}
	if extra, ok := recvInbound(t, h.msgBus, 200*time.Millisecond); ok {
		t.Errorf("an unexpected extra inbound was published: %+v", extra)
	}
}
