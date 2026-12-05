package agent

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
)

func newReloadRaceLoop(t *testing.T) (*AgentLoop, *config.Config, *config.Config) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("LELE_CONFIG_DIR", tmpDir)

	defaults := config.AgentDefaults{
		Workspace:         tmpDir,
		Model:             "test-model",
		MaxTokens:         4096,
		MaxToolIterations: 10,
	}
	oneAgent := &config.Config{Agents: config.AgentsConfig{Defaults: defaults}}
	twoAgents := &config.Config{Agents: config.AgentsConfig{
		Defaults: defaults,
		List: []config.AgentConfig{
			{ID: "main", Default: true},
			{ID: "helper"},
		},
	}}

	al := NewAgentLoop(oneAgent, bus.NewMessageBus())
	t.Cleanup(al.Stop)
	return al, oneAgent, twoAgents
}

func TestGetSubagentsReturnsSnapshot(t *testing.T) {
	al, _, _ := newReloadRaceLoop(t)

	live := al.toolCoordinator.GetSubagents()
	if len(live) == 0 {
		t.Fatal("no subagent managers registered")
	}
	for agentID := range live {
		delete(live, agentID)
	}

	if len(al.toolCoordinator.GetSubagents()) == 0 {
		t.Fatal("GetSubagents returned the live map; callers can corrupt coordinator state")
	}
}

func TestGetBgManagersReturnsSnapshot(t *testing.T) {
	al, _, _ := newReloadRaceLoop(t)

	live := al.toolCoordinator.(*toolCoordinatorImpl).GetBgManagers()
	if len(live) == 0 {
		t.Fatal("no background managers registered")
	}
	for agentID := range live {
		delete(live, agentID)
	}

	if len(al.toolCoordinator.(*toolCoordinatorImpl).GetBgManagers()) == 0 {
		t.Fatal("GetBgManagers returned the live map; callers can corrupt coordinator state")
	}
}

func TestReloadRegistryWithConcurrentReaders(t *testing.T) {
	al, oneAgent, twoAgents := newReloadRaceLoop(t)

	var stop atomic.Bool
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				_ = al.toolCoordinator.snapshotRunningSubagents("telegram:1")
				_ = al.toolCoordinator.listRunningSubagentTasks()
				for _, manager := range al.toolCoordinator.GetSubagents() {
					_ = manager.ListTasks()
				}
				_ = al.toolCoordinator.renderSubagentLedgerDigest("main", "telegram:1")
			}
		}()
	}

	deadline := time.Now().Add(750 * time.Millisecond)
	for time.Now().Before(deadline) {
		al.ReloadRegistry(twoAgents)
		al.ReloadRegistry(oneAgent)
	}
	stop.Store(true)
	wg.Wait()

	al.ReloadRegistry(twoAgents)
	managers := al.toolCoordinator.GetSubagents()
	if _, ok := managers["main"]; !ok {
		t.Fatal("default agent manager missing after concurrent reloads")
	}
	if _, ok := managers["helper"]; !ok {
		t.Fatal("reloaded agent manager missing after concurrent reloads")
	}
	if got := len(al.toolCoordinator.(*toolCoordinatorImpl).GetBgManagers()); got != len(twoAgents.Agents.List) {
		t.Fatalf("background managers after reload = %d, want %d", got, len(twoAgents.Agents.List))
	}
}
