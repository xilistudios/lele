package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/xilistudios/lele/pkg/agent"
	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/cron"
)

func TestRegisterCronTool_ExposesCronToolAndPersistsWithoutStore(t *testing.T) {
	leleDir := t.TempDir()
	t.Setenv("LELE_CONFIG_DIR", leleDir)

	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = filepath.Join(leleDir, "workspace")

	loop := agent.NewAgentLoopWithStore(cfg, bus.NewMessageBus(), nil)
	defer loop.Stop()

	cs, _ := registerCronTool(loop, cfg)

	names := loop.GetStartupInfo()["tools"].(map[string]interface{})["names"].([]string)
	found := false
	for _, name := range names {
		if name == "cron" {
			found = true
		}
	}
	if !found {
		t.Fatalf("cron tool not exposed in tool names %v", names)
	}

	job, err := cs.AddJob("wiring-test", cron.CronSchedule{Kind: "every", EveryMS: func() *int64 { v := int64(60000); return &v }()}, "hello", false, "", "")
	if err != nil {
		t.Fatalf("AddJob: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(cfg.WorkspacePath(), "cron", "jobs.json"))
	if err != nil {
		t.Fatalf("jobs.json not persisted: %v", err)
	}
	var store cron.CronStore
	if err := json.Unmarshal(data, &store); err != nil {
		t.Fatalf("jobs.json invalid: %v", err)
	}
	if len(store.Jobs) != 1 || store.Jobs[0].ID != job.ID {
		t.Fatalf("jobs.json = %+v, want the added job %s", store.Jobs, job.ID)
	}
}
