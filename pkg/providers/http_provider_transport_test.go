package providers

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/xilistudios/lele/pkg/config"
)

func newConnectionCountingChatServer(t *testing.T) (*httptest.Server, *int32) {
	t.Helper()

	var connections int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"choices": []map[string]interface{}{
				{"message": map[string]interface{}{"role": "assistant", "content": "ok"}, "finish_reason": "stop"},
			},
			"usage": map[string]interface{}{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
		})
	}))
	server.Config.ConnState = func(conn net.Conn, state http.ConnState) {
		if state == http.StateNew {
			atomic.AddInt32(&connections, 1)
		}
	}
	server.Start()
	t.Cleanup(server.Close)
	return server, &connections
}

func TestFallbackAttemptsReuseOneTransport(t *testing.T) {
	server, connections := newConnectionCountingChatServer(t)

	cfg := config.DefaultConfig()
	cfg.Providers.Named = map[string]config.NamedProviderConfig{
		"gw": {
			Type: "openai",
			ProviderConfig: config.ProviderConfig{
				APIKey:  "key",
				APIBase: server.URL,
			},
		},
	}

	for attempt := 0; attempt < 3; attempt++ {
		provider, err := CreateProviderForCandidate(cfg, "gw")
		if err != nil {
			t.Fatalf("CreateProviderForCandidate() #%d error = %v", attempt+1, err)
		}
		response, err := ChatIdle(context.Background(), provider, []Message{{Role: "user", Content: "hi"}}, nil, "test-model", nil)
		if err != nil {
			t.Fatalf("ChatIdle() #%d error = %v", attempt+1, err)
		}
		if response.Content != "ok" {
			t.Fatalf("content = %q, want %q", response.Content, "ok")
		}
	}

	if got := atomic.LoadInt32(connections); got != 1 {
		t.Fatalf("TCP connections = %d over 3 provider instances, want 1: each fallback attempt must reuse the shared connection pool", got)
	}
}
