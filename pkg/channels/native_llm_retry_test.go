package channels

import (
	"strings"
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

func TestWelcomeRestoresLastLLMRetryWhileProcessing(t *testing.T) {
	ts := newNativeTestServer(t)

	sessionKey := "native:" + ts.clientID + "-welcome-retry"
	client := registerFakeWSClient(t, ts, sessionKey)
	ts.loop.processing[sessionKey] = true
	ts.loop.lastLLMRetry = &WSLLMRetryPayload{
		SessionKey:  sessionKey,
		Attempt:     2,
		MaxAttempts: 10,
		WaitMS:      8000,
		Error:       "429 Too Many Requests",
		Provider:    "nanogpt",
		Model:       "moonshotai/kimi-k2",
	}

	ts.channel.sendWelcome(client)

	events := drainWSEvents(t, client)
	welcome := findWSEvent(events, "welcome")
	if welcome == nil {
		t.Fatalf("welcome must be sent; got events: %v", eventNames(events))
	}
	var data struct {
		Processing bool               `json:"processing"`
		LLMRetry   *WSLLMRetryPayload `json:"llm_retry"`
	}
	decodeWSData(t, welcome.Data, &data)
	if !data.Processing {
		t.Error("welcome processing = false, want true")
	}
	if data.LLMRetry == nil {
		t.Fatalf("welcome llm_retry = nil, want the remembered retry notice: %s", welcome.Data)
	}
	if data.LLMRetry.Attempt != 2 || data.LLMRetry.MaxAttempts != 10 || data.LLMRetry.WaitMS != 8000 ||
		data.LLMRetry.Error != "429 Too Many Requests" || data.LLMRetry.Provider != "nanogpt" ||
		data.LLMRetry.Model != "moonshotai/kimi-k2" {
		t.Errorf("welcome llm_retry = %+v, want the remembered notice", data.LLMRetry)
	}
}

func TestWelcomeOmitsLLMRetryWhenNotProcessing(t *testing.T) {
	ts := newNativeTestServer(t)

	sessionKey := "native:" + ts.clientID + "-welcome-idle"
	client := registerFakeWSClient(t, ts, sessionKey)
	ts.loop.lastLLMRetry = &WSLLMRetryPayload{Attempt: 1, MaxAttempts: 3, Error: "boom"}

	ts.channel.sendWelcome(client)

	events := drainWSEvents(t, client)
	welcome := findWSEvent(events, "welcome")
	if welcome == nil {
		t.Fatalf("welcome must be sent; got events: %v", eventNames(events))
	}
	if strings.Contains(string(welcome.Data), `"llm_retry"`) {
		t.Errorf("welcome must not resurrect a stale retry notice once the turn is over: %s", welcome.Data)
	}
}
