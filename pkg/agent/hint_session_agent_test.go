package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/providers"
	"github.com/xilistudios/lele/pkg/store"
)

type hintAgentFixture struct {
	loop     *AgentLoop
	main     *llmRunnerMockLLMProvider
	reviewer *llmRunnerMockLLMProvider
	dbPath   string
}

func hintAgentConfig(t *testing.T) *config.Config {
	t.Helper()
	workspace := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", workspace, err)
	}
	return &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Workspace:         workspace,
				Model:             "main-model",
				Provider:          "test",
				MaxTokens:         4096,
				MaxToolIterations: 10,
			},
			List: []config.AgentConfig{
				{ID: "main", Default: true},
				{ID: "reviewer"},
			},
		},
		Bindings: []config.AgentBinding{
			{AgentID: "reviewer", Match: config.BindingMatch{Channel: "cli"}},
		},
		Providers: &config.ProvidersConfig{
			Named: map[string]config.NamedProviderConfig{
				"test": {
					ProviderConfig: config.ProviderConfig{APIKey: "test-key"},
					Models: map[string]config.ProviderModelConfig{
						"main-model":   {Model: "main-model"},
						"review-model": {Model: "review-model"},
						"custom-model": {Model: "custom-model"},
					},
				},
			},
		},
	}
}

func attachHintProviders(t *testing.T, al *AgentLoop) (*llmRunnerMockLLMProvider, *llmRunnerMockLLMProvider) {
	t.Helper()
	mainProvider := &llmRunnerMockLLMProvider{
		response:    &providers.LLMResponse{Content: "from-main", ToolCalls: []providers.ToolCall{}},
		callHistory: []providers.Message{},
	}
	reviewerProvider := &llmRunnerMockLLMProvider{
		response:    &providers.LLMResponse{Content: "from-reviewer", ToolCalls: []providers.ToolCall{}},
		callHistory: []providers.Message{},
	}
	for id, provider := range map[string]*llmRunnerMockLLMProvider{"main": mainProvider, "reviewer": reviewerProvider} {
		agent, ok := al.registry.GetAgent(id)
		if !ok || agent == nil {
			t.Fatalf("agent %q missing from the registry", id)
		}
		agent.Provider = provider
		agent.Candidates = nil
	}
	return mainProvider, reviewerProvider
}

func newHintAgentFixture(t *testing.T) *hintAgentFixture {
	t.Helper()
	leleDir := filepath.Join(t.TempDir(), "lele")
	if err := os.MkdirAll(leleDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", leleDir, err)
	}
	t.Setenv("LELE_CONFIG_DIR", leleDir)
	cfg := hintAgentConfig(t)
	al := NewAgentLoop(cfg, bus.NewMessageBus())
	t.Cleanup(func() { al.Stop() })
	mainProvider, reviewerProvider := attachHintProviders(t, al)
	return &hintAgentFixture{
		loop:     al,
		main:     mainProvider,
		reviewer: reviewerProvider,
		dbPath:   filepath.Join(leleDir, "lele.db"),
	}
}

func (f *hintAgentFixture) serveCLITurn(t *testing.T, sessionKey string) {
	t.Helper()
	msg := bus.InboundMessage{
		Channel:    "cli",
		SenderID:   "cli-user",
		ChatID:     "cli:default",
		SessionKey: sessionKey,
		Content:    "hello",
		Metadata:   map[string]string{},
	}
	if _, err := f.loop.messageProcessor.processMessage(context.Background(), msg); err != nil {
		t.Fatalf("processMessage(%s): %v", sessionKey, err)
	}
}

func (f *hintAgentFixture) assertServedBy(t *testing.T, wantServing string) {
	t.Helper()
	if wantServing == "main" {
		if f.main.callCount == 0 {
			t.Error("the main agent never served the turn")
		}
		if f.reviewer.callCount != 0 {
			t.Errorf("the reviewer agent served %d turn(s), want 0: the explicit agent selection must win over the route binding", f.reviewer.callCount)
		}
		return
	}
	if f.reviewer.callCount == 0 {
		t.Error("the reviewer agent never served the turn")
	}
	if f.main.callCount != 0 {
		t.Errorf("the main agent served %d turn(s), want 0", f.main.callCount)
	}
}

func TestPinSessionAgent_ExplicitSelectionPinsTheSession(t *testing.T) {
	tests := []struct {
		name           string
		pin            string
		selectedModel  string
		explicit       string
		wantAgent      string
		wantServing    string
		wantModelAfter string
	}{
		{
			name:        "a pin of the default agent beats the route binding",
			explicit:    "main",
			wantAgent:   "main",
			wantServing: "main",
		},
		{
			name:        "a pin on an unpinned session selects the requested agent",
			explicit:    "reviewer",
			wantAgent:   "reviewer",
			wantServing: "reviewer",
		},
		{
			name:           "a pin equal to the existing pin keeps the session model",
			pin:            "reviewer",
			selectedModel:  "custom-model",
			explicit:       "reviewer",
			wantAgent:      "reviewer",
			wantServing:    "reviewer",
			wantModelAfter: "test:custom-model",
		},
		{
			name:           "a pin different from the existing pin re-pins and keeps the session model",
			pin:            "reviewer",
			selectedModel:  "custom-model",
			explicit:       "main",
			wantAgent:      "main",
			wantServing:    "main",
			wantModelAfter: "test:custom-model",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newHintAgentFixture(t)
			sessionKey := "cli:pinned"
			prov := f.loop.GetProvidable()

			if tt.pin != "" {
				prov.SetSessionAgent(sessionKey, tt.pin)
				if got := prov.GetSessionAgent(sessionKey); got != tt.pin {
					t.Fatalf("session agent before the pin = %q, want the requested pin %q", got, tt.pin)
				}
			}
			if tt.selectedModel != "" {
				prov.SetSessionModel(sessionKey, tt.selectedModel)
			}

			prov.PinSessionAgent(sessionKey, tt.explicit)

			if got := prov.GetSessionAgent(sessionKey); got != tt.wantAgent {
				t.Errorf("session agent after the pin = %q, want %q", got, tt.wantAgent)
			}
			if id, pinned := f.loop.sessionAgentOverride(sessionKey); !pinned || id != tt.wantAgent {
				t.Errorf("session override after the pin = (%q,%v), want (%q,true)", id, pinned, tt.wantAgent)
			}
			if tt.wantModelAfter != "" {
				if got := prov.GetSessionModel(sessionKey); got != tt.wantModelAfter {
					t.Errorf("session model after the pin = %q, want %q", got, tt.wantModelAfter)
				}
			}

			f.serveCLITurn(t, sessionKey)
			f.assertServedBy(t, tt.wantServing)
		})
	}
}

func TestHintSessionAgent_RoutingHintDoesNotPinARedundantAgent(t *testing.T) {
	tests := []struct {
		name           string
		pin            string
		selectedModel  string
		hint           string
		wantAgent      string
		wantPinned     bool
		wantServing    string
		wantModelAfter string
	}{
		{
			name:           "a hint of the reported default agent leaves the route in charge",
			selectedModel:  "custom-model",
			hint:           "main",
			wantAgent:      "main",
			wantPinned:     false,
			wantServing:    "reviewer",
			wantModelAfter: "test:custom-model",
		},
		{
			name:        "a hint of another agent binds the session to it",
			hint:        "reviewer",
			wantAgent:   "reviewer",
			wantPinned:  true,
			wantServing: "reviewer",
		},
		{
			name:           "a hint different from the existing pin re-pins and keeps the session model",
			pin:            "reviewer",
			selectedModel:  "custom-model",
			hint:           "main",
			wantAgent:      "main",
			wantPinned:     true,
			wantServing:    "main",
			wantModelAfter: "test:custom-model",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newHintAgentFixture(t)
			sessionKey := "cli:hinted"
			prov := f.loop.GetProvidable()

			if tt.pin != "" {
				prov.SetSessionAgent(sessionKey, tt.pin)
			}
			if tt.selectedModel != "" {
				prov.SetSessionModel(sessionKey, tt.selectedModel)
			}

			prov.HintSessionAgent(sessionKey, tt.hint)

			if got := prov.GetSessionAgent(sessionKey); got != tt.wantAgent {
				t.Errorf("session agent after the hint = %q, want %q", got, tt.wantAgent)
			}
			if id, pinned := f.loop.sessionAgentOverride(sessionKey); pinned != tt.wantPinned {
				t.Errorf("session override after the hint = (%q,%v), want pinned=%v", id, pinned, tt.wantPinned)
			}
			if tt.wantModelAfter != "" {
				if got := prov.GetSessionModel(sessionKey); got != tt.wantModelAfter {
					t.Errorf("session model after the hint = %q, want %q", got, tt.wantModelAfter)
				}
			}

			f.serveCLITurn(t, sessionKey)
			f.assertServedBy(t, tt.wantServing)
		})
	}
}

func TestPinSessionAgent_KeepsModelPersistedByAPreviousRun(t *testing.T) {
	leleDir := filepath.Join(t.TempDir(), "lele")
	if err := os.MkdirAll(leleDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", leleDir, err)
	}
	t.Setenv("LELE_CONFIG_DIR", leleDir)
	cfg := hintAgentConfig(t)
	dbPath := filepath.Join(leleDir, "lele.db")

	first := NewAgentLoop(cfg, bus.NewMessageBus())
	first.GetProvidable().SetSessionModel("cli:restarted", "custom-model")
	first.Stop()

	reopened, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open(%s): %v", dbPath, err)
	}
	t.Cleanup(func() { reopened.Close() })

	second := NewAgentLoopWithStore(cfg, bus.NewMessageBus(), reopened)
	t.Cleanup(func() { second.Stop() })

	second.GetProvidable().PinSessionAgent("cli:restarted", "main")

	if got := second.GetProvidable().GetSessionModel("cli:restarted"); got != "test:custom-model" {
		t.Errorf("session model after the pin = %q, want the model picked in the previous run", got)
	}
}
