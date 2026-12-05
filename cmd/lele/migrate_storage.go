package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/store"
)

func migrateStorageCmd() {
	args := os.Args[2:]
	dryRun := false
	rollback := false
	assumeYes := false

	for _, arg := range args {
		switch arg {
		case "--dry-run":
			dryRun = true
		case "--rollback":
			rollback = true
		case "--yes", "-y":
			assumeYes = true
		case "--help", "-h":
			migrateStorageHelp()
			return
		default:
			fmt.Printf("Unknown flag: %s\n", arg)
			migrateStorageHelp()
			os.Exit(1)
		}
	}

	leleDir := config.GetLeleDir()

	var err error
	if rollback {
		err = migrateStorageRollback(leleDir, assumeYes)
	} else {
		err = migrateStorageForward(leleDir, dryRun)
	}
	if err != nil {
		fmt.Printf("\n❌ %v\n", err)
		os.Exit(1)
	}
}

func migrateStorageHelp() {
	fmt.Println("\nMigrate legacy JSON storage to SQLite")
	fmt.Println()
	fmt.Println("Usage: lele migrate-storage [options]")
	fmt.Println()
	fmt.Println("Options:")
	fmt.Println("  --dry-run    Show what would be migrated without writing to DB")
	fmt.Println("  --rollback   Restore JSON files from the backup and keep the SQLite store aside")
	fmt.Println("               (as lele.db.before-rollback-<timestamp>; nothing is deleted)")
	fmt.Println("  --yes, -y    Confirm the rollback of a store that holds data written since")
	fmt.Println("               the migration (that data is not restored by the JSON backup)")
	fmt.Println("  --help       Show this help")
	fmt.Println()
	fmt.Println("Examples:")
	fmt.Println("  lele migrate-storage              Migrate all JSON data to SQLite")
	fmt.Println("  lele migrate-storage --dry-run    Preview migration without changes")
	fmt.Println("  lele migrate-storage --rollback --yes")
	fmt.Println("                                    Restore from backup, store kept aside")
}

type migrationFailures struct {
	order  []string
	counts map[string]int
}

func newMigrationFailures() *migrationFailures {
	return &migrationFailures{counts: make(map[string]int)}
}

func (m *migrationFailures) add(source string) {
	if m.counts[source] == 0 {
		m.order = append(m.order, source)
	}
	m.counts[source]++
}

func (m *migrationFailures) failed(source string) bool {
	return m.counts[source] > 0
}

func (m *migrationFailures) total() int {
	total := 0
	for _, count := range m.counts {
		total += count
	}
	return total
}

func (m *migrationFailures) summary() string {
	parts := make([]string, 0, len(m.order))
	for _, source := range m.order {
		parts = append(parts, fmt.Sprintf("%s: %d", source, m.counts[source]))
	}
	return strings.Join(parts, ", ")
}

func migrateStorageForward(leleDir string, dryRun bool) error {
	dbPath := filepath.Join(leleDir, "lele.db")

	if dryRun {
		fmt.Println("=== DRY RUN — no changes will be made ===")
	}

	dbStore, err := store.Open(dbPath)
	if err != nil {
		return fmt.Errorf("opening store: %w", err)
	}
	defer dbStore.Close()

	failures := newMigrationFailures()

	totalSessions := 0
	totalMessages := 0
	totalCron := 0
	totalGoals := 0
	totalGroups := 0
	totalAuth := 0
	totalClients := 0

	sessionsDir := filepath.Join(leleDir, "sessions")
	if info, err := os.Stat(sessionsDir); err == nil && info.IsDir() {
		entries, err := os.ReadDir(sessionsDir)
		if err != nil {
			fmt.Printf("  [sessions] cannot read directory: %v\n", err)
			failures.add("sessions")
		}
		for _, e := range entries {
			if e.IsDir() || e.Name() == "_index.json" || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			key := strings.TrimSuffix(e.Name(), ".json")
			sessionPath := filepath.Join(sessionsDir, e.Name())
			data, err := os.ReadFile(sessionPath)
			if err != nil {
				fmt.Printf("  [sessions] skip %s: %v\n", key, err)
				failures.add("sessions")
				continue
			}

			var raw struct {
				Key             string          `json:"key"`
				Name            string          `json:"name"`
				Mode            string          `json:"mode"`
				Summary         string          `json:"summary"`
				VerboseLevel    string          `json:"verbose_level"`
				Model           string          `json:"model"`
				ThinkingLevel   string          `json:"thinking_level"`
				InputTokens     int             `json:"input_tokens"`
				OutputTokens    int             `json:"output_tokens"`
				CompactionCount int             `json:"compaction_count"`
				Created         time.Time       `json:"created"`
				Updated         time.Time       `json:"updated"`
				Messages        json.RawMessage `json:"messages"`
			}
			if err := json.Unmarshal(data, &raw); err != nil {
				fmt.Printf("  [sessions] skip %s: parse error: %v\n", key, err)
				failures.add("sessions")
				continue
			}

			if raw.Key == "" {
				raw.Key = key
			}

			var messages []json.RawMessage
			if raw.Messages != nil {
				_ = json.Unmarshal(raw.Messages, &messages)
			}

			if !dryRun {
				meta := store.SessionMeta{
					Key:             raw.Key,
					Name:            raw.Name,
					Mode:            raw.Mode,
					Summary:         raw.Summary,
					VerboseLevel:    raw.VerboseLevel,
					Model:           raw.Model,
					ThinkingLevel:   raw.ThinkingLevel,
					InputTokens:     raw.InputTokens,
					OutputTokens:    raw.OutputTokens,
					CompactionCount: raw.CompactionCount,
					CreatedAt:       raw.Created,
					UpdatedAt:       raw.Updated,
				}
				if err := dbStore.Sessions().UpsertSession(meta); err != nil {
					fmt.Printf("  [sessions] skip %s: upsert: %v\n", key, err)
					failures.add("sessions")
					continue
				}

				messageFailed := false
				for i, msgRaw := range messages {
					var roleHolder struct {
						Role               string `json:"role"`
						ExcludeFromContext bool   `json:"exclude_from_context"`
					}
					_ = json.Unmarshal(msgRaw, &roleHolder)

					if err := dbStore.Sessions().InsertMessage(raw.Key, i, roleHolder.Role, string(msgRaw), roleHolder.ExcludeFromContext); err != nil {
						fmt.Printf("  [sessions] %s msg %d: insert: %v\n", key, i, err)
						failures.add("sessions")
						messageFailed = true
					} else {
						totalMessages++
					}
				}
				if messageFailed {
					continue
				}
			}
			totalSessions++
			fmt.Printf("  [sessions] %s (%d messages)\n", raw.Key, len(messages))
		}
	} else {
		fmt.Println("  [sessions] directory not found, skipping")
	}

	cronPath := filepath.Join(leleDir, "cron", "jobs.json")
	if data, err := os.ReadFile(cronPath); err == nil {
		var cronStore struct {
			Jobs []struct {
				ID          string          `json:"id"`
				Name        string          `json:"name"`
				Enabled     bool            `json:"enabled"`
				Schedule    json.RawMessage `json:"schedule"`
				Payload     json.RawMessage `json:"payload"`
				State       json.RawMessage `json:"state"`
				Scope       string          `json:"scope"`
				CreatedAtMS int64           `json:"createdAtMs"`
				UpdatedAtMS int64           `json:"updatedAtMs"`
			} `json:"jobs"`
		}
		if err := json.Unmarshal(data, &cronStore); err == nil {
			for _, job := range cronStore.Jobs {
				if !dryRun {
					row := &store.CronJobRow{
						ID:          job.ID,
						Name:        job.Name,
						Enabled:     job.Enabled,
						Schedule:    string(job.Schedule),
						Payload:     string(job.Payload),
						State:       string(job.State),
						Scope:       job.Scope,
						CreatedAtMS: job.CreatedAtMS,
						UpdatedAtMS: job.UpdatedAtMS,
					}
					if err := dbStore.Cron().UpsertCronJob(row); err != nil {
						fmt.Printf("  [cron] %s: upsert: %v\n", job.ID, err)
						failures.add("cron")
						continue
					}
				}
				totalCron++
				fmt.Printf("  [cron] %s (%s)\n", job.ID, job.Name)
			}
		} else {
			fmt.Printf("  [cron] parse error: %v\n", err)
			failures.add("cron")
		}
	} else {
		fmt.Println("  [cron] jobs.json not found, skipping")
	}

	goalsDir := filepath.Join(leleDir, "goals")
	if info, err := os.Stat(goalsDir); err == nil && info.IsDir() {
		entries, err := os.ReadDir(goalsDir)
		if err != nil {
			fmt.Printf("  [goals] cannot read directory: %v\n", err)
			failures.add("goals")
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			sessionKey := strings.TrimSuffix(e.Name(), ".json")
			data, err := os.ReadFile(filepath.Join(goalsDir, e.Name()))
			if err != nil {
				fmt.Printf("  [goals] %s: %v\n", sessionKey, err)
				failures.add("goals")
				continue
			}
			if !dryRun {
				if err := dbStore.Goals().SetGoal(sessionKey, string(data)); err != nil {
					fmt.Printf("  [goals] %s: %v\n", sessionKey, err)
					failures.add("goals")
					continue
				}
			}
			totalGoals++
			fmt.Printf("  [goals] %s\n", sessionKey)
		}
	} else {
		fmt.Println("  [goals] directory not found, skipping")
	}

	groupsDir := filepath.Join(leleDir, "groups")
	if info, err := os.Stat(groupsDir); err == nil && info.IsDir() {
		entries, err := os.ReadDir(groupsDir)
		if err != nil {
			fmt.Printf("  [groups] cannot read directory: %v\n", err)
			failures.add("groups")
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			groupID := strings.TrimSuffix(e.Name(), ".json")
			data, err := os.ReadFile(filepath.Join(groupsDir, e.Name()))
			if err != nil {
				fmt.Printf("  [groups] %s: %v\n", groupID, err)
				failures.add("groups")
				continue
			}
			if !dryRun {
				if err := dbStore.Groups().SetGroupState(groupID, string(data)); err != nil {
					fmt.Printf("  [groups] %s: %v\n", groupID, err)
					failures.add("groups")
					continue
				}
			}
			totalGroups++
			fmt.Printf("  [groups] %s\n", groupID)
		}
	} else {
		fmt.Println("  [groups] directory not found, skipping")
	}

	authPath := filepath.Join(leleDir, "auth.json")
	if data, err := os.ReadFile(authPath); err == nil {
		var authStore struct {
			Credentials map[string]json.RawMessage `json:"credentials"`
		}
		if err := json.Unmarshal(data, &authStore); err == nil {
			for key, cred := range authStore.Credentials {
				if !dryRun {
					if err := dbStore.Auth().SetCredential(key, string(cred)); err != nil {
						fmt.Printf("  [auth] %s: %v\n", key, err)
						failures.add("auth")
						continue
					}
				}
				totalAuth++
				fmt.Printf("  [auth] %s\n", key)
			}
		} else {
			fmt.Printf("  [auth] parse error: %v\n", err)
			failures.add("auth")
		}
	} else {
		fmt.Println("  [auth] auth.json not found, skipping")
	}

	clientsPath := filepath.Join(leleDir, "native_clients.json")
	if data, err := os.ReadFile(clientsPath); err == nil {
		var clientStore struct {
			Clients map[string]json.RawMessage `json:"clients"`
		}
		if err := json.Unmarshal(data, &clientStore); err == nil {
			for id, clientJSON := range clientStore.Clients {
				if !dryRun {
					if err := dbStore.NativeClients().SetClient(id, string(clientJSON)); err != nil {
						fmt.Printf("  [native-clients] %s: %v\n", id, err)
						failures.add("native-clients")
						continue
					}
				}
				totalClients++
				fmt.Printf("  [native-clients] %s\n", id)
			}
		} else {
			fmt.Printf("  [native-clients] parse error: %v\n", err)
			failures.add("native-clients")
		}
	} else {
		fmt.Println("  [native-clients] native_clients.json not found, skipping")
	}

	offsetPath := filepath.Join(leleDir, "telegram_offset.txt")
	if data, err := os.ReadFile(offsetPath); err == nil {
		offset := strings.TrimSpace(string(data))
		if _, err := strconv.Atoi(offset); err == nil {
			if !dryRun {
				if err := dbStore.KV().Set("telegram:offset", offset); err != nil {
					fmt.Printf("  [kv] telegram:offset: %v\n", err)
					failures.add("kv")
				}
			}
			fmt.Printf("  [kv] telegram:offset = %s\n", offset)
		} else {
			fmt.Printf("  [kv] telegram_offset.txt is not a number: %q\n", offset)
			failures.add("kv")
		}
	} else {
		fmt.Println("  [kv] telegram_offset.txt not found, skipping")
	}

	fmt.Println()
	fmt.Printf("=== Migration Summary ===\n")
	fmt.Printf("  Sessions:  %d (%d messages)\n", totalSessions, totalMessages)
	fmt.Printf("  Cron:      %d\n", totalCron)
	fmt.Printf("  Goals:     %d\n", totalGoals)
	fmt.Printf("  Groups:    %d\n", totalGroups)
	fmt.Printf("  Auth:      %d\n", totalAuth)
	fmt.Printf("  Clients:   %d\n", totalClients)
	fmt.Println()

	if dryRun {
		fmt.Println("=== DRY RUN — no changes were made ===")
		return nil
	}

	backupDir, err := moveMigratedSources(leleDir, failures)
	if err != nil {
		return err
	}

	if failures.total() > 0 {
		return fmt.Errorf("migration incomplete: %s could not be migrated and was left in place; re-run once the cause is fixed (nothing was deleted)",
			failures.summary())
	}

	if err := dbStore.KV().Set("migrated_from_json", time.Now().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("recording the migration marker in %s: %w (the data is in the store and the legacy files are in %s)", dbPath, err, backupDir)
	}

	fmt.Printf("\n✅ Migration complete. Backup at: %s\n", backupDir)
	return nil
}

type legacySource struct {
	name string
	path string
}

func legacySources(leleDir string) []legacySource {
	return []legacySource{
		{name: "sessions", path: filepath.Join(leleDir, "sessions")},
		{name: "cron", path: filepath.Join(leleDir, "cron")},
		{name: "goals", path: filepath.Join(leleDir, "goals")},
		{name: "groups", path: filepath.Join(leleDir, "groups")},
		{name: "auth", path: filepath.Join(leleDir, "auth.json")},
		{name: "native-clients", path: filepath.Join(leleDir, "native_clients.json")},
		{name: "kv", path: filepath.Join(leleDir, "telegram_offset.txt")},
	}
}

func moveMigratedSources(leleDir string, failures *migrationFailures) (string, error) {
	var pending []legacySource
	for _, source := range legacySources(leleDir) {
		if _, err := os.Stat(source.path); err != nil {
			continue
		}
		if failures.failed(source.name) {
			fmt.Printf("  ⚠ left in place: %s (not fully migrated)\n", source.name)
			continue
		}
		pending = append(pending, source)
	}
	if len(pending) == 0 {
		return "", nil
	}

	backupDir := uniqueBackupDir(leleDir, time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", fmt.Errorf("creating backup dir: %w", err)
	}

	for _, source := range pending {
		dst := filepath.Join(backupDir, filepath.Base(source.path))
		if err := os.Rename(source.path, dst); err != nil {
			return backupDir, fmt.Errorf("moving %s into %s: %w (the previous data is still in place)", source.path, backupDir, err)
		}
		fmt.Printf("  ✓ moved %s → backup\n", source.name)
	}
	return backupDir, nil
}

func uniqueBackupDir(leleDir, stamp string) string {
	return uniquePath(filepath.Join(leleDir, "backup-json-"+stamp))
}

func uniquePath(base string) string {
	if _, err := os.Stat(base); os.IsNotExist(err) {
		return base
	}
	for i := 1; ; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
}

func migrateStorageRollback(leleDir string, assumeYes bool) error {
	backupDir, err := latestJSONBackup(leleDir)
	if err != nil {
		return err
	}
	if backupDir == "" {
		return fmt.Errorf("no backup found in %s: there is nothing to restore, so %s was left untouched",
			leleDir, storeFileName)
	}

	if err := confirmStoreDiscard(leleDir, assumeYes); err != nil {
		return err
	}

	fmt.Printf("Restoring from: %s\n", backupDir)

	restored, err := restoreJSONBackup(backupDir, leleDir)
	if err != nil {
		return err
	}

	kept, err := keepStoreAside(leleDir)
	if err != nil {
		return err
	}

	fmt.Printf("\n✅ Rollback complete. %d entries restored from %s.\n", restored, filepath.Base(backupDir))
	if len(kept) > 0 {
		fmt.Printf("   The SQLite store was kept aside: %s\n", strings.Join(kept, ", "))
	}
	return nil
}

func latestJSONBackup(leleDir string) (string, error) {
	entries, err := os.ReadDir(leleDir)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", leleDir, err)
	}

	var candidates []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "backup-json-") {
			candidates = append(candidates, filepath.Join(leleDir, e.Name()))
		}
	}
	if len(candidates) == 0 {
		return "", nil
	}
	sort.Strings(candidates)
	return candidates[len(candidates)-1], nil
}

func restoreJSONBackup(backupDir, leleDir string) (int, error) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return 0, fmt.Errorf("reading backup %s: %w", backupDir, err)
	}

	type restore struct {
		name string
		src  string
		dst  string
	}
	plan := make([]restore, 0, len(entries))
	for _, e := range entries {
		dst := filepath.Join(leleDir, e.Name())
		if _, err := os.Lstat(dst); err == nil {
			return 0, fmt.Errorf("cannot restore %s: %s already exists (stop the gateway and move it aside), nothing was restored and %s was kept",
				e.Name(), dst, storeFileName)
		} else if !os.IsNotExist(err) {
			return 0, fmt.Errorf("checking %s: %w", dst, err)
		}
		plan = append(plan, restore{name: e.Name(), src: filepath.Join(backupDir, e.Name()), dst: dst})
	}

	if len(plan) == 0 {
		return 0, fmt.Errorf("backup %s is empty: nothing would be restored, so %s was left untouched (run `lele migrate-storage` to rebuild the backup)",
			backupDir, storeFileName)
	}

	for _, r := range plan {
		if err := os.Rename(r.src, r.dst); err != nil {
			return 0, fmt.Errorf("restoring %s: %w (the backup and %s were kept)", r.name, err, storeFileName)
		}
		fmt.Printf("  ✓ restored %s\n", r.name)
	}
	return len(plan), nil
}

const storeFileName = "lele.db"

func confirmStoreDiscard(leleDir string, assumeYes bool) error {
	path := filepath.Join(leleDir, storeFileName)
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("checking %s: %w", path, err)
	}
	if info.Size() == 0 {
		return nil
	}

	fmt.Printf("⚠ %s holds everything the gateway wrote since the migration — sessions, messages,\n", storeFileName)
	fmt.Println("  cron jobs, goals, groups, credentials and channel state.")
	fmt.Println("  The JSON backup restores the PRE-migration state only: that newer data will no")
	fmt.Printf("  longer be visible. Nothing is destroyed — the file is kept as %s.before-rollback-<ts>.\n", storeFileName)

	if !assumeYes {
		return fmt.Errorf("refusing to roll back %s without confirmation: it holds data written since the migration, which the JSON backup does not restore; re-run with --yes to keep the store aside and restore the backup",
			storeFileName)
	}
	return nil
}

func storeFileNames() []string {
	return []string{storeFileName, storeFileName + "-wal", storeFileName + "-shm"}
}

func keepStoreAside(leleDir string) ([]string, error) {
	stamp := time.Now().Format("20060102-150405")

	var kept []string
	for _, name := range storeFileNames() {
		path := filepath.Join(leleDir, name)
		if _, err := os.Lstat(path); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return kept, fmt.Errorf("checking %s: %w (%s)", path, err, keptNote(kept))
		}
		dst := uniquePath(filepath.Join(leleDir, fmt.Sprintf("%s.before-rollback-%s", name, stamp)))
		if err := os.Rename(path, dst); err != nil {
			return kept, fmt.Errorf("moving %s aside: %w (%s)", path, err, keptNote(kept))
		}
		kept = append(kept, filepath.Base(dst))
		fmt.Printf("  ✓ kept %s as %s\n", name, filepath.Base(dst))
	}
	return kept, nil
}

func keptNote(kept []string) string {
	if len(kept) == 0 {
		return "the restored JSON files are in place, nothing of the store was moved"
	}
	return "the restored JSON files are in place, already moved aside: " + strings.Join(kept, ", ")
}
