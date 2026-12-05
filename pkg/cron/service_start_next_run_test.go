package cron

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func seedStartStore(t *testing.T, jobs ...CronJob) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "jobs.json")
	data, err := json.Marshal(CronStore{Version: 1, Jobs: jobs})
	if err != nil {
		t.Fatalf("marshal seed store: %v", err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatalf("write seed store: %v", err)
	}
	return path
}

func everyStartJob(id string, everyMS int64, next *int64) CronJob {
	return CronJob{
		ID:       id,
		Name:     id,
		Enabled:  true,
		Schedule: CronSchedule{Kind: "every", EveryMS: &everyMS},
		Payload:  CronPayload{Kind: "agent_turn", Message: "tick"},
		State:    CronJobState{NextRunAtMS: next},
	}
}

func TestStartKeepsPersistedNextRunOfEveryJob(t *testing.T) {
	now := time.Now().UnixMilli()
	dueIn := now + 3000
	every := int64(3600_000)
	path := seedStartStore(t, everyStartJob("e1", every, &dueIn))

	cs := NewCronService(path, func(*CronJob) (string, error) { return "", nil })
	if err := cs.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer cs.Stop()

	got := cs.GetJob("e1")
	if got.State.NextRunAtMS == nil {
		t.Fatal("NextRunAtMS = nil after Start")
	}
	if *got.State.NextRunAtMS != dueIn {
		t.Errorf("NextRunAtMS = now+%dms, want the persisted now+%dms (restart must not postpone the run)",
			*got.State.NextRunAtMS-time.Now().UnixMilli(), dueIn-now)
	}
}

func TestStartRecomputesOverdueEveryJobWithoutBurst(t *testing.T) {
	now := time.Now().UnixMilli()
	overdue := now - 5*60*1000
	every := int64(3600_000)
	path := seedStartStore(t, everyStartJob("e2", every, &overdue))

	cs := NewCronService(path, func(*CronJob) (string, error) { return "", nil })
	if err := cs.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer cs.Stop()

	assertNextRunNear(t, cs.GetJob("e2").State.NextRunAtMS, time.Now().UnixMilli()+every, scheduleToleranceMS, "overdue every job")
}

func TestStartSchedulesEveryJobWithoutNextRun(t *testing.T) {
	every := int64(600_000)
	path := seedStartStore(t, everyStartJob("e3", every, nil))

	cs := NewCronService(path, func(*CronJob) (string, error) { return "", nil })
	if err := cs.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer cs.Stop()

	assertNextRunNear(t, cs.GetJob("e3").State.NextRunAtMS, time.Now().UnixMilli()+every, scheduleToleranceMS, "every job without a next run")
}

func TestStartKeepsFutureAtJobTime(t *testing.T) {
	now := time.Now().UnixMilli()
	at := now + 3600_000
	path := seedStartStore(t, CronJob{
		ID:       "at1",
		Name:     "at1",
		Enabled:  true,
		Schedule: CronSchedule{Kind: "at", AtMS: &at},
		Payload:  CronPayload{Kind: "agent_turn", Message: "once"},
		State:    CronJobState{NextRunAtMS: &at},
	})

	cs := NewCronService(path, func(*CronJob) (string, error) { return "", nil })
	if err := cs.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer cs.Stop()

	got := cs.GetJob("at1")
	if got.State.NextRunAtMS == nil || *got.State.NextRunAtMS != at {
		t.Errorf("NextRunAtMS = %v, want the scheduled at time %d", got.State.NextRunAtMS, at)
	}
}
