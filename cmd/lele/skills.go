package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xilistudios/lele/pkg/skills"
)

const builtinSkillsEmbedDir = "workspace/skills"

type builtinSkillFailure struct {
	Name string
	Err  error
}

type builtinSkillsInstall struct {
	Installed []string
	Skipped   []string
	Failed    []builtinSkillFailure
}

func skillsHelp() {
	fmt.Println("\nSkills commands:")
	fmt.Println("  list                    List installed skills")
	fmt.Println("  install <repo>          Install a skill's SKILL.md from GitHub")
	fmt.Println("  install-builtin [--force] Copy the embedded builtin skills to the workspace")
	fmt.Println("  list-builtin             List available builtin skills")
	fmt.Println("  remove <name>           Remove installed skill")
	fmt.Println("  search                  Search available skills")
	fmt.Println("  show <name>             Show skill details")
	fmt.Println()
	fmt.Println("Examples:")
	fmt.Println("  lele skills list")
	fmt.Println("  lele skills install xilistudios/awesome-lele/skills/memory")
	fmt.Println("  lele skills install-builtin")
	fmt.Println("  lele skills install-builtin --force")
	fmt.Println("  lele skills list-builtin")
	fmt.Println("  lele skills remove weather")
}

func skillsListCmd(loader *skills.SkillsLoader) {
	allSkills := loader.ListSkills()

	if len(allSkills) == 0 {
		fmt.Println("No skills installed.")
		return
	}

	fmt.Println("\nInstalled Skills:")
	fmt.Println("------------------")
	for _, skill := range allSkills {
		fmt.Printf("  ✓ %s (%s)\n", skill.Name, skill.Source)
		if skill.Description != "" {
			fmt.Printf("    %s\n", skill.Description)
		}
	}
}

func skillsInstallCmd(installer *skills.SkillInstaller) {
	if len(os.Args) < 4 {
		fmt.Println("Usage: lele skills install <github-repo>")
		fmt.Println("Example: lele skills install xilistudios/awesome-lele/skills/memory")
		fmt.Println("Installs SKILL.md only; other files in the skill directory are not copied.")
		return
	}

	repo := os.Args[3]
	fmt.Printf("Installing skill from %s...\n", repo)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := installer.InstallFromGitHub(ctx, repo); err != nil {
		fmt.Printf("✗ Failed to install skill: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("✓ Skill '%s' installed successfully!\n", filepath.Base(repo))
}

func skillsRemoveCmd(installer *skills.SkillInstaller, skillName string) {
	fmt.Printf("Removing skill '%s'...\n", skillName)

	if err := installer.Uninstall(skillName); err != nil {
		fmt.Printf("✗ Failed to remove skill: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("✓ Skill '%s' removed successfully!\n", skillName)
}

func installBuiltinSkills(builtinFS fs.FS, sourceDir, workspace string, force bool) (builtinSkillsInstall, error) {
	summary := builtinSkillsInstall{}

	entries, err := fs.ReadDir(builtinFS, sourceDir)
	if err != nil {
		return summary, fmt.Errorf("read builtin skills from %s: %w", sourceDir, err)
	}

	skillNames := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			skillNames = append(skillNames, entry.Name())
		}
	}
	if len(skillNames) == 0 {
		return summary, fmt.Errorf("no builtin skills found in %s", sourceDir)
	}

	workspaceSkillsDir := filepath.Join(workspace, "skills")

	for _, name := range skillNames {
		skillSource := sourceDir + "/" + name
		skillTarget := filepath.Join(workspaceSkillsDir, name)

		_, statErr := os.Stat(skillTarget)
		switch {
		case statErr == nil && !force:
			summary.Skipped = append(summary.Skipped, name)
			continue
		case statErr == nil:
			if err := os.RemoveAll(skillTarget); err != nil {
				summary.Failed = append(summary.Failed, builtinSkillFailure{Name: name, Err: err})
				continue
			}
		case !os.IsNotExist(statErr):
			summary.Failed = append(summary.Failed, builtinSkillFailure{Name: name, Err: statErr})
			continue
		}

		if err := copySkillTree(builtinFS, skillSource, skillTarget); err != nil {
			summary.Failed = append(summary.Failed, builtinSkillFailure{Name: name, Err: err})
			continue
		}

		summary.Installed = append(summary.Installed, name)
	}

	return summary, nil
}

func skillInstallBuiltinForceFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--force" || arg == "-f" {
			return true
		}
	}
	return false
}

func copySkillTree(builtinFS fs.FS, sourceDir, targetDir string) error {
	return fs.WalkDir(builtinFS, sourceDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		relative := strings.TrimPrefix(strings.TrimPrefix(path, sourceDir), "/")
		target := filepath.Join(targetDir, filepath.FromSlash(relative))

		if entry.IsDir() {
			return os.MkdirAll(target, 0755)
		}

		data, err := fs.ReadFile(builtinFS, path)
		if err != nil {
			return err
		}

		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}

		return os.WriteFile(target, data, 0644)
	})
}

func skillsInstallBuiltinCmd(builtinFS fs.FS, workspace string) int {
	force := skillInstallBuiltinForceFlag(os.Args[3:])
	target := filepath.Join(workspace, "skills")

	fmt.Printf("Copying builtin skills to %s...\n", target)

	summary, err := installBuiltinSkills(builtinFS, builtinSkillsEmbedDir, workspace, force)

	for _, name := range summary.Installed {
		fmt.Printf("  ✓ %s\n", name)
	}
	for _, name := range summary.Skipped {
		fmt.Printf("  ⊘ %s (already present, use --force to overwrite)\n", name)
	}
	for _, failure := range summary.Failed {
		fmt.Printf("  ✗ %s: %v\n", failure.Name, failure.Err)
	}

	if err != nil {
		fmt.Printf("\n✗ Failed to install builtin skills: %v\n", err)
		return 1
	}
	if len(summary.Failed) > 0 {
		fmt.Printf("\n✗ %d builtin skill(s) failed to install\n", len(summary.Failed))
		return 1
	}
	if len(summary.Installed) == 0 {
		fmt.Printf("\n⊘ Nothing installed: all %d builtin skill(s) are already present.\n", len(summary.Skipped))
		return 0
	}

	fmt.Printf("\n✓ Installed %d builtin skill(s) into %s\n", len(summary.Installed), target)
	fmt.Println("Now you can use them in your workspace.")
	return 0
}

func skillsListBuiltinCmd() {
	cfg, err := loadConfig()
	if err != nil {
		fmt.Printf("Error loading config: %v\n", err)
		return
	}
	builtinSkillsDir := filepath.Join(filepath.Dir(cfg.WorkspacePath()), "lele", "skills")

	fmt.Println("\nAvailable Builtin Skills:")
	fmt.Println("-----------------------")

	entries, err := os.ReadDir(builtinSkillsDir)
	if err != nil {
		fmt.Printf("Error reading builtin skills: %v\n", err)
		return
	}

	if len(entries) == 0 {
		fmt.Println("No builtin skills available.")
		return
	}

	for _, entry := range entries {
		if entry.IsDir() {
			skillName := entry.Name()
			skillFile := filepath.Join(builtinSkillsDir, skillName, "SKILL.md")

			description := "No description"
			if _, err := os.Stat(skillFile); err == nil {
				data, err := os.ReadFile(skillFile)
				if err == nil {
					content := string(data)
					if idx := strings.Index(content, "\n"); idx > 0 {
						firstLine := content[:idx]
						if strings.Contains(firstLine, "description:") {
							descLine := strings.Index(content[idx:], "\n")
							if descLine > 0 {
								description = strings.TrimSpace(content[idx+descLine : idx+descLine])
							}
						}
					}
				}
			}
			status := "✓"
			fmt.Printf("  %s  %s\n", status, entry.Name())
			if description != "" {
				fmt.Printf("     %s\n", description)
			}
		}
	}
}

func skillsSearchCmd(installer *skills.SkillInstaller) {
	fmt.Println("Searching for available skills...")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	availableSkills, err := installer.ListAvailableSkills(ctx)
	if err != nil {
		fmt.Printf("✗ Failed to fetch skills list: %v\n", err)
		return
	}

	if len(availableSkills) == 0 {
		fmt.Println("No skills available.")
		return
	}

	fmt.Printf("\nAvailable Skills (%d):\n", len(availableSkills))
	fmt.Println("--------------------")
	for _, skill := range availableSkills {
		fmt.Printf("  📦 %s\n", skill.Name)
		fmt.Printf("     %s\n", skill.Description)
		fmt.Printf("     Repo: %s\n", skill.Repository)
		if skill.Author != "" {
			fmt.Printf("     Author: %s\n", skill.Author)
		}
		if len(skill.Tags) > 0 {
			fmt.Printf("     Tags: %v\n", skill.Tags)
		}
		fmt.Println()
	}
}

func skillsShowCmd(loader *skills.SkillsLoader, skillName string) {
	content, ok := loader.LoadSkill(skillName)
	if !ok {
		fmt.Printf("✗ Skill '%s' not found\n", skillName)
		return
	}

	fmt.Printf("\n📦 Skill: %s\n", skillName)
	fmt.Println("----------------------")
	fmt.Println(content)
}
