package agent

import (
	"context"
	"errors"
	"os"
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

func TestPublishLLMRetryRemembersLastNotice(t *testing.T) {
	type publish struct {
		sessionKey string
		channel    string
		notice     llmRetryNotice
	}
	tests := []struct {
		name        string
		aliasKey    string
		aliasTarget string
		publishes   []publish
		clearKey    string
		lookupKey   string
		wantOK      bool
		wantAttempt int
		wantMax     int
		wantWaitMS  int64
		wantError   string
		wantProv    string
		wantModel   string
	}{
		{
			name:      "nothing published",
			lookupKey: "native:s1",
		},
		{
			name: "published notice is remembered",
			publishes: []publish{{"native:s1", "native", llmRetryNotice{
				Attempt: 1, Max: 3, Wait: time.Second, Provider: "nanogpt", Model: "m1",
				Err: errors.New("429 Too Many Requests"),
			}}},
			lookupKey:   "native:s1",
			wantOK:      true,
			wantAttempt: 1,
			wantMax:     3,
			wantWaitMS:  1000,
			wantError:   "429 Too Many Requests",
			wantProv:    "nanogpt",
			wantModel:   "m1",
		},
		{
			name: "latest notice wins",
			publishes: []publish{
				{"native:s1", "native", llmRetryNotice{
					Attempt: 1, Max: 3, Wait: time.Second, Err: errors.New("429 Too Many Requests"),
				}},
				{"native:s1", "native", llmRetryNotice{
					Attempt: 2, Max: 3, Wait: 2 * time.Second, Err: errors.New("503 Service Unavailable"),
				}},
			},
			lookupKey:   "native:s1",
			wantOK:      true,
			wantAttempt: 2,
			wantMax:     3,
			wantWaitMS:  2000,
			wantError:   "503 Service Unavailable",
		},
		{
			name: "internal channel is skipped",
			publishes: []publish{{"native:other", "cli", llmRetryNotice{
				Attempt: 1, Max: 1,
			}}},
			lookupKey: "native:other",
		},
		{
			name: "cleared notice is forgotten",
			publishes: []publish{{"native:s1", "native", llmRetryNotice{
				Attempt: 1, Max: 3, Err: errors.New("429 Too Many Requests"),
			}}},
			clearKey:  "native:s1",
			lookupKey: "native:s1",
		},
		{
			name:        "alias resolves to the stored notice",
			aliasKey:    "native:alias",
			aliasTarget: "native:s1",
			publishes: []publish{{"native:s1", "native", llmRetryNotice{
				Attempt: 1, Max: 3, Err: errors.New("429 Too Many Requests"),
			}}},
			lookupKey:   "native:alias",
			wantOK:      true,
			wantAttempt: 1,
			wantMax:     3,
			wantError:   "429 Too Many Requests",
		},
		{
			name:        "direct lookup still works when the alias points elsewhere",
			aliasKey:    "native:s1",
			aliasTarget: "native:resolved",
			publishes: []publish{{"native:s1", "native", llmRetryNotice{
				Attempt: 1, Max: 3, Err: errors.New("429 Too Many Requests"),
			}}},
			lookupKey:   "native:s1",
			wantOK:      true,
			wantAttempt: 1,
			wantMax:     3,
			wantError:   "429 Too Many Requests",
		},
		{
			name:        "clearing through the alias forgets the resolved notice",
			aliasKey:    "native:alias",
			aliasTarget: "native:s1",
			publishes: []publish{{"native:s1", "native", llmRetryNotice{
				Attempt: 1, Max: 3, Err: errors.New("429 Too Many Requests"),
			}}},
			clearKey:  "native:alias",
			lookupKey: "native:s1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			al := &AgentLoop{bus: bus.NewMessageBus()}
			if tc.aliasKey != "" {
				al.sessionAliases.Store(tc.aliasKey, tc.aliasTarget)
			}
			for _, p := range tc.publishes {
				al.publishLLMRetry(p.sessionKey, p.channel, "client-1", p.notice)
			}
			if tc.clearKey != "" {
				al.clearLLMRetry(tc.clearKey)
			}

			payload, ok := al.LastLLMRetry(tc.lookupKey)
			if ok != tc.wantOK {
				t.Fatalf("LastLLMRetry(%q) ok = %v, want %v (payload %+v)", tc.lookupKey, ok, tc.wantOK, payload)
			}
			if !tc.wantOK {
				return
			}
			if payload == nil {
				t.Fatal("LastLLMRetry returned ok with a nil payload")
			}
			if payload.SessionKey != tc.lookupKey || payload.Attempt != tc.wantAttempt ||
				payload.MaxAttempts != tc.wantMax || payload.WaitMS != tc.wantWaitMS ||
				payload.Error != tc.wantError || payload.Provider != tc.wantProv ||
				payload.Model != tc.wantModel {
				t.Errorf("remembered payload = %+v, want attempt %d/%d wait %dms error %q provider %q model %q",
					payload, tc.wantAttempt, tc.wantMax, tc.wantWaitMS, tc.wantError, tc.wantProv, tc.wantModel)
			}
		})
	}
}

func TestLLMRetryClearedWhenLLMRecovers(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.Provider = &scriptedTurnProvider{answer: "recovered"}

	sessionKey := "native:s1"
	al.publishLLMRetry(sessionKey, "native", "client-1", llmRetryNotice{
		Attempt: 1, Max: 3, Wait: time.Second, Err: errors.New("429 Too Many Requests"),
	})
	if _, ok := al.LastLLMRetry(sessionKey); !ok {
		t.Fatal("setup failed: the retry notice was not remembered")
	}

	caller := newLLMCaller(al)
	_, _, err := caller.executeWithRetry(llmCallOptions{
		ctx:        context.Background(),
		agent:      agent,
		toolDefs:   []providers.ToolDefinition{},
		model:      "test-model",
		sessionKey: sessionKey,
		channel:    "native",
		chatID:     "client-1",
	}, []providers.Message{{Role: "user", Content: "hello"}})
	if err != nil {
		t.Fatalf("executeWithRetry: %v", err)
	}
	if _, ok := al.LastLLMRetry(sessionKey); ok {
		t.Error("retry notice still remembered after the LLM recovered, want it cleared so a reload during a long tool call does not resurrect it")
	}
}

func TestStatusCommandKeepsActiveLLMRetryNotice(t *testing.T) {
	provider := &scriptedTurnProvider{answer: "unused"}
	al, msgBus := newLLMFailureLoop(t, provider)

	msg := spooledMessage()
	sessionKey := al.ResolveSessionKey(msg.SessionKey)
	al.publishLLMRetry(sessionKey, msg.Channel, msg.ChatID, llmRetryNotice{
		Attempt: 1, Max: 3, Wait: time.Second, Err: errors.New("429 Too Many Requests"),
	})

	startLoop(t, al)
	msg.Content = "/status"
	runOneTurn(t, msgBus, msg)

	if _, ok := al.LastLLMRetry(sessionKey); !ok {
		t.Error("the /status turn cleared the active retry notice, want it kept for the turn still in backoff")
	}
}

func TestProcessDirectWithChannelClearsLLMRetryNotice(t *testing.T) {
	provider := &scriptedTurnProvider{answer: "unused", failure: errors.New("429 Too Many Requests")}
	provider.fails()

	al, _ := newLLMFailureLoop(t, provider)
	al.fallback = providers.NewFallbackChain(providers.NewCooldownTracker()).
		WithRetryConfig(2, time.Millisecond)

	if _, err := al.messageProcessor.ProcessDirectWithChannel(
		context.Background(), "Hello", "telegram:123", "telegram", "123",
	); err != nil {
		t.Fatalf("ProcessDirectWithChannel: %v", err)
	}
	if _, ok := al.LastLLMRetry(al.ResolveSessionKey("telegram:123")); ok {
		t.Error("retry notice still remembered after ProcessDirectWithChannel finished, want it cleared with the LLM turn")
	}
}

func TestLLMRetryClearedWhenTurnEnds(t *testing.T) {
	provider := &scriptedTurnProvider{answer: "unused", failure: errors.New("429 Too Many Requests")}
	provider.fails()

	al, msgBus := newLLMFailureLoop(t, provider)
	al.fallback = providers.NewFallbackChain(providers.NewCooldownTracker()).
		WithRetryConfig(2, time.Millisecond)

	startLoop(t, al)
	msg := spooledMessage()
	outbound := runOneTurn(t, msgBus, msg)

	if len(retryNotices(outbound)) == 0 {
		t.Fatalf("setup failed: no retry notices were published: %+v", eventSummaries(outbound))
	}
	if _, ok := al.LastLLMRetry(al.ResolveSessionKey(msg.SessionKey)); ok {
		t.Error("retry notice still remembered after the turn ended, want it cleared so a reload does not resurrect it")
	}
}
