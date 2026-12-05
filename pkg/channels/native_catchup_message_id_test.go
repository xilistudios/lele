package channels

import (
	"testing"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/providers"
)

const catchupSessionA = "native:catchup-client:chat:1"

const catchupSessionB = "native:catchup-client:chat:2"

func newCatchupTestChannel(inProgress map[string]providers.Message) *NativeChannel {
	loop := newNativeTestAgentLoop(config.DefaultConfig())
	for sessionKey, msg := range inProgress {
		loop.setInProgressAssistant(sessionKey, msg)
	}
	return &NativeChannel{agentLoop: loop, wsClients: make(map[string]*WSClient)}
}

func dispatchStream(channel *NativeChannel, sessionKey, messageID, content string) {
	channel.dispatchOutboundMessage(bus.OutboundMessage{
		Channel:   ChannelName,
		ChatID:    sessionKey,
		Event:     "message.stream",
		MessageID: messageID,
		Content:   content,
		Metadata:  map[string]string{"done": "false"},
	})
}

func onlyCatchupMessage(t *testing.T, channel *NativeChannel, sessionKey string) map[string]interface{} {
	t.Helper()

	catchup := channel.collectCatchupMessages(sessionKey, true)
	if len(catchup) != 1 {
		t.Fatalf("collectCatchupMessages(%q) returned %d messages, want 1", sessionKey, len(catchup))
	}
	return catchup[0]
}

func TestCollectCatchupMessagesCarriesTheStreamMessageID(t *testing.T) {
	channel := newCatchupTestChannel(map[string]providers.Message{
		catchupSessionA: {
			Role:             "assistant",
			Content:          "Hello world",
			ReasoningContent: "thinking",
			Streaming:        true,
		},
	})

	dispatchStream(channel, catchupSessionA, "message-a", "ld")

	message := onlyCatchupMessage(t, channel, catchupSessionA)
	if got := message["message_id"]; got != "message-a" {
		t.Fatalf("in_progress_messages[0].message_id = %v, want %q", got, "message-a")
	}
	if got := message["content"]; got != "Hello world" {
		t.Fatalf("in_progress_messages[0].content = %v, want %q", got, "Hello world")
	}
	if got := message["reasoning_content"]; got != "thinking" {
		t.Fatalf("in_progress_messages[0].reasoning_content = %v, want %q", got, "thinking")
	}
}

func TestCollectCatchupMessagesCarriesTheThinkingMessageID(t *testing.T) {
	channel := newCatchupTestChannel(map[string]providers.Message{
		catchupSessionA: {Role: "assistant", Streaming: true},
	})

	channel.dispatchOutboundMessage(bus.OutboundMessage{
		Channel:   ChannelName,
		ChatID:    catchupSessionA,
		Event:     "message.thinking",
		MessageID: "message-thinking",
		Content:   "hmm",
		Metadata:  map[string]string{},
	})

	message := onlyCatchupMessage(t, channel, catchupSessionA)
	if got := message["message_id"]; got != "message-thinking" {
		t.Fatalf("in_progress_messages[0].message_id = %v, want %q", got, "message-thinking")
	}
}

func TestCollectCatchupMessagesOmitsTheMessageIDWithoutAStream(t *testing.T) {
	channel := newCatchupTestChannel(map[string]providers.Message{
		catchupSessionA: {Role: "assistant", Content: "Hello", Streaming: true},
	})

	message := onlyCatchupMessage(t, channel, catchupSessionA)
	if _, ok := message["message_id"]; ok {
		t.Fatalf("in_progress_messages[0] carries message_id %v without any stream event", message["message_id"])
	}
}

func TestCollectCatchupMessagesScopesTheMessageIDToTheSession(t *testing.T) {
	channel := newCatchupTestChannel(map[string]providers.Message{
		catchupSessionA: {Role: "assistant", Content: "first", Streaming: true},
		catchupSessionB: {Role: "assistant", Content: "second", Streaming: true},
	})

	dispatchStream(channel, catchupSessionA, "message-a", "irst")

	messageB := onlyCatchupMessage(t, channel, catchupSessionB)
	if _, ok := messageB["message_id"]; ok {
		t.Fatalf("session B inherited session A's message_id %v", messageB["message_id"])
	}

	messageA := onlyCatchupMessage(t, channel, catchupSessionA)
	if got := messageA["message_id"]; got != "message-a" {
		t.Fatalf("session A message_id = %v, want %q", got, "message-a")
	}
}
