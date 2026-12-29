package providers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestFallbackNotifiesEachScheduledRetry(t *testing.T) {
	fc := NewFallbackChain(NewCooldownTracker())
	fc.randFn = func() float64 { return 0 }

	var slept []time.Duration
	fc.sleepFn = func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}

	var notices []RetryNotice
	ctx := WithRetryObserver(context.Background(), func(n RetryNotice) {
		notices = append(notices, n)
	})

	calls := 0
	_, err := fc.Execute(ctx, []FallbackCandidate{{Provider: "openai", Model: "gpt-4"}},
		func(ctx context.Context, provider, model string) (*LLMResponse, error) {
			calls++
			if calls < 3 {
				return nil, errors.New("429 Too Many Requests")
			}
			return &LLMResponse{Content: "ok"}, nil
		})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if len(slept) != 2 {
		t.Fatalf("slept %d times, want 2 retries: %v", len(slept), slept)
	}
	if len(notices) != len(slept) {
		t.Fatalf("notified %d retries, want one per scheduled wait: %+v", len(notices), notices)
	}
	for i, n := range notices {
		if n.Attempt != i+1 {
			t.Errorf("notice[%d].Attempt = %d, want %d", i, n.Attempt, i+1)
		}
		if n.Max != fc.maxRetries {
			t.Errorf("notice[%d].Max = %d, want %d", i, n.Max, fc.maxRetries)
		}
		if n.Wait != slept[i] {
			t.Errorf("notice[%d].Wait = %v, want the %v that was slept", i, n.Wait, slept[i])
		}
		if n.Provider != "openai" || n.Model != "gpt-4" {
			t.Errorf("notice[%d] provider/model = %q/%q, want openai/gpt-4", i, n.Provider, n.Model)
		}
		if n.Err == nil || !strings.Contains(n.Err.Error(), "429") {
			t.Errorf("notice[%d].Err = %v, want the provider failure", i, n.Err)
		}
		if n.Reason != FailoverRateLimit {
			t.Errorf("notice[%d].Reason = %q, want %q", i, n.Reason, FailoverRateLimit)
		}
	}
}

func TestFallbackNotifiesNothingWhenTheRequestSucceeds(t *testing.T) {
	fc := NewFallbackChain(NewCooldownTracker())
	fc.sleepFn = func(ctx context.Context, d time.Duration) error {
		t.Errorf("unexpected wait of %v", d)
		return nil
	}

	notified := 0
	ctx := WithRetryObserver(context.Background(), func(RetryNotice) {
		notified++
	})

	_, err := fc.Execute(ctx, []FallbackCandidate{{Provider: "openai", Model: "gpt-4"}},
		func(ctx context.Context, provider, model string) (*LLMResponse, error) {
			return &LLMResponse{Content: "ok"}, nil
		})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if notified != 0 {
		t.Errorf("notified %d retries on a successful request, want 0", notified)
	}
}
