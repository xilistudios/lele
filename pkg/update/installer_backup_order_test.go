package update

import (
	"os"
	"path/filepath"
	"strings"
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

func TestLatestBackupIsTheNewestByTheTimestampInItsName(t *testing.T) {
	dir := t.TempDir()
	copied := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

	writeBackupFile(t, dir, "lele-0.12.9-20261101-000000", "0.12.9", copied)
	newest := writeBackupFile(t, dir, "lele-0.12.20-20261105-000000", "0.12.20", copied)

	in := NewInstaller(dir)
	got, err := in.LatestBackup()
	if err != nil {
		t.Fatalf("LatestBackup: %v", err)
	}
	if got != newest {
		t.Fatalf("LatestBackup() = %s, want %s: both files were copied with the same mtime, so the timestamp in the name is what says which backup is the newest — a plain name sort would hand back the older 0.12.9 build",
			filepath.Base(got), filepath.Base(newest))
	}
}

func TestBackupsWithResetMtimesAreOrderedByTheTimestampInTheirName(t *testing.T) {
	dir := t.TempDir()
	copied := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

	dev := writeBackupFile(t, dir, "lele-dev-20260101-000000", "dev", copied)
	oldest := writeBackupFile(t, dir, "lele-0.12.7-20261101-000000", "0.12.7", copied)
	newest := writeBackupFile(t, dir, "lele-0.12.9-20261103-000000", "0.12.9", copied)

	in := NewInstaller(dir)
	got, err := in.ListBackups()
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	want := []string{newest, oldest, dev}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("ListBackups() =\n%s\nwant (newest first)\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestLatestBackupFallsBackToModificationTimeWithoutANameTimestamp(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	writeBackupFile(t, dir, "lele-0.12.7-hand-copied", "0.12.7", base)
	newest := writeBackupFile(t, dir, "lele-0.12.8-hand-copied", "0.12.8", base.AddDate(0, 0, 1))

	in := NewInstaller(dir)
	got, err := in.LatestBackup()
	if err != nil {
		t.Fatalf("LatestBackup: %v", err)
	}
	if got != newest {
		t.Fatalf("LatestBackup() = %s, want %s: a name without a parseable timestamp leaves the modification time as the only ordering key",
			filepath.Base(got), filepath.Base(newest))
	}
}

func TestLatestBackupPrefersANameTimestampOverAnUnparseableName(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	stamped := writeBackupFile(t, dir, "lele-0.12.7-20261101-000000", "0.12.7", base)
	writeBackupFile(t, dir, "lele-0.12.5-manual", "0.12.5", base.AddDate(3, 0, 0))

	in := NewInstaller(dir)
	got, err := in.LatestBackup()
	if err != nil {
		t.Fatalf("LatestBackup: %v", err)
	}
	if got != stamped {
		t.Fatalf("LatestBackup() = %s, want %s: a name that carries its own timestamp outranks a copied file whose mtime proves nothing",
			filepath.Base(got), filepath.Base(stamped))
	}
}

func TestLatestBackupIgnoresRollbackBackups(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	real := writeBackupFile(t, dir, "lele-0.12.7-20261101-000000", "0.12.7", base)
	writeBackupFile(t, dir, "lele-0.12.8-rollback-20261102-000000", "0.12.8", base.AddDate(0, 0, 1))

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

func TestPruneBackupsKeepsTheNewestByTheTimestampInTheirName(t *testing.T) {
	dir := t.TempDir()
	copied := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

	writeBackupFile(t, dir, "lele-dev-20260101-000000", "dev", copied)
	writeBackupFile(t, dir, "lele-0.12.8-rollback-20261102-000000", "0.12.8", copied)
	newest := []string{
		"lele-0.12.10-20261201-000000",
		"lele-0.12.11-20261202-000000",
		"lele-0.12.12-20261203-000000",
	}
	for _, name := range newest {
		writeBackupFile(t, dir, name, name, copied)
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
func TestTheBackupTakenByARollbackUsesTheProductionName(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "lele")
	if err := os.WriteFile(target, []byte("0.12.8"), 0o755); err != nil {
		t.Fatal(err)
	}

	in := NewInstaller(filepath.Join(dir, "backups"))
	path, err := in.backup(target, "0.12.8-rollback")
	if err != nil {
		t.Fatalf("backup taken by a rollback: %v", err)
	}

	base := filepath.Base(path)
	if !strings.HasPrefix(base, "lele-0.12.8-rollback-") {
		t.Fatalf("rollback backup named %q, want lele-<version>-rollback-<timestamp> (the shape updater.go asks for)", base)
	}
	if _, ok := backupStamp(path); !ok {
		t.Errorf("rollback backup %q carries no parseable timestamp, so it would be ordered by mtime alone", base)
	}
	if !isRollbackBackup(path) {
		t.Errorf("rollback backup %q is not recognised as one, so a rollback could select it", base)
	}

	latest, err := in.LatestBackup()
	if err != nil {
		t.Fatalf("LatestBackup: %v", err)
	}
	if latest != "" {
		t.Errorf("LatestBackup() = %s, want no candidate: the backup of a rollback holds the version that was just rolled back from", filepath.Base(latest))
	}
}
