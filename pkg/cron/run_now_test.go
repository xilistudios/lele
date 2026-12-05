package cron

import (
	"path/filepath"
	"testing"
)

func TestRunJobNowWithoutHandlerReturnsError(t *testing.T) {
	cs := NewCronService(filepath.Join(t.TempDir(), "jobs.json"), nil)

	job, err := cs.AddJob("no-handler", CronSchedule{Kind: "every"}, "hello", true, "", "")
	if err != nil {
		t.Fatalf("AddJob: %v", err)
	}

	if err := cs.RunJobNow(job.ID); err == nil {
		t.Fatal("RunJobNow without a job handler = nil, want an error")
	}

	got := cs.GetJob(job.ID)
	if got == nil {
		t.Fatal("job disappeared")
	}
	if got.State.LastRunAtMS != nil || got.State.LastStatus != "" {
		t.Fatalf("RunJobNow recorded a run it never executed: lastRunAtMS=%v lastStatus=%q", got.State.LastRunAtMS, got.State.LastStatus)
	}
}

func TestRunJobNowWithHandlerRecordsSuccess(t *testing.T) {
	cs := NewCronService(filepath.Join(t.TempDir(), "jobs.json"), nil)

	job, err := cs.AddJob("with-handler", CronSchedule{Kind: "every"}, "hello", true, "", "")
	if err != nil {
		t.Fatalf("AddJob: %v", err)
	}

	var ran bool
	cs.SetOnJob(func(j *CronJob) (string, error) {
		ran = true
		if j.ID != job.ID {
			t.Errorf("handler got job %s, want %s", j.ID, job.ID)
		}
		return "done", nil
	})

	if err := cs.RunJobNow(job.ID); err != nil {
		t.Fatalf("RunJobNow: %v", err)
	}
	if !ran {
		t.Fatal("job handler was not invoked")
	}

	got := cs.GetJob(job.ID)
	if got == nil || got.State.LastRunAtMS == nil || got.State.LastStatus != "ok" {
		t.Fatalf("job state = %+v, want a recorded ok run", got)
	}
}
