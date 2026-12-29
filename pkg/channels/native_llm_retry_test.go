package channels

import (
	"testing"

	"github.com/xilistudios/lele/pkg/bus"
)

func TestDispatchOutboundLLMRetryReachesTheClient(t *testing.T) {
	ts := newNativeTestServer(t)

	sessionKey := "native:" + ts.clientID + "-llm-retry"
	client := registerFakeWSClient(t, ts, sessionKey)

	ts.channel.dispatchOutboundMessage(bus.OutboundMessage{
		Channel: ChannelName,
		ChatID:  sessionKey,
		Event:   "llm.retry",
		Metadata: map[string]string{
			"attempt":      "2",
			"max_attempts": "10",
			"wait_ms":      "8000",
			"error":        "429 Too Many Requests",
			"provider":     "nanogpt",
			"model":        "moonshotai/kimi-k2",
		},
	})

	events := drainWSEvents(t, client)

	retry := findWSEvent(events, "llm.retry")
	if retry == nil {
		t.Fatalf("llm.retry must reach the WebUI; got events: %v", eventNames(events))
	}
	var payload WSLLMRetryPayload
	decodeWSData(t, retry.Data, &payload)
	if payload.SessionKey != sessionKey {
		t.Errorf("session_key = %q, want %q", payload.SessionKey, sessionKey)
	}
	if payload.Attempt != 2 || payload.MaxAttempts != 10 {
		t.Errorf("attempt = %d/%d, want 2/10", payload.Attempt, payload.MaxAttempts)
	}
	if payload.WaitMS != 8000 {
		t.Errorf("wait_ms = %d, want 8000", payload.WaitMS)
	}
	if payload.Error != "429 Too Many Requests" {
		t.Errorf("error = %q, want the provider failure", payload.Error)
	}
	if payload.Provider != "nanogpt" || payload.Model != "moonshotai/kimi-k2" {
		t.Errorf("provider/model = %q/%q, want nanogpt/moonshotai/kimi-k2", payload.Provider, payload.Model)
	}
}
