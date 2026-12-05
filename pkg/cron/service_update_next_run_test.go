package cron

import (
	"testing"
	"time"
)

const scheduleToleranceMS = 5000

func newUpdateTestService(t *testing.T) *CronService {
	t.Helper()
	return NewCronService(t.TempDir()+"/jobs.json", nil)
}

func addUpdateTestJob(t *testing.T, cs *CronService, schedule CronSchedule) *CronJob {
	t.Helper()
	job, err := cs.AddJobWithOptions("job", schedule, "hello", false, "native", "chat-1", "session", "native:chat-1")
	if err != nil {
		t.Fatalf("AddJobWithOptions: %v", err)
	}
	return job
}

func assertNextRunNear(t *testing.T, next *int64, want int64, toleranceMS int64, label string) {
	t.Helper()
	if next == nil {
		t.Fatalf("%s: NextRunAtMS = nil, want now+%dms", label, want-time.Now().UnixMilli())
	}
	if delta := *next - want; delta > toleranceMS || delta < -toleranceMS {
		t.Fatalf("%s: NextRunAtMS = now+%dms, want now+%dms (+-%dms)", label, *next-time.Now().UnixMilli(), want-time.Now().UnixMilli(), toleranceMS)
	}
}

func TestUpdateJobRecomputesNextRunForRescheduledAtJob(t *testing.T) {
	cs := newUpdateTestService(t)
	now := time.Now().UnixMilli()
	oldAt := now + 3600_000
	job := addUpdateTestJob(t, cs, CronSchedule{Kind: "at", AtMS: &oldAt})

	newAt := now + 7200_000
	edited := cs.GetJob(job.ID)
	edited.Schedule = CronSchedule{Kind: "at", AtMS: &newAt}
	if err := cs.UpdateJob(edited); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	got := cs.GetJob(job.ID)
	if got.State.NextRunAtMS == nil {
		t.Fatal("NextRunAtMS = nil after rescheduling an enabled job")
	}
	if *got.State.NextRunAtMS != newAt {
		t.Errorf("NextRunAtMS = now+%dms, want the edited at time now+%dms", *got.State.NextRunAtMS-now, newAt-now)
	}
}

func TestUpdateJobRecomputesNextRunForRescheduledEveryJob(t *testing.T) {
	cs := newUpdateTestService(t)
	hourly := int64(3600_000)
	job := addUpdateTestJob(t, cs, CronSchedule{Kind: "every", EveryMS: &hourly})

	longer := int64(7200_000)
	edited := cs.GetJob(job.ID)
	edited.Schedule = CronSchedule{Kind: "every", EveryMS: &longer}
	if err := cs.UpdateJob(edited); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	assertNextRunNear(t, cs.GetJob(job.ID).State.NextRunAtMS, time.Now().UnixMilli()+longer, scheduleToleranceMS, "rescheduled every job")
}

func TestUpdateJobRecomputesNextRunForNewCronExpression(t *testing.T) {
	cs := newUpdateTestService(t)
	job := addUpdateTestJob(t, cs, CronSchedule{Kind: "cron", Expr: "0 9 * * *"})

	edited := cs.GetJob(job.ID)
	edited.Schedule = CronSchedule{Kind: "cron", Expr: "30 4 * * *"}
	if err := cs.UpdateJob(edited); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	got := cs.GetJob(job.ID)
	if got.State.NextRunAtMS == nil {
		t.Fatal("NextRunAtMS = nil after changing the cron expression")
	}
	next := time.UnixMilli(*got.State.NextRunAtMS)
	if next.Hour() != 4 || next.Minute() != 30 {
		t.Errorf("NextRunAtMS = %s, want the next 04:30 tick of the new expression", next.Format(time.RFC3339))
	}
	if !next.After(time.Now()) {
		t.Errorf("NextRunAtMS = %s, want a future time", next.Format(time.RFC3339))
	}
}

func TestUpdateJobKeepsNextRunWhenScheduleIsUnchanged(t *testing.T) {
	cs := newUpdateTestService(t)
	every := int64(3600_000)
	job := addUpdateTestJob(t, cs, CronSchedule{Kind: "every", EveryMS: &every})

	shifted := *cs.GetJob(job.ID).State.NextRunAtMS - 60_000
	edited := cs.GetJob(job.ID)
	edited.Name = "renamed"
	edited.State.NextRunAtMS = &shifted
	if err := cs.UpdateJob(edited); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	got := cs.GetJob(job.ID)
	if got.State.NextRunAtMS == nil {
		t.Fatalf("NextRunAtMS = nil, want the submitted value %d kept", shifted)
	}
	if *got.State.NextRunAtMS != shifted {
		t.Errorf("NextRunAtMS = %d, want the submitted value %d kept (a recompute would give now+%dms)", *got.State.NextRunAtMS, shifted, every)
	}
}

func TestUpdateJobSchedulesNextRunWhenEnablingDisabledAtJob(t *testing.T) {
	cs := newUpdateTestService(t)
	now := time.Now().UnixMilli()
	at := now + 3600_000
	job := addUpdateTestJob(t, cs, CronSchedule{Kind: "at", AtMS: &at})

	if disabled := cs.EnableJob(job.ID, false); disabled == nil || disabled.State.NextRunAtMS != nil {
		t.Fatalf("EnableJob(false) left NextRunAtMS = %v, want nil", disabled.State.NextRunAtMS)
	}

	edited := cs.GetJob(job.ID)
	edited.Enabled = true
	if err := cs.UpdateJob(edited); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	got := cs.GetJob(job.ID)
	if got.State.NextRunAtMS == nil {
		t.Fatal("NextRunAtMS = nil after enabling a job through UpdateJob")
	}
	if *got.State.NextRunAtMS != at {
		t.Errorf("NextRunAtMS = now+%dms, want the still-future at time now+%dms", *got.State.NextRunAtMS-now, at-now)
	}
}

func TestUpdateJobSchedulesNextRunWhenEnablingDisabledEveryJob(t *testing.T) {
	cs := newUpdateTestService(t)
	every := int64(600_000)
	job := addUpdateTestJob(t, cs, CronSchedule{Kind: "every", EveryMS: &every})
	cs.EnableJob(job.ID, false)

	edited := cs.GetJob(job.ID)
	edited.Enabled = true
	if err := cs.UpdateJob(edited); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	assertNextRunNear(t, cs.GetJob(job.ID).State.NextRunAtMS, time.Now().UnixMilli()+every, scheduleToleranceMS, "enabled every job")
}

func TestUpdateJobClearsNextRunWhenDisabled(t *testing.T) {
	cs := newUpdateTestService(t)
	every := int64(3600_000)
	job := addUpdateTestJob(t, cs, CronSchedule{Kind: "every", EveryMS: &every})

	edited := cs.GetJob(job.ID)
	edited.Enabled = false
	if err := cs.UpdateJob(edited); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	if got := cs.GetJob(job.ID); got.State.NextRunAtMS != nil {
		t.Errorf("NextRunAtMS = %v, want nil for a disabled job", *got.State.NextRunAtMS)
	}
}

func TestUpdateJobPersistsRecomputedNextRunToRepo(t *testing.T) {
	s := openCronTestStore(t)
	cs := NewCronService(t.TempDir()+"/jobs.json", nil)
	if err := cs.SetStore(s.Cron()); err != nil {
		t.Fatalf("SetStore: %v", err)
	}

	now := time.Now().UnixMilli()
	oldAt := now + 3600_000
	job := addUpdateTestJob(t, cs, CronSchedule{Kind: "at", AtMS: &oldAt})

	newAt := now + 7200_000
	edited := cs.GetJob(job.ID)
	edited.Schedule = CronSchedule{Kind: "at", AtMS: &newAt}
	if err := cs.UpdateJob(edited); err != nil {
		t.Fatalf("UpdateJob: %v", err)
	}

	reloaded := NewCronService(t.TempDir()+"/jobs.json", nil)
	if err := reloaded.SetStore(s.Cron()); err != nil {
		t.Fatalf("SetStore (reload): %v", err)
	}
	got := reloaded.GetJob(job.ID)
	if got == nil {
		t.Fatal("job missing after reload")
	}
	if got.State.NextRunAtMS == nil || *got.State.NextRunAtMS != newAt {
		t.Errorf("persisted NextRunAtMS = %v, want the edited at time %d", got.State.NextRunAtMS, newAt)
	}
}
