package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xilistudios/lele/pkg/skills"
	appversion "github.com/xilistudios/lele/pkg/version"
)

func main() {
	appversion.Set(version)

	configDir, remaining := parseConfigDirFlag(os.Args[1:])
	if configDir != "" {
		os.Setenv("LELE_CONFIG_DIR", configDir)
	}

	sessionID, remaining := parseSessionFlag(remaining)
	os.Args = append([]string{os.Args[0]}, remaining...)

	if len(remaining) < 1 {
		if sessionID != "" {
			tuiCmd(sessionID)
			return
		}
		printHelp()
		os.Exit(1)
	}

	command := remaining[0]

	switch command {
	case "onboard":
		onboard()
	case "agent":
		agentCmd(sessionID)
	case "gateway":
		gatewayCmd()
	case "status":
		statusCmd()
	case "migrate":
		migrateCmd()
	case "migrate-storage":
		migrateStorageCmd()
	case "auth":
		authCmd()
	case "cron":
		cronCmd()
	case "web":
		webCmd()
	case "skills":
		if len(os.Args) < 3 {
			skillsHelp()
			return
		}

		subcommand := os.Args[2]

		cfg, err := loadConfig()
		if err != nil {
			fmt.Printf("Error loading config: %v\n", err)
			os.Exit(1)
		}

		workspace := cfg.WorkspacePath()
		installer := skills.NewSkillInstaller(workspace).WithCatalogURL(cfg.Skills.CatalogURL)
		globalDir := filepath.Dir(getConfigPath())
		globalSkillsDir := filepath.Join(globalDir, "skills")
		builtinSkillsDir := filepath.Join(globalDir, "lele", "skills")
		directorySkillsDir := ""
		agentsSkillsDir := ""
		if wd, err := os.Getwd(); err == nil {
			directorySkillsDir = filepath.Join(wd, ".lele", "skills")
			agentsSkillsDir = filepath.Join(wd, ".agents", "skills")
		}
		skillsLoader := skills.NewSkillsLoader(workspace, globalSkillsDir, builtinSkillsDir, directorySkillsDir, agentsSkillsDir)

		switch subcommand {
		case "list":
			skillsListCmd(skillsLoader)
		case "install":
			skillsInstallCmd(installer)
		case "remove", "uninstall":
			if len(os.Args) < 4 {
				fmt.Println("Usage: lele skills remove <skill-name>")
				return
			}
			skillsRemoveCmd(installer, os.Args[3])
		case "install-builtin":
			if code := skillsInstallBuiltinCmd(embeddedFiles, workspace); code != 0 {
				os.Exit(code)
			}
		case "list-builtin":
			skillsListBuiltinCmd()
		case "search":
			skillsSearchCmd(installer)
		case "show":
			if len(os.Args) < 4 {
				fmt.Println("Usage: lele skills show <skill-name>")
				return
			}
			skillsShowCmd(skillsLoader, os.Args[3])
		default:
			fmt.Printf("Unknown skills command: %s\n", subcommand)
			skillsHelp()
		}
	case "client":
		clientCmd()
	case "models":
		modelsCmd()
	case "mcp":
		mcpCmd()
	case "secrets":
		secretsCmd()
	case "update":
		updateCmd()
	case "tui":
		tuiCmd(sessionID)
	case "version", "--version", "-v":
		printVersion()
	default:
		fmt.Printf("Unknown command: %s\n", command)
		printHelp()
		os.Exit(1)
	}
}

var sessionValueFlags = map[string]bool{
	"-m":        true,
	"--message": true,
}

func parseSessionFlag(args []string) (sessionID string, remaining []string) {
	if !sessionFlagAllowed(args) {
		return "", args
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return "", args
		}
		if strings.HasPrefix(arg, "--session=") {
			return strings.TrimPrefix(arg, "--session="), dropArgs(args, i, 1)
		}
		if strings.HasPrefix(arg, "-s=") {
			return strings.TrimPrefix(arg, "-s="), dropArgs(args, i, 1)
		}
		if arg == "-s" || arg == "--session" {
			if i+1 < len(args) {
				return args[i+1], dropArgs(args, i, 2)
			}
			continue
		}
		if sessionValueFlags[arg] {
			i++
		}
	}
	return "", args
}

func sessionFlagAllowed(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return false
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			return arg == "agent" || arg == "tui"
		}
		if arg == "-s" || arg == "--session" {
			i++
		}
	}
	return true
}

func dropArgs(args []string, at, width int) []string {
	remaining := make([]string, 0, len(args)-width)
	remaining = append(remaining, args[:at]...)
	remaining = append(remaining, args[at+width:]...)
	return remaining
}

func parseConfigDirFlag(args []string) (configDir string, remaining []string) {
	for i := 0; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		value, width, ok := configDirFlagAt(args, i)
		if ok {
			validateConfigDir(value)
			remaining = make([]string, 0, len(args)-width)
			remaining = append(remaining, args[:i]...)
			remaining = append(remaining, args[i+width:]...)
			return value, remaining
		}
		if args[i] == "-s" || args[i] == "--session" {
			i++
		}
	}
	return "", args
}

func configDirFlagAt(args []string, i int) (value string, width int, ok bool) {
	switch arg := args[i]; {
	case arg == "-c" || arg == "--config-dir":
		if i+1 < len(args) {
			return args[i+1], 2, true
		}
	case strings.HasPrefix(arg, "-c="):
		return strings.TrimPrefix(arg, "-c="), 1, true
	case strings.HasPrefix(arg, "--config-dir="):
		return strings.TrimPrefix(arg, "--config-dir="), 1, true
	}
	return "", 0, false
}

func validateConfigDir(configDir string) {
	if info, err := os.Stat(configDir); err != nil {
		fmt.Fprintf(os.Stderr, "Error: config directory does not exist: %s\n", configDir)
		os.Exit(1)
	} else if !info.IsDir() {
		fmt.Fprintf(os.Stderr, "Error: config path is not a directory: %s\n", configDir)
		os.Exit(1)
	}
}
