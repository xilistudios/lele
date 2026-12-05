package agent

import (
	"context"
	"os"
	"testing"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/providers"
)

type closeCountingLLMProvider struct {
	closed int
	calls  int
}

func (p *closeCountingLLMProvider) Chat(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, options map[string]interface{}) (*providers.LLMResponse, error) {
	p.calls++
	return &providers.LLMResponse{Content: "ok", FinishReason: "stop"}, nil
}

func (p *closeCountingLLMProvider) GetDefaultModel() string { return "counting-model" }

func (p *closeCountingLLMProvider) Close() { p.closed++ }

func newProviderCloseTestLoop(t *testing.T) *AgentLoop {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "provider-close-test-*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(tmpDir) })
	t.Setenv("LELE_CONFIG_DIR", tmpDir)

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Workspace:         tmpDir,
				Model:             "test-model",
				MaxTokens:         1024,
				MaxToolIterations: 1,
			},
		},
	}
	return NewAgentLoop(cfg, bus.NewMessageBus())
}

func TestCallWithFallbackClosesTheProviderItCreatesPerAttempt(t *testing.T) {
	al := newProviderCloseTestLoop(t)

	created := 0
	instances := make([]*closeCountingLLMProvider, 0, 2)
	stub := func(cfg *config.Config, providerName string) (providers.LLMProvider, error) {
		created++
		instance := &closeCountingLLMProvider{}
		instances = append(instances, instance)
		return instance, nil
	}
	original := createProviderForCandidate
	createProviderForCandidate = stub
	t.Cleanup(func() { createProviderForCandidate = original })

	caller := newLLMCaller(al)
	for i := 0; i < 2; i++ {
		_, err := caller.callWithFallback(llmCallOptions{
			ctx:        context.Background(),
			agent:      &AgentInstance{ID: "test", Model: "test-model", MaxTokens: 1024},
			messages:   []providers.Message{{Role: "user", Content: "hi"}},
			model:      "counting-model",
			candidates: []providers.FallbackCandidate{{Provider: "counting", Model: "counting-model"}},
			sessionKey: "test:session",
		}, map[string]interface{}{})
		if err != nil {
			t.Fatalf("callWithFallback() #%d error = %v", i+1, err)
		}
	}

	if created != 2 {
		t.Fatalf("providers created = %d, want 1 per request", created)
	}
	for i, instance := range instances {
		if instance.calls != 1 {
			t.Errorf("provider #%d Chat() calls = %d, want 1", i+1, instance.calls)
		}
		if instance.closed != 1 {
			t.Errorf("provider #%d Close() calls = %d, want 1: the per-attempt provider must not be dropped open", i+1, instance.closed)
		}
	}
}

func TestCallClosesTheProviderItCreatesForAModelOverride(t *testing.T) {
	al := newProviderCloseTestLoop(t)

	instance := &closeCountingLLMProvider{}
	original := createProviderForCandidate
	createProviderForCandidate = func(cfg *config.Config, providerName string) (providers.LLMProvider, error) {
		return instance, nil
	}
	t.Cleanup(func() { createProviderForCandidate = original })

	primary := &closeCountingLLMProvider{}
	caller := newLLMCaller(al)
	_, err := caller.call(llmCallOptions{
		ctx:      context.Background(),
		agent:    &AgentInstance{ID: "test", Model: "test-model", Provider: primary, MaxTokens: 1024},
		messages: []providers.Message{{Role: "user", Content: "hi"}},
		model:    "other:counting-model",
	})
	if err != nil {
		t.Fatalf("call() error = %v", err)
	}

	if instance.calls != 1 {
		t.Fatalf("override provider Chat() calls = %d, want 1", instance.calls)
	}
	if instance.closed != 1 {
		t.Errorf("override provider Close() calls = %d, want 1", instance.closed)
	}
	if primary.closed != 0 {
		t.Errorf("agent provider Close() calls = %d, want 0: the shared agent provider is never closed by a call", primary.closed)
	}
}
