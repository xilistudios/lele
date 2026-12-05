package providers

import (
	"context"
	"net/http"
	"testing"
	"time"
)

const codexFailedInvalidPrompt = `{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"invalid_prompt","message":"The prompt was rejected"},"output":[]}}`
const codexFailedContentFilter = `{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"content_filter","message":"Blocked by the content policy"},"output":[]}}`
const codexIncompleteContentFilter = `{"type":"response.incomplete","response":{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[]}}`
const codexFailedServerError = `{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"server_error","message":"The server had an error while processing your request"},"output":[]}}`
const codexFailedRateLimit = `{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"rate_limit_exceeded","message":"Too many requests"},"output":[]}}`

func codexFailingProvider(t *testing.T, event, payload string, calls *int) *CodexProvider {
	t.Helper()
	return newCodexStreamingProvider(t, func(w http.ResponseWriter, r *http.Request) {
		*calls++
		w.Header().Set("Content-Type", "text/event-stream")
		writeCodexEvent(w, event, payload)
	})
}

func TestCodexTerminalFailuresClassifyForFailover(t *testing.T) {
	tests := []struct {
		name          string
		event         string
		payload       string
		wantReason    FailoverReason
		wantRetriable bool
	}{
		{
			name:          "failed invalid_prompt never changes on retry",
			event:         "response.failed",
			payload:       codexFailedInvalidPrompt,
			wantReason:    FailoverFormat,
			wantRetriable: false,
		},
		{
			name:          "failed content_filter never changes on retry",
			event:         "response.failed",
			payload:       codexFailedContentFilter,
			wantReason:    FailoverFormat,
			wantRetriable: false,
		},
		{
			name:          "incomplete content_filter never changes on retry",
			event:         "response.incomplete",
			payload:       codexIncompleteContentFilter,
			wantReason:    FailoverFormat,
			wantRetriable: false,
		},
		{
			name:          "server_error stays retriable",
			event:         "response.failed",
			payload:       codexFailedServerError,
			wantReason:    FailoverUnknown,
			wantRetriable: true,
		},
		{
			name:          "rate_limit_exceeded stays retriable",
			event:         "response.failed",
			payload:       codexFailedRateLimit,
			wantReason:    FailoverRateLimit,
			wantRetriable: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			provider := codexFailingProvider(t, tt.event, tt.payload, &calls)

			_, err := provider.Chat(t.Context(), []Message{{Role: "user", Content: "hi"}}, nil, "gpt-5.2", nil)
			if err == nil {
				t.Fatal("Chat() error = nil, want the terminal failure surfaced")
			}

			classified := ClassifyError(err, "openai", "gpt-5.2")
			if classified == nil {
				t.Fatalf("ClassifyError(%v) = nil, want a classification", err)
			}
			if classified.Reason != tt.wantReason {
				t.Errorf("reason = %q, want %q", classified.Reason, tt.wantReason)
			}
			if classified.IsRetriable() != tt.wantRetriable {
				t.Errorf("IsRetriable() = %v, want %v", classified.IsRetriable(), tt.wantRetriable)
			}
			if !tt.wantRetriable {
				if !classified.IsTerminal() {
					t.Error("IsTerminal() = false, want true for a deterministic failure")
				}
				if classified.ShouldBackoff() {
					t.Error("ShouldBackoff() = true, want no backoff for a deterministic failure")
				}
			}
			if classified.Provider != "openai" || classified.Model != "gpt-5.2" {
				t.Errorf("classified provider/model = %q/%q, want the candidate identity filled in",
					classified.Provider, classified.Model)
			}
			if calls != 1 {
				t.Errorf("codex requests = %d, want 1 (classification must not issue extra requests)", calls)
			}
		})
	}
}

func runCodexFallback(t *testing.T, provider *CodexProvider, maxRetries int) (*FallbackResult, *[]time.Duration, error) {
	t.Helper()
	fc, _, waits := newFakeTimingChain(maxRetries, time.Millisecond, time.Minute)
	result, err := fc.Execute(
		t.Context(),
		[]FallbackCandidate{
			{Provider: "openai", Model: "gpt-5.2"},
			{Provider: "backup", Model: "backup-model"},
		},
		func(ctx context.Context, providerName, model string) (*LLMResponse, error) {
			if providerName == "openai" {
				return provider.Chat(ctx, []Message{{Role: "user", Content: "hi"}}, nil, model, nil)
			}
			return &LLMResponse{Content: "backup answer", FinishReason: "stop"}, nil
		},
	)
	return result, waits, err
}

func TestCodexDeterministicFailureStopsWithoutRetryingOrBurningTheBudget(t *testing.T) {
	calls := 0
	provider := codexFailingProvider(t, "response.failed", codexFailedInvalidPrompt, &calls)

	result, waits, err := runCodexFallback(t, provider, 10)

	if err == nil {
		t.Fatalf("Execute() error = nil, want the deterministic rejection surfaced (answered by %q)", result.Provider)
	}
	classified := ClassifyError(err, "openai", "gpt-5.2")
	if classified == nil || classified.Reason != FailoverFormat {
		t.Fatalf("Execute() error = %v, want a format-classified error", err)
	}
	if calls != 1 {
		t.Errorf("codex requests = %d, want exactly 1 (invalid_prompt is not worth a retry)", calls)
	}
	if len(*waits) != 0 {
		t.Errorf("backoff waits = %v, want none (no four-minute retry burn)", *waits)
	}
}

func TestCodexTransientFailureIsRetriedBeforeFailingOver(t *testing.T) {
	calls := 0
	provider := codexFailingProvider(t, "response.failed", codexFailedServerError, &calls)

	result, waits, err := runCodexFallback(t, provider, 2)
	if err != nil {
		t.Fatalf("Execute() error = %v, want the fallback candidate to answer", err)
	}
	if calls < 2 {
		t.Errorf("codex requests = %d, want the transient server_error retried", calls)
	}
	if len(*waits) == 0 {
		t.Error("backoff waits = none, want at least one retry delay for a transient failure")
	}
	if result.Provider != "backup" {
		t.Errorf("answered by %q, want the fallback candidate", result.Provider)
	}
}
