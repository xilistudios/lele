package channels

import (
	"testing"
)

// Audit R4-03: fanoutRESTStream used a non-blocking send for every event, so a
// subscriber whose 512-slot buffer was full silently lost message.complete and
// history.updated. The SSE handler then waited for both until the 5 minute
// deadline and answered stream_timeout although the turn had finished.

func drainRESTStreamEvents(sub *restStreamSubscriber) []restStreamEvent {
	events := make([]restStreamEvent, 0, cap(sub.ch))
	for {
		select {
		case evt := <-sub.ch:
			events = append(events, evt)
		default:
			return events
		}
	}
}

func countRESTStreamEvents(events []restStreamEvent, name string) int {
	count := 0
	for _, evt := range events {
		if evt.event == name {
			count++
		}
	}
	return count
}

func TestRESTStreamFanoutDeliversTerminalEventsToFullSubscriber(t *testing.T) {
	ts := newNativeTestServer(t)

	for _, terminal := range []string{"message.complete", "history.updated", "error", "cancel.ack"} {
		t.Run(terminal, func(t *testing.T) {
			sub := ts.channel.registerRESTStreamSubscriber("", "sess-terminal", "")
			defer ts.channel.unregisterRESTStreamSubscriber(sub.id)

			for i := 0; i < cap(sub.ch); i++ {
				sub.ch <- restStreamEvent{event: "message.stream"}
			}

			ts.channel.fanoutRESTStream("sess-terminal", "message.stream", map[string]string{"chunk": "late"}, "")
			ts.channel.fanoutRESTStream("sess-terminal", terminal, map[string]string{"done": "true"}, "")

			events := drainRESTStreamEvents(sub)
			if len(events) != cap(sub.ch) {
				t.Fatalf("buffered events = %d, want the buffer capacity %d", len(events), cap(sub.ch))
			}
			if got := countRESTStreamEvents(events, terminal); got != 1 {
				t.Fatalf("%s delivered %d times, want 1: a slow reader must not lose a terminal event", terminal, got)
			}
			if got := countRESTStreamEvents(events, "message.stream"); got != cap(sub.ch)-1 {
				t.Fatalf("message.stream events kept = %d, want %d: a terminal event evicts the oldest chunk", got, cap(sub.ch)-1)
			}
		})
	}
}

func TestRESTStreamFanoutStillDropsStreamChunksForFullSubscriber(t *testing.T) {
	ts := newNativeTestServer(t)

	sub := ts.channel.registerRESTStreamSubscriber("", "sess-backpressure", "")
	defer ts.channel.unregisterRESTStreamSubscriber(sub.id)

	for i := 0; i < cap(sub.ch); i++ {
		sub.ch <- restStreamEvent{event: "message.stream"}
	}

	ts.channel.fanoutRESTStream("sess-backpressure", "message.stream", map[string]string{"chunk": "late"}, "")

	events := drainRESTStreamEvents(sub)
	if len(events) != cap(sub.ch) {
		t.Fatalf("buffered events = %d, want %d", len(events), cap(sub.ch))
	}
	if got := countRESTStreamEvents(events, "message.stream"); got != cap(sub.ch) {
		t.Fatalf("message.stream events = %d, want %d: chunks must stay droppable to keep the buffer bounded", got, cap(sub.ch))
	}
}
