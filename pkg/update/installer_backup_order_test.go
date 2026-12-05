package update

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeBackupFile(t *testing.T, dir, name string, content string, mtime time.Time) string {
	t.Helper()

	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("writing backup %s: %v", name, err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatalf("setting mtime of %s: %v", name, err)
	}
	return path
}

func readBackupFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(data)
}

func TestLatestBackupIsTheNewestByModificationTime(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	writeBackupFile(t, dir, "lele-0.12.9-20261103-000000", "0.12.9", base.AddDate(0, 0, 10))
	writeBackupFile(t, dir, "lele-rollback-0.12.8-20261102-000000", "0.12.8", base.AddDate(0, 0, 20))
	newest := writeBackupFile(t, dir, "lele-0.12.7-20261101-000000", "0.12.7", base.AddDate(0, 0, 30))

	in := NewInstaller(dir)
	got, err := in.LatestBackup()
	if err != nil {
		t.Fatalf("LatestBackup: %v", err)
	}
	if got != newest {
		t.Fatalf("LatestBackup() = %s, want the newest by modification time (%s); a backup taken by a rollback must never outrank a real pre-update backup",
			filepath.Base(got), filepath.Base(newest))
	}
}

func TestLatestBackupIgnoresRollbackBackups(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	real := writeBackupFile(t, dir, "lele-0.12.7-20261101-000000", "0.12.7", base)
	writeBackupFile(t, dir, "lele-rollback-0.12.8-20261102-000000", "0.12.8", base.AddDate(0, 0, 1))

	in := NewInstaller(dir)
	got, err := in.LatestBackup()
	if err != nil {
		t.Fatalf("LatestBackup: %v", err)
	}
	if got != real {
		t.Fatalf("LatestBackup() = %s, want %s: the backup taken by a rollback holds the version that was just rolled back from, restoring it would undo the rollback",
			filepath.Base(got), filepath.Base(real))
	}
}

func TestLatestBackupNotHijackedByOlderDevBuild(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	writeBackupFile(t, dir, "lele-dev-20260101-000000", "dev", base.AddDate(0, 0, -300))
	real := writeBackupFile(t, dir, "lele-0.12.9-20261103-000000", "0.12.9", base)

	in := NewInstaller(dir)
	got, err := in.LatestBackup()
	if err != nil {
		t.Fatalf("LatestBackup: %v", err)
	}
	if got != real {
		t.Fatalf("LatestBackup() = %s, want %s: a dev build backed up months ago must not win over a recent release backup",
			filepath.Base(got), filepath.Base(real))
	}
}

func TestSecondRollbackRestoresBinaryThatWasRunningBeforeLatestUpdate(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(binDir, "lele")
	if err := os.WriteFile(target, []byte("0.12.7"), 0o755); err != nil {
		t.Fatal(err)
	}

	in := NewInstaller(filepath.Join(dir, "backups"))
	installVersion := func(content, fromVersion string) {
		t.Helper()
		newBin := filepath.Join(dir, "new-"+content)
		if err := os.WriteFile(newBin, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := in.Install(newBin, target, fromVersion); err != nil {
			t.Fatalf("install %s: %v", content, err)
		}
	}
	rollback := func(fromVersion, wantContent string) {
		t.Helper()
		backup, err := in.LatestBackup()
		if err != nil {
			t.Fatalf("LatestBackup: %v", err)
		}
		if backup == "" {
			t.Fatal("LatestBackup: no backup available")
		}
		if _, err := in.Install(backup, target, fromVersion+"-rollback"); err != nil {
			t.Fatalf("rollback: %v", err)
		}
		if got := readBackupFile(t, target); got != wantContent {
			t.Fatalf("after rollback from %s the target runs %q, want %q (backup %s)",
				fromVersion, got, wantContent, filepath.Base(backup))
		}
	}

	installVersion("0.12.8", "0.12.7")
	rollback("0.12.8", "0.12.7")

	installVersion("0.12.9", "0.12.7")
	if got := readBackupFile(t, target); got != "0.12.9" {
		t.Fatalf("target after second update = %q, want 0.12.9", got)
	}

	rollback("0.12.9", "0.12.7")
}

func TestPruneBackupsKeepsTheNewestByModificationTime(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	writeBackupFile(t, dir, "lele-dev-20260101-000000", "dev", base.AddDate(0, 0, -300))
	writeBackupFile(t, dir, "lele-0.12.8-rollback-20261102-000000", "0.12.8", base.AddDate(0, 0, 1))
	newest := []string{
		"lele-0.12.10-20261201-000000",
		"lele-0.12.11-20261202-000000",
		"lele-0.12.12-20261203-000000",
	}
	for i, name := range newest {
		writeBackupFile(t, dir, name, name, base.AddDate(0, 0, 40+i))
	}

	in := NewInstaller(dir)
	in.pruneBackups()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	remaining := map[string]bool{}
	for _, e := range entries {
		remaining[e.Name()] = true
	}
	if len(remaining) != maxBackups {
		t.Fatalf("after pruneBackups %d backups remain (%v), want %d", len(remaining), remaining, maxBackups)
	}
	for _, name := range newest {
		if !remaining[name] {
			t.Errorf("pruneBackups deleted %s, keeping an older backup instead (%v)", name, remaining)
		}
	}
}
