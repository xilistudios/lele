package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

const repoRoot = "../.."

func repoWorkspaceFS() fs.FS {
	return os.DirFS(repoRoot)
}

func embeddedBuiltinSkillNames(t *testing.T) []string {
	t.Helper()

	entries, err := os.ReadDir(filepath.Join(repoRoot, builtinSkillsEmbedDir))
	if err != nil {
		t.Fatalf("read repo builtin skills: %v", err)
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	if len(names) == 0 {
		t.Fatal("repo ships no builtin skill directories")
	}
	return names
}

func TestInstallBuiltinSkillsFreshWorkspace(t *testing.T) {
	workspace := t.TempDir()

	summary, err := installBuiltinSkills(repoWorkspaceFS(), builtinSkillsEmbedDir, workspace, false)
	if err != nil {
		t.Fatalf("installBuiltinSkills() error = %v", err)
	}
	if len(summary.Failed) != 0 {
		t.Fatalf("summary.Failed = %v, want none", summary.Failed)
	}

	want := embeddedBuiltinSkillNames(t)
	if len(summary.Installed) != len(want) {
		t.Fatalf("installed %d skills (%v), want %d (%v)", len(summary.Installed), summary.Installed, len(want), want)
	}

	for _, name := range want {
		skillFile := filepath.Join(workspace, "skills", name, "SKILL.md")
		if _, err := os.Stat(skillFile); err != nil {
			t.Errorf("stat %s: %v", skillFile, err)
		}
	}

	for _, name := range []string{"README.md", "AGENTS.md", "MEMORY.md"} {
		if _, err := os.Stat(filepath.Join(workspace, name)); !os.IsNotExist(err) {
			t.Errorf("stat %s err = %v, want IsNotExist: only skills/ must be copied", name, err)
		}
	}
}

func TestInstallBuiltinSkillsSkipsExistingWithoutForce(t *testing.T) {
	workspace := t.TempDir()
	skillFile := filepath.Join(workspace, "skills", "weather", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillFile), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(skillFile, []byte("mine\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	summary, err := installBuiltinSkills(repoWorkspaceFS(), builtinSkillsEmbedDir, workspace, false)
	if err != nil {
		t.Fatalf("installBuiltinSkills() error = %v", err)
	}
	if len(summary.Skipped) != 1 || summary.Skipped[0] != "weather" {
		t.Fatalf("summary.Skipped = %v, want [weather]", summary.Skipped)
	}
	if len(summary.Failed) != 0 {
		t.Fatalf("summary.Failed = %v, want none", summary.Failed)
	}

	content, err := os.ReadFile(skillFile)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(content) != "mine\n" {
		t.Fatalf("existing SKILL.md = %q, want it left untouched without --force", content)
	}
}

func TestInstallBuiltinSkillsForceOverwritesExisting(t *testing.T) {
	workspace := t.TempDir()
	skillFile := filepath.Join(workspace, "skills", "weather", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillFile), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(skillFile, []byte("mine\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	summary, err := installBuiltinSkills(repoWorkspaceFS(), builtinSkillsEmbedDir, workspace, true)
	if err != nil {
		t.Fatalf("installBuiltinSkills() error = %v", err)
	}
	if len(summary.Skipped) != 0 {
		t.Fatalf("summary.Skipped = %v, want none with force", summary.Skipped)
	}

	content, err := os.ReadFile(skillFile)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(content) == "mine\n" {
		t.Fatal("SKILL.md was not overwritten with --force")
	}
	if !strings.Contains(string(content), "---") {
		t.Fatalf("overwritten SKILL.md = %q, want the embedded frontmatter", content)
	}
}

func TestInstallBuiltinSkillsReportsEveryFailure(t *testing.T) {
	workspace := t.TempDir()
	blocker := filepath.Join(workspace, "skills")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}

	source := fstest.MapFS{
		"skills/broken/SKILL.md": &fstest.MapFile{Data: []byte("---\nname: broken\n---\n")},
		"skills/solid/SKILL.md":  &fstest.MapFile{Data: []byte("---\nname: solid\n---\n")},
	}

	summary, err := installBuiltinSkills(source, "skills", workspace, false)
	if err != nil {
		t.Fatalf("installBuiltinSkills() error = %v, want per-skill failures only", err)
	}
	if len(summary.Failed) != 2 {
		t.Fatalf("summary.Failed = %v, want both skills to fail", summary.Failed)
	}
	if len(summary.Installed) != 0 {
		t.Fatalf("summary.Installed = %v, want none", summary.Installed)
	}
}

func TestInstallBuiltinSkillsMissingSourceFails(t *testing.T) {
	summary, err := installBuiltinSkills(fstest.MapFS{}, builtinSkillsEmbedDir, t.TempDir(), false)
	if err == nil {
		t.Fatal("installBuiltinSkills() = nil error, want a missing-source failure")
	}
	if len(summary.Installed) != 0 {
		t.Fatalf("summary.Installed = %v, want none", summary.Installed)
	}
}

func TestInstallBuiltinSkillsWithoutSkillDirectoriesFails(t *testing.T) {
	source := fstest.MapFS{
		"workspace/skills/README.md": &fstest.MapFile{Data: []byte("no skills here\n")},
	}

	summary, err := installBuiltinSkills(source, builtinSkillsEmbedDir, t.TempDir(), false)
	if err == nil {
		t.Fatal("installBuiltinSkills() = nil error, want a no-builtin-skills failure")
	}
	if !strings.Contains(err.Error(), "no builtin skills found") {
		t.Fatalf("error = %v, want it to report that the source ships no skills", err)
	}
	if len(summary.Installed) != 0 || len(summary.Failed) != 0 {
		t.Fatalf("summary = %+v, want no installed and no failed skills", summary)
	}
}

func TestSkillsInstallBuiltinCmdReportsSuccessForFreshWorkspace(t *testing.T) {
	workspace := t.TempDir()

	code := 1
	out := captureOutput(func() {
		code = skillsInstallBuiltinCmd(repoWorkspaceFS(), workspace)
	})

	if code != 0 {
		t.Fatalf("exit code = %d, want 0\noutput:\n%s", code, out)
	}
	if !strings.Contains(out, "Installed") {
		t.Fatalf("output = %q, want the install summary", out)
	}
	if !strings.Contains(out, filepath.Join(workspace, "skills")) && !strings.Contains(out, workspace) {
		t.Fatalf("output = %q, want it to name the target workspace", out)
	}
}

func TestSkillsInstallBuiltinCmdFailsWithoutBannerWhenNothingIsInstalled(t *testing.T) {
	code := 1
	out := captureOutput(func() {
		code = skillsInstallBuiltinCmd(fstest.MapFS{}, t.TempDir())
	})
	if !strings.Contains(out, "Failed to install builtin skills") {
		t.Fatalf("output = %q, want the failure reason", out)
	}

	if code == 0 {
		t.Fatalf("exit code = 0, want non-zero\noutput:\n%s", out)
	}
	if strings.Contains(out, "✓") {
		t.Fatalf("output = %q, want no success banner when nothing was installed", out)
	}
}

func TestSkillsInstallBuiltinCmdFailsWhenSourceShipsNoSkillDirectories(t *testing.T) {
	source := fstest.MapFS{
		"workspace/skills/README.md": &fstest.MapFile{Data: []byte("no skills here\n")},
	}

	code := 0
	out := captureOutput(func() {
		code = skillsInstallBuiltinCmd(source, t.TempDir())
	})

	if code != 1 {
		t.Fatalf("exit code = %d, want 1 when the binary ships no builtin skills\noutput:\n%s", code, out)
	}
	if !strings.Contains(out, "no builtin skills found") {
		t.Fatalf("output = %q, want the honest no-builtin-skills reason", out)
	}
	if strings.Contains(out, "✓") || strings.Contains(out, "already present") {
		t.Fatalf("output = %q, want no success banner and no already-present summary", out)
	}
}

func TestSkillsInstallBuiltinCmdIsIdempotentOnAnOnboardedWorkspace(t *testing.T) {
	workspace := t.TempDir()

	firstCode := 1
	firstOut := captureOutput(func() {
		firstCode = skillsInstallBuiltinCmd(repoWorkspaceFS(), workspace)
	})
	if firstCode != 0 {
		t.Fatalf("first run exit code = %d, want 0\noutput:\n%s", firstCode, firstOut)
	}

	code := 1
	out := captureOutput(func() {
		code = skillsInstallBuiltinCmd(repoWorkspaceFS(), workspace)
	})
	if code != 0 {
		t.Fatalf("second run exit code = %d, want 0 (already-installed is not a failure)\noutput:\n%s", code, out)
	}
	if strings.Contains(out, "✓ Installed") {
		t.Fatalf("output = %q, want no install banner on a no-op run", out)
	}
	if !strings.Contains(out, "already") {
		t.Fatalf("output = %q, want it to report that the skills are already present", out)
	}
}
func TestSkillsInstallBuiltinCmdReportsPartialFailure(t *testing.T) {
	names := embeddedBuiltinSkillNames(t)
	broken := names[0]

	workspace := t.TempDir()
	blocked := filepath.Join(workspace, "skills", broken)
	if err := os.MkdirAll(filepath.Dir(blocked), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "missing"), blocked); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	code := 0
	out := captureOutput(func() {
		code = skillsInstallBuiltinCmd(repoWorkspaceFS(), workspace)
	})

	if code != 1 {
		t.Fatalf("exit code = %d, want 1 when one builtin skill fails\noutput:\n%s", code, out)
	}
	if !strings.Contains(out, "✗ 1 builtin skill(s) failed to install") {
		t.Fatalf("output = %q, want the single-failure summary", out)
	}
	if !strings.Contains(out, "✗ "+broken+":") {
		t.Fatalf("output = %q, want it to name %q as failed", out, broken)
	}
	if strings.Contains(out, "✓ Installed") {
		t.Fatalf("output = %q, want no success banner on a partial failure", out)
	}

	for _, name := range names {
		if name == broken {
			continue
		}
		if _, err := os.Stat(filepath.Join(workspace, "skills", name, "SKILL.md")); err != nil {
			t.Errorf("stat installed %s: %v", name, err)
		}
	}
	if _, err := os.Lstat(blocked); err != nil {
		t.Errorf("lstat %s: %v, want the blocked target left untouched", blocked, err)
	}
}
