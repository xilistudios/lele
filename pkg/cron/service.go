package cron

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"

	"github.com/adhocore/gronx"
	"github.com/xilistudios/lele/pkg/store"
)

type CronSchedule struct {
	Kind    string `json:"kind"`
	AtMS    *int64 `json:"atMs,omitempty"`
	EveryMS *int64 `json:"everyMs,omitempty"`
	Expr    string `json:"expr,omitempty"`
	TZ      string `json:"tz,omitempty"`
}

type SpawnConfig struct {
	Task     string `json:"task"`
	Label    string `json:"label,omitempty"`
	AgentID  string `json:"agent_id,omitempty"`
	Guidance string `json:"guidance,omitempty"`
	Model    string `json:"model,omitempty"`
}

type CronPayload struct {
	Kind       string       `json:"kind"`
	Message    string       `json:"message"`
	Command    string       `json:"command,omitempty"`
	Deliver    bool         `json:"deliver"`
	Channel    string       `json:"channel,omitempty"`
	To         string       `json:"to,omitempty"`
	Spawn      *SpawnConfig `json:"spawn,omitempty"`
	SessionKey string       `json:"session_key,omitempty"`
	AgentID    string       `json:"agent_id,omitempty"`
}

type CronJobState struct {
	NextRunAtMS *int64 `json:"nextRunAtMs,omitempty"`
	LastRunAtMS *int64 `json:"lastRunAtMs,omitempty"`
	LastStatus  string `json:"lastStatus,omitempty"`
	LastError   string `json:"lastError,omitempty"`
}

type CronJob struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Enabled        bool         `json:"enabled"`
	Scope          string       `json:"scope,omitempty"`
	Schedule       CronSchedule `json:"schedule"`
	Payload        CronPayload  `json:"payload"`
	State          CronJobState `json:"state"`
	CreatedAtMS    int64        `json:"createdAtMs"`
	UpdatedAtMS    int64        `json:"updatedAtMs"`
	DeleteAfterRun bool         `json:"deleteAfterRun"`
}

type CronStore struct {
	Version int       `json:"version"`
	Jobs    []CronJob `json:"jobs"`
}

type cronPayloadWithMeta struct {
	CronPayload
	DeleteAfterRun bool `json:"delete_after_run,omitempty"`
}

type JobHandler func(job *CronJob) (string, error)

const legacyMigratedSuffix = ".migrated"

var errJobVanished = errors.New("cron: job no longer exists in the store")

type cronRevision struct {
	count      int
	maxUpdated int64
}

type CronService struct {
	storePath    string
	store        *CronStore
	repo         *store.CronRepo
	onJob        JobHandler
	mu           sync.RWMutex
	running      bool
	stopChan     chan struct{}
	gronx        *gronx.Gronx
	executing    sync.Map
	jobWg        sync.WaitGroup
	lastRevision cronRevision
}

func NewCronService(storePath string, onJob JobHandler) *CronService {
	cs := &CronService{
		storePath: storePath,
		onJob:     onJob,
		gronx:     gronx.New(),
	}
	cs.loadStore()
	return cs
}

func (cs *CronService) Start() error {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	if cs.running {
		return nil
	}

	if err := cs.loadStore(); err != nil {
		return fmt.Errorf("failed to load store: %w", err)
	}

	cs.recomputeNextRuns()
	if cs.repo == nil {
		if err := cs.saveFileUnsafe(); err != nil {
			return fmt.Errorf("failed to save store: %w", err)
		}
	}

	cs.stopChan = make(chan struct{})
	cs.running = true
	go cs.runLoop(cs.stopChan)

	return nil
}

func (cs *CronService) Stop() {
	cs.mu.Lock()
	if !cs.running {
		cs.mu.Unlock()
		return
	}

	cs.running = false
	if cs.stopChan != nil {
		close(cs.stopChan)
		cs.stopChan = nil
	}
	cs.mu.Unlock()

	const gracePeriod = 10 * time.Second
	done := make(chan struct{})
	go func() {
		cs.jobWg.Wait()
		close(done)
	}()

	select {
	case <-done:
		log.Println("[cron] all in-flight jobs drained on stop")
	case <-time.After(gracePeriod):
		log.Println("[cron] grace period expired on stop; some jobs may still be running")
	}
}

func (cs *CronService) runLoop(stopChan chan struct{}) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-stopChan:
			return
		case <-ticker.C:
			func() {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("[cron] PANIC in scheduler tick: %v\n%s", r, debug.Stack())
					}
				}()
				cs.checkJobs()
			}()
		}
	}
}

func (cs *CronService) checkJobs() {
	cs.reloadIfChanged()

	dueJobIDs := cs.collectDueJobs()

	for _, jobID := range dueJobIDs {
		go cs.executeJobByID(jobID)
	}
}

func (cs *CronService) reloadIfChanged() {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	if cs.repo == nil {
		return
	}

	revision, err := cs.repoRevision()
	if err != nil {
		log.Printf("[cron] failed to read the store revision: %v", err)
		return
	}
	if revision == cs.lastRevision {
		return
	}

	if err := cs.loadFromRepo(); err != nil {
		log.Printf("[cron] failed to reload jobs from the store; keeping the current snapshot: %v", err)
		return
	}
	cs.lastRevision = revision

	log.Printf("[cron] reloaded %d jobs from the store (revision %d)", revision.count, revision.maxUpdated)
}

func (cs *CronService) repoRevision() (cronRevision, error) {
	count, maxUpdated, err := cs.repo.CronRevision()
	if err != nil {
		return cronRevision{}, err
	}
	return cronRevision{count: count, maxUpdated: maxUpdated}, nil
}

func (cs *CronService) collectDueJobs() []string {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	if !cs.running {
		return nil
	}

	now := time.Now().UnixMilli()
	var dueJobIDs []string

	for i := range cs.store.Jobs {
		job := &cs.store.Jobs[i]
		if job.Enabled && job.State.NextRunAtMS != nil && *job.State.NextRunAtMS <= now {
			if _, running := cs.executing.Load(job.ID); running {
				log.Printf("[cron] job %s still executing, skipping", job.ID)
				continue
			}
			dueJobIDs = append(dueJobIDs, job.ID)
		}
	}

	if len(dueJobIDs) == 0 {
		return nil
	}

	dueMap := make(map[string]bool, len(dueJobIDs))
	for _, jobID := range dueJobIDs {
		dueMap[jobID] = true
	}
	for i := range cs.store.Jobs {
		job := &cs.store.Jobs[i]
		if !dueMap[job.ID] {
			continue
		}
		job.State.NextRunAtMS = nil
		if err := cs.persistJobStateUnsafe(job); err != nil && !logVanishedJob(err, job.ID, "the due state was persisted") {
			log.Printf("[cron] failed to persist due job %s: %v", job.ID, err)
		}
	}

	return dueJobIDs
}

func (cs *CronService) executeJobByID(jobID string) {
	cs.jobWg.Add(1)
	defer cs.jobWg.Done()

	defer func() {
		if r := recover(); r != nil {
			log.Printf("[cron] PANIC in job %s: %v\n%s", jobID, r, debug.Stack())
			cs.mu.Lock()
			for i := range cs.store.Jobs {
				if cs.store.Jobs[i].ID == jobID {
					cs.store.Jobs[i].State.LastStatus = "error"
					cs.store.Jobs[i].State.LastError = fmt.Sprintf("panic: %v", r)
					if err := cs.persistJobStateUnsafe(&cs.store.Jobs[i]); err != nil && !logVanishedJob(err, jobID, "the panic state was persisted") {
						log.Printf("[cron] failed to persist panicked job %s: %v", jobID, err)
					}
					break
				}
			}
			cs.mu.Unlock()
		}
	}()

	cs.executing.Store(jobID, true)
	defer cs.executing.Delete(jobID)

	startTime := time.Now().UnixMilli()

	cs.mu.RLock()
	var callbackJob *CronJob
	for i := range cs.store.Jobs {
		job := &cs.store.Jobs[i]
		if job.ID == jobID {
			jobCopy := *job
			callbackJob = &jobCopy
			break
		}
	}
	cs.mu.RUnlock()

	if callbackJob == nil {
		return
	}

	var err error
	var panicked bool
	if cs.onJob != nil {
		func() {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
					err = fmt.Errorf("panic: %v", r)
				}
			}()
			_, err = cs.onJob(callbackJob)
		}()
	}

	cs.mu.Lock()
	defer cs.mu.Unlock()

	var job *CronJob
	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == jobID {
			job = &cs.store.Jobs[i]
			break
		}
	}
	if job == nil {
		log.Printf("[cron] job %s disappeared before state update", jobID)
		return
	}

	job.State.LastRunAtMS = &startTime
	job.UpdatedAtMS = time.Now().UnixMilli()

	if panicked {
		job.State.LastStatus = "error"
		job.State.LastError = err.Error()
	} else if err != nil {
		job.State.LastStatus = "error"
		job.State.LastError = err.Error()
	} else {
		job.State.LastStatus = "ok"
		job.State.LastError = ""
	}

	if job.Schedule.Kind == "at" {
		if job.DeleteAfterRun {
			cs.removeJobUnsafe(job.ID)
			return
		}
		job.Enabled = false
		job.State.NextRunAtMS = nil
	} else {
		nextRun := cs.computeNextRun(&job.Schedule, time.Now().UnixMilli())
		job.State.NextRunAtMS = nextRun
	}

	if err := cs.persistJobStateUnsafe(job); err != nil && !logVanishedJob(err, job.ID, "the state update") {
		log.Printf("[cron] failed to persist job %s state: %v", job.ID, err)
	}
}

func (cs *CronService) computeNextRun(schedule *CronSchedule, nowMS int64) *int64 {
	if schedule.Kind == "at" {
		if schedule.AtMS != nil && *schedule.AtMS > nowMS {
			return schedule.AtMS
		}
		return nil
	}

	if schedule.Kind == "every" {
		if schedule.EveryMS == nil || *schedule.EveryMS <= 0 {
			return nil
		}
		next := nowMS + *schedule.EveryMS
		return &next
	}

	if schedule.Kind == "cron" {
		if schedule.Expr == "" {
			return nil
		}

		now := time.UnixMilli(nowMS)
		nextTime, err := gronx.NextTickAfter(schedule.Expr, now, false)
		if err != nil {
			log.Printf("[cron] failed to compute next run for expr '%s': %v", schedule.Expr, err)
			return nil
		}

		nextMS := nextTime.UnixMilli()
		return &nextMS
	}

	return nil
}

func (cs *CronService) recomputeNextRuns() {
	now := time.Now().UnixMilli()
	for i := range cs.store.Jobs {
		job := &cs.store.Jobs[i]
		if !job.Enabled {
			continue
		}
		next := cs.nextRunOnStart(job, now)
		if sameEpochMillis(job.State.NextRunAtMS, next) {
			continue
		}
		job.State.NextRunAtMS = next
		if cs.repo == nil {
			continue
		}
		if err := cs.persistJobStateUnsafe(job); err != nil && !logVanishedJob(err, job.ID, "the next run was persisted") {
			log.Printf("[cron] failed to persist next run of job %s: %v", job.ID, err)
		}
	}
}

func (cs *CronService) nextRunOnStart(job *CronJob, nowMS int64) *int64 {
	if job.Schedule.Kind == "every" && job.State.NextRunAtMS != nil && *job.State.NextRunAtMS > nowMS {
		return job.State.NextRunAtMS
	}
	return cs.computeNextRun(&job.Schedule, nowMS)
}

func sameEpochMillis(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func (cs *CronService) getNextWakeMS() *int64 {
	var nextWake *int64
	for _, job := range cs.store.Jobs {
		if job.Enabled && job.State.NextRunAtMS != nil {
			if nextWake == nil || *job.State.NextRunAtMS < *nextWake {
				nextWake = job.State.NextRunAtMS
			}
		}
	}
	return nextWake
}

func (cs *CronService) Load() error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.loadStore()
}

func (cs *CronService) SetOnJob(handler JobHandler) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.onJob = handler
}

func (cs *CronService) SetStore(repo *store.CronRepo) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.repo = repo
	if err := cs.loadStore(); err != nil {
		return fmt.Errorf("cron: load jobs after SetStore: %w", err)
	}
	return nil
}

func (cs *CronService) loadStore() error {
	if cs.repo != nil {
		if err := cs.loadFromRepo(); err != nil {
			return err
		}
		cs.refreshRevisionUnsafe()
		return nil
	}

	tmp := &CronStore{
		Version: 1,
		Jobs:    []CronJob{},
	}

	data, err := os.ReadFile(cs.storePath)
	if err != nil {
		if os.IsNotExist(err) {
			cs.store = tmp
			cs.refreshRevisionUnsafe()
			return nil
		}
		return err
	}

	if err := json.Unmarshal(data, tmp); err != nil {
		return err
	}
	cs.store = tmp
	cs.refreshRevisionUnsafe()
	return nil
}

func (cs *CronService) loadFromRepo() error {
	tmp := &CronStore{
		Version: 1,
		Jobs:    []CronJob{},
	}

	rows, err := cs.repo.ListCronJobs()
	if err != nil {
		return fmt.Errorf("cron: list jobs from store: %w", err)
	}

	if len(rows) == 0 {
		if err := cs.migrateFileIntoRepo(tmp); err != nil {
			return err
		}
	} else {
		for _, row := range rows {
			job, convErr := rowToCronJob(&row)
			if convErr != nil {
				return convErr
			}
			tmp.Jobs = append(tmp.Jobs, *job)
		}
	}

	cs.store = tmp
	return nil
}

func (cs *CronService) migrateFileIntoRepo(tmp *CronStore) error {
	data, err := os.ReadFile(cs.storePath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, tmp); err != nil {
		return err
	}
	for _, job := range tmp.Jobs {
		row, convErr := cronJobToRow(&job)
		if convErr != nil {
			log.Printf("[cron] failed to convert job %s during migration: %v", job.ID, convErr)
			continue
		}
		if upsertErr := cs.repo.UpsertCronJob(row); upsertErr != nil {
			return fmt.Errorf("cron: migrate job %s: %w", job.ID, upsertErr)
		}
	}

	retired := cs.storePath + legacyMigratedSuffix
	if renameErr := os.Rename(cs.storePath, retired); renameErr != nil {
		return fmt.Errorf("cron: retire migrated legacy store: %w", renameErr)
	}
	log.Printf("[cron] imported %d jobs from %s into the store; retired it as %s", len(tmp.Jobs), cs.storePath, retired)
	return nil
}

func (cs *CronService) saveFileUnsafe() error {
	dir := filepath.Dir(cs.storePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(cs.store, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(cs.storePath, data, 0600)
}

func (cs *CronService) insertJobUnsafe(job *CronJob) error {
	if cs.repo == nil {
		return cs.saveFileUnsafe()
	}

	row, err := cronJobToRow(job)
	if err != nil {
		return err
	}
	if err := cs.repo.UpsertCronJob(row); err != nil {
		return fmt.Errorf("cron: upsert job %s: %w", job.ID, err)
	}
	cs.refreshRevisionUnsafe()
	return nil
}

func (cs *CronService) persistJobStateUnsafe(job *CronJob) error {
	if cs.repo == nil {
		return cs.saveFileUnsafe()
	}

	row, err := cronJobToRow(job)
	if err != nil {
		return err
	}
	updated, err := cs.repo.UpdateCronJob(row)
	if err != nil {
		return fmt.Errorf("cron: update job %s: %w", job.ID, err)
	}
	if updated == 0 {
		return errJobVanished
	}
	cs.refreshRevisionUnsafe()
	return nil
}

func logVanishedJob(err error, jobID, stage string) bool {
	if !errors.Is(err, errJobVanished) {
		return false
	}
	log.Printf("[cron] job %s disappeared before %s", jobID, stage)
	return true
}

func (cs *CronService) deleteJobUnsafe(jobID string) error {
	if cs.repo == nil {
		return cs.saveFileUnsafe()
	}

	if err := cs.repo.DeleteCronJob(jobID); err != nil {
		return fmt.Errorf("cron: delete job %s: %w", jobID, err)
	}
	cs.refreshRevisionUnsafe()
	return nil
}

func (cs *CronService) refreshRevisionUnsafe() {
	if cs.repo == nil {
		cs.lastRevision = cronRevision{}
		return
	}
	revision, err := cs.repoRevision()
	if err != nil {
		log.Printf("[cron] failed to read the store revision after a write: %v", err)
		return
	}
	cs.lastRevision = revision
}

func (cs *CronService) AddJob(name string, schedule CronSchedule, message string, deliver bool, channel, to string) (*CronJob, error) {
	return cs.AddJobWithOptions(name, schedule, message, deliver, channel, to, "", "")
}

func (cs *CronService) AddJobWithOptions(name string, schedule CronSchedule, message string, deliver bool, channel, to, scope, sessionKey string) (*CronJob, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	now := time.Now().UnixMilli()

	deleteAfterRun := (schedule.Kind == "at")

	if scope == "" {
		scope = "global"
	}

	job := CronJob{
		ID:       generateID(),
		Name:     name,
		Enabled:  true,
		Scope:    scope,
		Schedule: schedule,
		Payload: CronPayload{
			Kind:       "agent_turn",
			Message:    message,
			Deliver:    deliver,
			Channel:    channel,
			To:         to,
			SessionKey: sessionKey,
		},
		State: CronJobState{
			NextRunAtMS: cs.computeNextRun(&schedule, now),
		},
		CreatedAtMS:    now,
		UpdatedAtMS:    now,
		DeleteAfterRun: deleteAfterRun,
	}

	cs.store.Jobs = append(cs.store.Jobs, job)
	if err := cs.insertJobUnsafe(&job); err != nil {
		return nil, err
	}

	return &job, nil
}

func (cs *CronService) UpdateJob(job *CronJob) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	now := time.Now().UnixMilli()
	for i := range cs.store.Jobs {
		current := &cs.store.Jobs[i]
		if current.ID != job.ID {
			continue
		}
		scheduleChanged := !sameSchedule(current.Schedule, job.Schedule)
		*current = *job
		current.UpdatedAtMS = now
		if !current.Enabled {
			current.State.NextRunAtMS = nil
		} else if scheduleChanged || current.State.NextRunAtMS == nil {
			current.State.NextRunAtMS = cs.computeNextRun(&current.Schedule, now)
		}
		return cs.persistJobStateUnsafe(current)
	}
	return fmt.Errorf("job not found")
}

func sameSchedule(a, b CronSchedule) bool {
	return a.Kind == b.Kind &&
		a.Expr == b.Expr &&
		a.TZ == b.TZ &&
		sameEpochMillis(a.AtMS, b.AtMS) &&
		sameEpochMillis(a.EveryMS, b.EveryMS)
}

func (cs *CronService) RemoveJob(jobID string) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	return cs.removeJobUnsafe(jobID)
}

func (cs *CronService) removeJobUnsafe(jobID string) bool {
	before := len(cs.store.Jobs)
	var jobs []CronJob
	for _, job := range cs.store.Jobs {
		if job.ID != jobID {
			jobs = append(jobs, job)
		}
	}
	cs.store.Jobs = jobs
	removed := len(cs.store.Jobs) < before

	if removed {
		if err := cs.deleteJobUnsafe(jobID); err != nil {
			log.Printf("[cron] failed to delete job %s: %v", jobID, err)
		}
	}

	return removed
}

func (cs *CronService) EnableJob(jobID string, enabled bool) *CronJob {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	for i := range cs.store.Jobs {
		job := &cs.store.Jobs[i]
		if job.ID == jobID {
			job.Enabled = enabled
			job.UpdatedAtMS = time.Now().UnixMilli()

			if enabled {
				job.State.NextRunAtMS = cs.computeNextRun(&job.Schedule, time.Now().UnixMilli())
			} else {
				job.State.NextRunAtMS = nil
			}

			if err := cs.persistJobStateUnsafe(job); err != nil && !logVanishedJob(err, job.ID, "the enable state was persisted") {
				log.Printf("[cron] failed to persist job %s after enable: %v", job.ID, err)
			}
			return job
		}
	}

	return nil
}

func (cs *CronService) ListJobs(includeDisabled bool) []CronJob {
	cs.mu.RLock()
	defer cs.mu.RUnlock()

	if includeDisabled {
		out := make([]CronJob, len(cs.store.Jobs))
		copy(out, cs.store.Jobs)
		return out
	}

	var enabled []CronJob
	for _, job := range cs.store.Jobs {
		if job.Enabled {
			enabled = append(enabled, job)
		}
	}

	return enabled
}

func (cs *CronService) GetJob(jobID string) *CronJob {
	cs.mu.RLock()
	defer cs.mu.RUnlock()

	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == jobID {
			jobCopy := cs.store.Jobs[i]
			return &jobCopy
		}
	}
	return nil
}

func (cs *CronService) RunJobNow(jobID string) error {
	if _, loaded := cs.executing.LoadOrStore(jobID, true); loaded {
		return fmt.Errorf("job %s is already executing", jobID)
	}
	defer cs.executing.Delete(jobID)

	startTime := time.Now().UnixMilli()

	cs.mu.RLock()
	var callbackJob *CronJob
	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == jobID {
			jobCopy := cs.store.Jobs[i]
			callbackJob = &jobCopy
			break
		}
	}
	onJob := cs.onJob
	cs.mu.RUnlock()

	if callbackJob == nil {
		return fmt.Errorf("job not found")
	}
	if onJob == nil {
		return fmt.Errorf("job %s cannot run: no job handler configured", jobID)
	}

	_, err := onJob(callbackJob)

	cs.mu.Lock()
	defer cs.mu.Unlock()

	job := cs.jobByIDUnsafe(jobID)
	if job == nil {
		log.Printf("[cron] job %s disappeared before state update", jobID)
		return nil
	}

	job.State.LastRunAtMS = &startTime
	job.UpdatedAtMS = time.Now().UnixMilli()
	if err != nil {
		job.State.LastStatus = "error"
		job.State.LastError = err.Error()
	} else {
		job.State.LastStatus = "ok"
		job.State.LastError = ""
	}

	if err := cs.persistJobStateUnsafe(job); err != nil {
		if logVanishedJob(err, jobID, "the state update") {
			return nil
		}
		return err
	}
	return nil
}

func (cs *CronService) jobByIDUnsafe(jobID string) *CronJob {
	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == jobID {
			return &cs.store.Jobs[i]
		}
	}
	return nil
}

func (cs *CronService) Status() map[string]interface{} {
	cs.mu.RLock()
	defer cs.mu.RUnlock()

	var enabledCount int
	for _, job := range cs.store.Jobs {
		if job.Enabled {
			enabledCount++
		}
	}

	return map[string]interface{}{
		"enabled":      cs.running,
		"jobs":         len(cs.store.Jobs),
		"nextWakeAtMS": cs.getNextWakeMS(),
	}
}

func cronJobToRow(job *CronJob) (*store.CronJobRow, error) {
	schedJSON, err := json.Marshal(job.Schedule)
	if err != nil {
		return nil, fmt.Errorf("cron: marshal schedule: %w", err)
	}
	payloadJSON, err := json.Marshal(cronPayloadWithMeta{
		CronPayload:    job.Payload,
		DeleteAfterRun: job.DeleteAfterRun,
	})
	if err != nil {
		return nil, fmt.Errorf("cron: marshal payload: %w", err)
	}
	stateJSON, err := json.Marshal(job.State)
	if err != nil {
		return nil, fmt.Errorf("cron: marshal state: %w", err)
	}
	return &store.CronJobRow{
		ID:          job.ID,
		Name:        job.Name,
		Enabled:     job.Enabled,
		Schedule:    string(schedJSON),
		Payload:     string(payloadJSON),
		State:       string(stateJSON),
		Scope:       job.Scope,
		SessionKey:  job.Payload.SessionKey,
		CreatedAtMS: job.CreatedAtMS,
		UpdatedAtMS: job.UpdatedAtMS,
	}, nil
}

func rowToCronJob(row *store.CronJobRow) (*CronJob, error) {
	job := &CronJob{
		ID:          row.ID,
		Name:        row.Name,
		Enabled:     row.Enabled,
		Scope:       row.Scope,
		CreatedAtMS: row.CreatedAtMS,
		UpdatedAtMS: row.UpdatedAtMS,
	}
	if err := json.Unmarshal([]byte(row.Schedule), &job.Schedule); err != nil {
		return nil, fmt.Errorf("cron: unmarshal schedule for job %s: %w", row.ID, err)
	}
	var meta cronPayloadWithMeta
	if err := json.Unmarshal([]byte(row.Payload), &meta); err != nil {
		return nil, fmt.Errorf("cron: unmarshal payload for job %s: %w", row.ID, err)
	}
	job.Payload = meta.CronPayload
	job.DeleteAfterRun = meta.DeleteAfterRun
	if err := json.Unmarshal([]byte(row.State), &job.State); err != nil {
		return nil, fmt.Errorf("cron: unmarshal state for job %s: %w", row.ID, err)
	}
	return job, nil
}

func generateID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
