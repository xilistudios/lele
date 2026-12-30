package main

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/agent"
	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/providers"
)

type cronE2EMockProvider struct {
	mu       sync.Mutex
	response string
	calls    int
	seen     []string
}

func (m *cronE2EMockProvider) Chat(_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	for _, msg := range messages {
		if msg.Role == "user" {
			m.seen = append(m.seen, msg.Content)
		}
	}
	return &providers.LLMResponse{Content: m.response, ToolCalls: []providers.ToolCall{}}, nil
}

func (m *cronE2EMockProvider) GetDefaultModel() string { return "cron-e2e-mock" }

func (m *cronE2EMockProvider) saw(content string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, seen := range m.seen {
		if strings.Contains(seen, content) {
			return true
		}
	}
	return false
}

func TestCronToolE2E_AddPersistsAndFiresResumingSession(t *testing.T) {
	leleDir := t.TempDir()
	t.Setenv("LELE_CONFIG_DIR", leleDir)

	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = filepath.Join(leleDir, "workspace")
	cfg.Agents.Defaults.Model = "test-model"
	cfg.Providers = &config.ProvidersConfig{
		Anthropic: config.ProviderConfig{APIKey: "test-key"},
	}

	s, cleanup, err := openSharedStore(filepath.Join(leleDir, "lele.db"), "cron-e2e-test")
	if err != nil {
		t.Fatalf("openSharedStore: %v", err)
	}
	defer cleanup()

	msgBus := bus.NewMessageBus()
	loop := agent.NewAgentLoopWithStore(cfg, msgBus, s)
	defer loop.Stop()

	mock := &cronE2EMockProvider{response: "CRON-E2E-RESPONSE"}
	if def := loop.GetDefaultAgent(); def == nil {
		t.Fatal("no default agent")
	} else {
		def.Provider = mock
	}

	cs, cronTool := registerCronTool(loop, cfg)
	defer cs.Stop()

	const (
		sessionKey = "native:e2e-chat-1"
		chatID     = "e2e-chat-1"
		channel    = "native"
	)

	if _, err := loop.GetProvidable().ProcessDirect(context.Background(), "seed message", sessionKey); err != nil {
		t.Fatalf("seed ProcessDirect: %v", err)
	}
	if !loop.SessionManager().SessionExists(sessionKey) {
		t.Fatal("seeded session was not created")
	}
	seedHistory := len(loop.SessionManager().GetHistory(sessionKey))
	if seedHistory < 2 {
		t.Fatalf("seeded history = %d messages, want user + assistant", seedHistory)
	}

	cronTool.SetSessionContext(channel, chatID, sessionKey)
	res := cronTool.Execute(context.Background(), map[string]interface{}{
		"action":     "add",
		"message":    "CRON-E2E-PROMPT",
		"at_seconds": float64(1),
		"deliver":    false,
	})
	if res.IsError {
		t.Fatalf("cron add via tool failed: %s", res.ForLLM)
	}

	var jobID string
	for _, job := range cs.ListJobs(true) {
		if job.Payload.Message == "CRON-E2E-PROMPT" {
			jobID = job.ID
			if job.Scope != "session" || job.Payload.SessionKey != sessionKey {
				t.Fatalf("job scope/session = %q/%q, want session/%q", job.Scope, job.Payload.SessionKey, sessionKey)
			}
			if job.Schedule.Kind != "at" || job.State.NextRunAtMS == nil {
				t.Fatalf("job schedule/nextRun = %+v/%v, want at with next run", job.Schedule, job.State.NextRunAtMS)
			}
		}
	}
	if jobID == "" {
		t.Fatal("added job not found in CronService")
	}
	if _, found, err := s.Cron().GetCronJob(jobID); err != nil || !found {
		t.Fatalf("job %s not persisted in SQLite (found=%v err=%v)", jobID, found, err)
	}

	if err := cs.Start(); err != nil {
		t.Fatalf("CronService.Start: %v", err)
	}

	deadline := time.Now().Add(15 * time.Second)
	var delivered, notified bool
	for time.Now().Before(deadline) && !(delivered && notified) {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		msg, ok := msgBus.SubscribeOutbound(ctx)
		cancel()
		if !ok {
			continue
		}
		if msg.Channel == channel && msg.ChatID == chatID && msg.Content == mock.response {
			delivered = true
		}
		if msg.Channel == channel && msg.ChatID == chatID && strings.Contains(msg.Content, "Cron job") && strings.Contains(msg.Content, "completed") {
			notified = true
		}
	}
	if !delivered {
		t.Fatal("assistant response was not delivered to the session channel/chat")
	}
	if !notified {
		t.Fatal("no completion notification was published for the session-scoped job")
	}

	for time.Now().Before(deadline) {
		history := loop.SessionManager().GetHistory(sessionKey)
		if len(history) > seedHistory && mock.saw("CRON-E2E-PROMPT") {
			foundPrompt, foundResponse := false, false
			for _, msg := range history {
				if msg.Role == "user" && strings.Contains(msg.Content, "CRON-E2E-PROMPT") {
					foundPrompt = true
				}
				if msg.Role == "assistant" && strings.Contains(msg.Content, mock.response) {
					foundResponse = true
				}
			}
			if foundPrompt && foundResponse {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	history := loop.SessionManager().GetHistory(sessionKey)
	if len(history) <= seedHistory {
		t.Fatalf("session history did not grow after cron fire: %d -> %d", seedHistory, len(history))
	}
	if !mock.saw("CRON-E2E-PROMPT") {
		t.Fatal("LLM never saw the cron prompt; the session was not resumed with it")
	}

	fired := false
	for time.Now().Before(deadline) {
		if cs.GetJob(jobID) == nil {
			fired = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !fired {
		t.Fatal("one-time job was not removed after firing")
	}
	if _, found, err := s.Cron().GetCronJob(jobID); err != nil || found {
		t.Fatalf("one-time job %s still in SQLite after firing (found=%v err=%v)", jobID, found, err)
	}
}

func TestCronToolE2E_DeliverPublishesMessageWithoutLLM(t *testing.T) {
	leleDir := t.TempDir()
	t.Setenv("LELE_CONFIG_DIR", leleDir)

	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = filepath.Join(leleDir, "workspace")
	cfg.Agents.Defaults.Model = "test-model"
	cfg.Providers = &config.ProvidersConfig{
		Anthropic: config.ProviderConfig{APIKey: "test-key"},
	}

	s, cleanup, err := openSharedStore(filepath.Join(leleDir, "lele.db"), "cron-e2e-deliver-test")
	if err != nil {
		t.Fatalf("openSharedStore: %v", err)
	}
	defer cleanup()

	msgBus := bus.NewMessageBus()
	loop := agent.NewAgentLoopWithStore(cfg, msgBus, s)
	defer loop.Stop()

	mock := &cronE2EMockProvider{response: "CRON-E2E-RESPONSE"}
	if def := loop.GetDefaultAgent(); def == nil {
		t.Fatal("no default agent")
	} else {
		def.Provider = mock
	}

	cs, cronTool := registerCronTool(loop, cfg)
	defer cs.Stop()

	const (
		sessionKey = "native:e2e-deliver-chat"
		chatID     = "e2e-deliver-chat"
		channel    = "native"
	)

	cronTool.SetSessionContext(channel, chatID, sessionKey)
	res := cronTool.Execute(context.Background(), map[string]interface{}{
		"action":     "add",
		"message":    "CRON-E2E-DELIVERY",
		"at_seconds": float64(1),
		"deliver":    true,
	})
	if res.IsError {
		t.Fatalf("cron add via tool failed: %s", res.ForLLM)
	}

	if err := cs.Start(); err != nil {
		t.Fatalf("CronService.Start: %v", err)
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		msg, ok := msgBus.SubscribeOutbound(ctx)
		cancel()
		if !ok {
			continue
		}
		if msg.Channel == channel && msg.ChatID == chatID && msg.Content == "CRON-E2E-DELIVERY" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("deliver job did not publish its message")
		}
	}
	mock.mu.Lock()
	calls := mock.calls
	mock.mu.Unlock()
	if calls != 0 {
		t.Fatalf("deliver job invoked the LLM %d times, want 0 (direct publish only)", calls)
	}
}
