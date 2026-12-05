package providers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func writeCodexEvent(w http.ResponseWriter, eventType, data string) {
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, data)
}

func newCodexStreamingProvider(t *testing.T, handler http.HandlerFunc) *CodexProvider {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	provider := NewCodexProvider("test-token", "acc-123")
	provider.client = createOpenAITestClient(server.URL, "test-token", "acc-123")
	return provider
}

func TestCodexProviderChatSurfacesResponseFailed(t *testing.T) {
	provider := newCodexStreamingProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeCodexEvent(w, "response.created", `{"type":"response.created","response":{"id":"resp_1","status":"in_progress","output":[]}}`)
		writeCodexEvent(w, "response.output_text.delta", `{"type":"response.output_text.delta","delta":"partial answer","item_id":"msg_1","output_index":0,"content_index":0}`)
		writeCodexEvent(w, "response.failed", `{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"server_error","message":"The server had an error while processing your request"},"output":[]}}`)
	})

	resp, err := provider.Chat(t.Context(), []Message{{Role: "user", Content: "hi"}}, nil, "gpt-5.2", nil)
	if err == nil {
		t.Fatalf("Chat() error = nil, want an error for a failed response (content=%q finish=%q)", resp.Content, resp.FinishReason)
	}
	if !strings.Contains(err.Error(), "server_error") {
		t.Errorf("error = %q, want it to carry the failure code %q", err.Error(), "server_error")
	}
	if !strings.Contains(err.Error(), "The server had an error while processing your request") {
		t.Errorf("error = %q, want it to carry the failure message", err.Error())
	}
}

func TestCodexProviderChatSurfacesResponseFailedWithoutDetails(t *testing.T) {
	provider := newCodexStreamingProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeCodexEvent(w, "response.failed", `{"type":"response.failed","response":{"id":"resp_1","status":"failed","output":[]}}`)
	})

	resp, err := provider.Chat(t.Context(), []Message{{Role: "user", Content: "hi"}}, nil, "gpt-5.2", nil)
	if err == nil {
		t.Fatalf("Chat() error = nil, want an error for a failed response (content=%q)", resp.Content)
	}
	if !strings.Contains(err.Error(), "failed") {
		t.Errorf("error = %q, want it to say the response failed", err.Error())
	}
}

func TestCodexProviderChatIncompleteMaxTokensKeepsLengthFinishReason(t *testing.T) {
	provider := newCodexStreamingProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeCodexEvent(w, "response.created", `{"type":"response.created","response":{"id":"resp_1","status":"in_progress","output":[]}}`)
		writeCodexEvent(w, "response.incomplete", `{"type":"response.incomplete","response":{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"id":"msg_1","type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"The answer is"}]}]}}`)
	})

	resp, err := provider.Chat(t.Context(), []Message{{Role: "user", Content: "hi"}}, nil, "gpt-5.2", map[string]interface{}{"max_tokens": 4})
	if err != nil {
		t.Fatalf("Chat() error = %v, want nil for a max_output_tokens truncation", err)
	}
	if resp.FinishReason != "length" {
		t.Errorf("FinishReason = %q, want %q", resp.FinishReason, "length")
	}
	if resp.Content != "The answer is" {
		t.Errorf("Content = %q, want the partial answer", resp.Content)
	}
}

func TestCodexProviderChatSurfacesIncompleteContentFilter(t *testing.T) {
	provider := newCodexStreamingProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeCodexEvent(w, "response.incomplete", `{"type":"response.incomplete","response":{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[]}}`)
	})

	_, err := provider.Chat(t.Context(), []Message{{Role: "user", Content: "hi"}}, nil, "gpt-5.2", nil)
	if err == nil {
		t.Fatal("Chat() error = nil, want an error for a content_filter incomplete response")
	}
	if !strings.Contains(err.Error(), "content_filter") {
		t.Errorf("error = %q, want it to name the incomplete reason %q", err.Error(), "content_filter")
	}
}
