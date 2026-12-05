package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/store"
)

const validSessionJSON = `{"key":"s1","name":"one","messages":[{"role":"user","content":"hi"}]}`

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("creating %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

func mustExist(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("%s should still exist: %v", path, err)
	}
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("%s should be gone, stat error = %v", path, err)
	}
}

func TestMigrateStorageFailsHonestlyAndKeepsTheUnmigratedSource(t *testing.T) {
	leleDir := t.TempDir()

	mustWriteFile(t, filepath.Join(leleDir, "sessions", "good.json"), validSessionJSON)
	mustWriteFile(t, filepath.Join(leleDir, "sessions", "broken.json"), "{this is not json")
	mustWriteFile(t, filepath.Join(leleDir, "goals", "s1.json"), `{"goal":"ship it"}`)

	var err error
	out := captureOutput(func() {
		err = migrateStorageForward(leleDir, false)
	})

	if err == nil {
		t.Fatal("migrateStorageForward returned no error although one session could not be migrated; the command would exit 0")
	}
	if !strings.Contains(err.Error(), "sessions") {
		t.Errorf("error %q should name the source that failed", err)
	}
	if strings.Contains(out, "Migration complete") {
		t.Error("a failed migration must not print the success banner")
	}
	if !strings.Contains(out, "left in place") {
		t.Errorf("output should say that the partially migrated source was left in place, got:\n%s", out)
	}

	mustExist(t, filepath.Join(leleDir, "sessions", "good.json"))
	mustExist(t, filepath.Join(leleDir, "sessions", "broken.json"))

	mustNotExist(t, filepath.Join(leleDir, "goals"))

	if _, ok := migrationMarker(t, leleDir); ok {
		t.Error("migrated_from_json must not be recorded when the migration was incomplete: the next run would see a store that claims to hold data it does not hold")
	}

	backups, err := os.ReadDir(leleDir)
	if err != nil {
		t.Fatal(err)
	}
	restored := false
	for _, e := range backups {
		if !strings.HasPrefix(e.Name(), "backup-json-") {
			continue
		}
		if _, err := os.Stat(filepath.Join(leleDir, e.Name(), "goals", "s1.json")); err == nil {
			restored = true
		}
		if _, err := os.Stat(filepath.Join(leleDir, e.Name(), "sessions")); err == nil {
			t.Error("the partially migrated sessions directory must not be moved into the backup")
		}
	}
	if !restored {
		t.Error("the fully migrated goals source should have been moved into the backup directory")
	}
}

func TestMigrateStorageSucceedsWhenEverythingMigrates(t *testing.T) {
	leleDir := t.TempDir()

	mustWriteFile(t, filepath.Join(leleDir, "sessions", "s1.json"), validSessionJSON)
	mustWriteFile(t, filepath.Join(leleDir, "goals", "s1.json"), `{"goal":"ship it"}`)

	var err error
	out := captureOutput(func() {
		err = migrateStorageForward(leleDir, false)
	})
	if err != nil {
		t.Fatalf("migrateStorageForward: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Migration complete") {
		t.Errorf("a successful migration should print the success banner, got:\n%s", out)
	}
	mustNotExist(t, filepath.Join(leleDir, "sessions"))
	mustExist(t, filepath.Join(leleDir, "lele.db"))

	marker, ok := migrationMarker(t, leleDir)
	if !ok {
		t.Fatal("a migration that moved every source must record migrated_from_json")
	}
	if _, err := time.Parse(time.RFC3339, marker); err != nil {
		t.Errorf("migrated_from_json = %q, want an RFC3339 timestamp: %v", marker, err)
	}
}

func migrationMarker(t *testing.T, leleDir string) (string, bool) {
	t.Helper()

	dbStore, err := store.Open(filepath.Join(leleDir, "lele.db"))
	if err != nil {
		t.Fatalf("opening the store: %v", err)
	}
	defer dbStore.Close()

	value, ok, err := dbStore.KV().Get("migrated_from_json")
	if err != nil {
		t.Fatalf("reading the migration marker: %v", err)
	}
	return value, ok
}

func TestMigrateStorageDryRunReportsNoFailure(t *testing.T) {
	leleDir := t.TempDir()
	mustWriteFile(t, filepath.Join(leleDir, "sessions", "broken.json"), "{this is not json")

	var err error
	out := captureOutput(func() {
		err = migrateStorageForward(leleDir, true)
	})
	if err != nil {
		t.Fatalf("dry run must not fail: %v\n%s", err, out)
	}
	if strings.Contains(out, "Migration complete") {
		t.Error("a dry run must not claim the migration completed")
	}
	mustExist(t, filepath.Join(leleDir, "sessions", "broken.json"))
}

func writeRollbackFixture(t *testing.T, leleDir string) string {
	t.Helper()

	backup := filepath.Join(leleDir, "backup-json-20261128-120000")
	mustWriteFile(t, filepath.Join(backup, "sessions", "s1.json"), validSessionJSON)
	mustWriteFile(t, filepath.Join(backup, "auth.json"), `{"credentials":{}}`)
	return backup
}

func TestMigrateStorageRollbackRefusesToTouchAnythingWhenADestinationExists(t *testing.T) {
	leleDir := t.TempDir()
	backup := writeRollbackFixture(t, leleDir)

	mustWriteFile(t, filepath.Join(leleDir, "lele.db"), "sqlite")
	mustWriteFile(t, filepath.Join(leleDir, "lele.db-wal"), "wal")
	mustWriteFile(t, filepath.Join(leleDir, "sessions", "recreated.json"), validSessionJSON)

	var err error
	out := captureOutput(func() {
		err = migrateStorageRollback(leleDir, true)
	})

	if err == nil {
		t.Fatal("rollback reported success although sessions/ already exists and cannot be restored")
	}
	if !strings.Contains(err.Error(), "sessions") {
		t.Errorf("error %q should name the conflicting destination", err)
	}
	if strings.Contains(out, "Rollback complete") {
		t.Error("a failed rollback must not print the success banner")
	}

	mustExist(t, filepath.Join(leleDir, "lele.db"))
	mustExist(t, filepath.Join(leleDir, "lele.db-wal"))
	mustExist(t, filepath.Join(leleDir, "sessions", "recreated.json"))
	mustExist(t, filepath.Join(backup, "sessions", "s1.json"))
	mustExist(t, filepath.Join(backup, "auth.json"))
}

func TestMigrateStorageRollbackRestoresThenKeepsTheStoreAside(t *testing.T) {
	leleDir := t.TempDir()
	backup := writeRollbackFixture(t, leleDir)

	mustWriteFile(t, filepath.Join(leleDir, "lele.db"), "sqlite")
	mustWriteFile(t, filepath.Join(leleDir, "lele.db-wal"), "wal")
	mustWriteFile(t, filepath.Join(leleDir, "lele.db-shm"), "shm")

	var err error
	out := captureOutput(func() {
		err = migrateStorageRollback(leleDir, true)
	})
	if err != nil {
		t.Fatalf("migrateStorageRollback: %v\n%s", err, out)
	}

	mustExist(t, filepath.Join(leleDir, "sessions", "s1.json"))
	mustExist(t, filepath.Join(leleDir, "auth.json"))
	mustNotExist(t, filepath.Join(leleDir, "lele.db"))
	mustNotExist(t, filepath.Join(leleDir, "lele.db-wal"))
	mustNotExist(t, filepath.Join(leleDir, "lele.db-shm"))
	mustNotExist(t, filepath.Join(backup, "sessions"))

	kept := rollbackStoreCopies(t, leleDir)
	for name, want := range map[string]string{"lele.db": "sqlite", "lele.db-wal": "wal", "lele.db-shm": "shm"} {
		if got, ok := kept[name]; !ok {
			t.Errorf("%s was not kept aside (%v); a mistaken rollback must be recoverable", name, kept)
			continue
		} else if got != want {
			t.Errorf("kept copy of %s holds %q, want %q", name, got, want)
		}
		if !strings.Contains(out, name+".before-rollback-") {
			t.Errorf("output should say where %s went, got:\n%s", name, out)
		}
	}
	if !strings.Contains(out, "Rollback complete") {
		t.Errorf("output should report the completed rollback, got:\n%s", out)
	}
}

func rollbackStoreCopies(t *testing.T, leleDir string) map[string]string {
	t.Helper()

	entries, err := os.ReadDir(leleDir)
	if err != nil {
		t.Fatal(err)
	}
	const marker = ".before-rollback-"
	kept := map[string]string{}
	for _, e := range entries {
		idx := strings.Index(e.Name(), marker)
		if idx < 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(leleDir, e.Name()))
		if err != nil {
			t.Fatalf("reading %s: %v", e.Name(), err)
		}
		kept[e.Name()[:idx]] = string(data)
	}
	return kept
}

func TestMigrateStorageRollbackRefusesWhenTheBackupIsEmpty(t *testing.T) {
	leleDir := t.TempDir()
	backup := writeRollbackFixture(t, leleDir)

	mustWriteFile(t, filepath.Join(leleDir, "lele.db"), "sqlite")
	mustWriteFile(t, filepath.Join(leleDir, "lele.db-wal"), "wal")
	mustWriteFile(t, filepath.Join(leleDir, "lele.db-shm"), "shm")

	var err error
	out := captureOutput(func() {
		err = migrateStorageRollback(leleDir, true)
	})
	if err != nil {
		t.Fatalf("first rollback: %v\n%s", err, out)
	}

	mustWriteFile(t, filepath.Join(leleDir, "lele.db"), "sqlite after a week of use")

	out = captureOutput(func() {
		err = migrateStorageRollback(leleDir, true)
	})
	if err == nil {
		t.Fatalf("a second rollback on the emptied backup restored nothing but reported success; the install would be left with neither JSON nor SQLite:\n%s", out)
	}
	if !strings.Contains(err.Error(), "empty") {
		t.Errorf("error %q should say the backup has nothing left to restore", err)
	}
	if strings.Contains(out, "Rollback complete") {
		t.Errorf("a refused rollback must not print the success banner, got:\n%s", out)
	}

	mustExist(t, filepath.Join(leleDir, "lele.db"))
	if got := readFileString(t, filepath.Join(leleDir, "lele.db")); got != "sqlite after a week of use" {
		t.Errorf("the store was modified by a rollback that restored nothing: %q", got)
	}
	mustExist(t, filepath.Join(leleDir, "sessions", "s1.json"))
	if len(rollbackStoreCopies(t, leleDir)) != 3 {
		t.Errorf("a refused rollback must not move the store aside again, kept copies: %v", rollbackStoreCopies(t, leleDir))
	}
	if _, err := os.Stat(backup); err != nil {
		t.Errorf("the emptied backup directory should stay in place: %v", err)
	}
}

func TestMigrateStorageRollbackWarnsAndRequiresConfirmationForANonEmptyStore(t *testing.T) {
	leleDir := t.TempDir()
	backup := writeRollbackFixture(t, leleDir)

	mustWriteFile(t, filepath.Join(leleDir, "lele.db"), "sessions created after the migration")
	mustWriteFile(t, filepath.Join(leleDir, "lele.db-wal"), "wal")

	var err error
	out := captureOutput(func() {
		err = migrateStorageRollback(leleDir, false)
	})

	if err == nil {
		t.Fatalf("a rollback of a non-empty store went ahead without confirmation; the week of data written since the migration would disappear silently:\n%s", out)
	}
	if !strings.Contains(err.Error(), "--yes") {
		t.Errorf("error %q should name the flag that confirms the rollback", err)
	}
	if !strings.Contains(out, "since the migration") {
		t.Errorf("output should warn that data written since the migration is not restored, got:\n%s", out)
	}
	if strings.Contains(out, "Rollback complete") {
		t.Errorf("an unconfirmed rollback must not print the success banner, got:\n%s", out)
	}

	mustExist(t, filepath.Join(leleDir, "lele.db"))
	mustExist(t, filepath.Join(leleDir, "lele.db-wal"))
	mustNotExist(t, filepath.Join(leleDir, "sessions"))
	mustNotExist(t, filepath.Join(leleDir, "auth.json"))
	mustExist(t, filepath.Join(backup, "sessions", "s1.json"))
	if kept := rollbackStoreCopies(t, leleDir); len(kept) != 0 {
		t.Errorf("an unconfirmed rollback must not move the store aside, kept copies: %v", kept)
	}

	out = captureOutput(func() {
		err = migrateStorageRollback(leleDir, true)
	})
	if err != nil {
		t.Fatalf("confirmed rollback: %v\n%s", err, out)
	}
	if !strings.Contains(out, "since the migration") {
		t.Errorf("the warning must be printed even when the rollback is confirmed, got:\n%s", out)
	}
	if !strings.Contains(out, "Rollback complete") {
		t.Errorf("a confirmed rollback should report completion, got:\n%s", out)
	}
	mustExist(t, filepath.Join(leleDir, "sessions", "s1.json"))
	if got := rollbackStoreCopies(t, leleDir)["lele.db"]; got != "sessions created after the migration" {
		t.Errorf("the post-migration store was not kept aside (got %q)", got)
	}
}

func TestMigrateStorageRollbackOfAnEmptyStoreNeedsNoConfirmation(t *testing.T) {
	leleDir := t.TempDir()
	writeRollbackFixture(t, leleDir)

	mustWriteFile(t, filepath.Join(leleDir, "lele.db"), "")

	var err error
	out := captureOutput(func() {
		err = migrateStorageRollback(leleDir, false)
	})
	if err != nil {
		t.Fatalf("rollback of an empty store should not ask for confirmation: %v\n%s", err, out)
	}
	if strings.Contains(out, "since the migration") {
		t.Errorf("an empty store carries nothing to warn about, got:\n%s", out)
	}
	mustExist(t, filepath.Join(leleDir, "sessions", "s1.json"))
}

func TestUniquePathNeverOverwritesWhatIsAlreadyThere(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "lele.db.before-rollback-20261128-120000")
	mustWriteFile(t, first, "first rollback")

	second := uniquePath(first)
	if second == first {
		t.Fatalf("uniquePath(%s) returned the existing path: a second rollback in the same second would overwrite the store the first one kept", filepath.Base(first))
	}
	mustWriteFile(t, second, "second rollback")

	third := uniquePath(first)
	if third == first || third == second {
		t.Fatalf("uniquePath(%s) = %s, want a path that does not exist yet", filepath.Base(first), filepath.Base(third))
	}
	if got := readFileString(t, first); got != "first rollback" {
		t.Errorf("the first kept store was overwritten with %q", got)
	}
	if got := readFileString(t, second); got != "second rollback" {
		t.Errorf("the second kept store was overwritten with %q", got)
	}
}

func readFileString(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(data)
}

func TestMigrateStorageRollbackWithoutBackupFailsWithoutTouchingTheStore(t *testing.T) {
	leleDir := t.TempDir()
	mustWriteFile(t, filepath.Join(leleDir, "lele.db"), "sqlite")

	var err error
	out := captureOutput(func() {
		err = migrateStorageRollback(leleDir, false)
	})
	if err == nil {
		t.Fatal("a rollback without any backup has nothing to restore and must not report success")
	}
	if !strings.Contains(err.Error(), "nothing to restore") {
		t.Errorf("error %q should say there is nothing to restore", err)
	}
	if strings.Contains(out, "Rollback complete") {
		t.Errorf("a refused rollback must not print the success banner, got:\n%s", out)
	}
	mustExist(t, filepath.Join(leleDir, "lele.db"))
}
