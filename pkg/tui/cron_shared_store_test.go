package tui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/xilistudios/lele/pkg/agent"
	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/cron"
	"github.com/xilistudios/lele/pkg/store"
	"github.com/xilistudios/lele/pkg/tui/i18n"
)

func newCronStoreModel(t *testing.T) (*Model, *store.Store, string) {
	t.Helper()

	tmp := t.TempDir()
	t.Setenv("LELE_CONFIG_DIR", tmp)

	cfg := &config.Config{
		Language: "en",
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Workspace:         tmp,
				Model:             "test-model",
				MaxTokens:         4096,
				MaxToolIterations: 10,
			},
		},
		Providers: &config.ProvidersConfig{},
	}
	if err := config.SaveConfig(filepath.Join(tmp, "config.json"), cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	s, err := store.Open(filepath.Join(tmp, "lele.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	agentLoop := agent.NewAgentLoopWithStore(cfg, bus.NewMessageBus(), s)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go agentLoop.Run(ctx)

	sessionMgr := agentLoop.SessionManager()
	if sessionMgr == nil {
		t.Fatal("session manager not initialized")
	}

	m := NewModel(cfg, agentLoop, sessionMgr)
	m.onboardingActive = false
	m.width, m.height = 100, 40
	return m, s, tmp
}

func newStoreBoundCronService(t *testing.T, s *store.Store, jsonPath string) *cron.CronService {
	t.Helper()

	cs := cron.NewCronService(jsonPath, nil)
	if err := cs.SetStore(s.Cron()); err != nil {
		t.Fatalf("SetStore: %v", err)
	}
	return cs
}

func TestCronModalListsJobsFromSharedStore(t *testing.T) {
	m, s, tmp := newCronStoreModel(t)

	gateway := newStoreBoundCronService(t, s, filepath.Join(tmp, "cron", "jobs.json"))
	if _, err := gateway.AddJob("gateway-job", cron.CronSchedule{Kind: "every"}, "hello", true, "", ""); err != nil {
		t.Fatalf("gateway AddJob: %v", err)
	}

	m.loadCronJobs()

	if len(m.modalItems) != 1 || !strings.Contains(m.modalItems[0], "gateway-job") {
		t.Fatalf("cron modal items = %q, want the job created by the gateway", m.modalItems)
	}
	if len(m.cronModalKeys) != 1 {
		t.Fatalf("cron modal keys = %q, want one key", m.cronModalKeys)
	}
}

func TestCronModalActionsReachSharedStore(t *testing.T) {
	m, s, tmp := newCronStoreModel(t)
	jsonPath := filepath.Join(tmp, "cron", "jobs.json")

	seed := newStoreBoundCronService(t, s, jsonPath)
	if _, err := seed.AddJob("seed-job", cron.CronSchedule{Kind: "every"}, "seed", true, "", ""); err != nil {
		t.Fatalf("seed AddJob: %v", err)
	}

	job, err := m.cronService.AddJob("tui-job", cron.CronSchedule{Kind: "every"}, "hello", true, "", "")
	if err != nil {
		t.Fatalf("TUI AddJob: %v", err)
	}

	reader := newStoreBoundCronService(t, s, jsonPath)
	if got := reader.GetJob(job.ID); got == nil {
		t.Fatalf("job %s created in the TUI is not in the shared store", job.ID)
	}

	m.cronService.EnableJob(job.ID, false)

	reader = newStoreBoundCronService(t, s, jsonPath)
	if got := reader.GetJob(job.ID); got == nil || got.Enabled {
		t.Fatalf("job %s in the shared store = %+v, want it disabled", job.ID, got)
	}

	m.cronService.RemoveJob(job.ID)

	reader = newStoreBoundCronService(t, s, jsonPath)
	if got := reader.GetJob(job.ID); got != nil {
		t.Fatalf("job %s still in the shared store after RemoveJob", job.ID)
	}
}

func TestCronDetailDoesNotOfferRunNow(t *testing.T) {
	m, _, _ := newCronStoreModel(t)

	job, err := m.cronService.AddJob("no-run", cron.CronSchedule{Kind: "every"}, "hello", true, "", "")
	if err != nil {
		t.Fatalf("AddJob: %v", err)
	}

	m.modalMode = ModalCron
	m.cronDetailMode = true
	m.cronDetailJobID = job.ID
	m.modalSelectedIdx = 0

	view := m.renderCronDetail()
	if strings.Contains(view, "R: run now") {
		t.Fatalf("cron detail still advertises the run-now key:\n%s", view)
	}
	if hint := i18n.T("tui.cronRunNotAvailable"); !strings.Contains(view, hint) {
		t.Fatalf("cron detail does not explain why run-now is missing (want %q):\n%s", hint, view)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})

	after := m.cronService.GetJob(job.ID)
	if after == nil {
		t.Fatal("job disappeared")
	}
	if after.State.LastRunAtMS != nil || after.State.LastStatus != "" {
		t.Fatalf("pressing r recorded a run: lastRunAtMS=%v lastStatus=%q", after.State.LastRunAtMS, after.State.LastStatus)
	}
}
