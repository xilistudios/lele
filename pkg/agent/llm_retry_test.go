package agent

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/providers"
)

func retryNotices(outbound []bus.OutboundMessage) []bus.OutboundMessage {
	notices := make([]bus.OutboundMessage, 0)
	for _, m := range outbound {
		if m.Event == llmRetryEvent {
			notices = append(notices, m)
		}
	}
	return notices
}

func TestLLMFailureReportsRetryAttempts(t *testing.T) {
	provider := &scriptedTurnProvider{answer: "unused", failure: errors.New("429 Too Many Requests")}
	provider.fails()

	al, msgBus := newLLMFailureLoop(t, provider)
	al.fallback = providers.NewFallbackChain(providers.NewCooldownTracker()).
		WithRetryConfig(2, time.Millisecond)

	startLoop(t, al)
	msg := spooledMessage()
	outbound := runOneTurn(t, msgBus, msg)

	notices := retryNotices(outbound)
	if len(notices) == 0 {
		t.Fatalf("the user never saw the failed attempts: %+v", eventSummaries(outbound))
	}

	for _, n := range notices {
		if n.Channel != msg.Channel || n.ChatID != msg.ChatID {
			t.Errorf("retry routing = %q/%q, want %q/%q", n.Channel, n.ChatID, msg.Channel, msg.ChatID)
		}
		attempt, err := strconv.Atoi(n.Metadata["attempt"])
		if err != nil || attempt < 1 {
			t.Errorf("retry attempt = %q, want a positive number", n.Metadata["attempt"])
		}
		maxAttempts, err := strconv.Atoi(n.Metadata["max_attempts"])
		if err != nil || maxAttempts < attempt {
			t.Errorf("retry max_attempts = %q, want >= attempt %d", n.Metadata["max_attempts"], attempt)
		}
		if _, err := strconv.ParseInt(n.Metadata["wait_ms"], 10, 64); err != nil {
			t.Errorf("retry wait_ms = %q, want a number", n.Metadata["wait_ms"])
		}
		if !strings.Contains(n.Metadata["error"], "429") {
			t.Errorf("retry error = %q, want the provider failure", n.Metadata["error"])
		}
	}

	if first := notices[0]; first.Metadata["attempt"] != "1" {
		t.Errorf("first retry attempt = %q, want 1 (the attempt counter must start at the first failure)", first.Metadata["attempt"])
	}

	seenMax := map[string]bool{}
	for _, n := range notices {
		seenMax[n.Metadata["max_attempts"]] = true
	}
	if !seenMax["2"] || !seenMax["3"] {
		t.Errorf("retry budgets reported = %v, want both the provider retries (2) and the transient retries (3)", seenMax)
	}

	findFailureOutbound(t, outbound)

	if countErrorRows(al.registry.GetDefaultAgent().Sessions.GetHistory(al.ResolveSessionKey(msg.SessionKey))) != 1 {
		t.Errorf("the final failure must still be reported once after the retries")
	}
}

func TestLLMFailureWithoutRetriesReportsNoAttempt(t *testing.T) {
	provider := &scriptedTurnProvider{answer: "unused"}
	provider.fails()

	al, msgBus := newLLMFailureLoop(t, provider)
	startLoop(t, al)
	outbound := runOneTurn(t, msgBus, spooledMessage())

	if notices := retryNotices(outbound); len(notices) != 0 {
		t.Errorf("a non-retriable failure reported %d attempts, want none: %+v", len(notices), eventSummaries(outbound))
	}
	findFailureOutbound(t, outbound)
}

func eventSummaries(outbound []bus.OutboundMessage) []string {
	out := make([]string, 0, len(outbound))
	for _, m := range outbound {
		out = append(out, m.Event+":"+m.Metadata["attempt"])
	}
	return out
}
