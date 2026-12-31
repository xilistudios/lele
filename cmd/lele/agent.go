package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/chzyer/readline"
	"github.com/xilistudios/lele/pkg/agent"
	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/channels"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/logger"
	"github.com/xilistudios/lele/pkg/routing"
)

const defaultCLISession = "cli:default"

type cliRunArgs struct {
	message    string
	sessionKey string
	debug      bool
	verbose    bool
	agentID    string
	model      string
	path       string
}

// parseCLIArgs parses the run-mode flags of `lele agent` (the form that
// takes -m/--message). It returns an error for any flag that is not in
// the recognised set, and for a value-taking flag left without a value
// at the end of args, instead of silently ignoring it and falling
// through to interactive mode. Recognised flags:
//
//	-d/--debug, -v/--verbose (boolean)
//	-m/--message, -s/--session, --agent, --model, --path/--cwd (value)
//	-c/--config-dir (value; global flag, already handled by main, accepted
//	here so direct callers do not see a spurious unknown-flag error)
//
// Both the bare form (-m value) and the equals form (-m=value) are
// accepted for every value flag. A lone "-" and bare positional args
// keep their previous behaviour (ignored); "--" stops flag parsing.
func parseCLIArgs(args []string, defaultSession string) (cliRunArgs, error) {
	parsed := cliRunArgs{sessionKey: defaultSession}
	if parsed.sessionKey == "" {
		parsed.sessionKey = defaultCLISession
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			// Terminator: the rest are positionals, not flags.
			return parsed, nil
		}
		switch {
		case strings.HasPrefix(arg, "--session="):
			parsed.sessionKey = strings.TrimPrefix(arg, "--session=")
			continue
		case strings.HasPrefix(arg, "-s="):
			parsed.sessionKey = strings.TrimPrefix(arg, "-s=")
			continue
		case strings.HasPrefix(arg, "--message="):
			parsed.message = strings.TrimPrefix(arg, "--message=")
			continue
		case strings.HasPrefix(arg, "-m="):
			parsed.message = strings.TrimPrefix(arg, "-m=")
			continue
		case strings.HasPrefix(arg, "--agent="):
			parsed.agentID = strings.TrimPrefix(arg, "--agent=")
			continue
		case strings.HasPrefix(arg, "--model="):
			parsed.model = strings.TrimPrefix(arg, "--model=")
			continue
		case strings.HasPrefix(arg, "--path="):
			parsed.path = strings.TrimPrefix(arg, "--path=")
			continue
		case strings.HasPrefix(arg, "--cwd="):
			parsed.path = strings.TrimPrefix(arg, "--cwd=")
			continue
		case strings.HasPrefix(arg, "--config-dir="), strings.HasPrefix(arg, "-c="):
			// Global flag handled by main before dispatch; accept and ignore.
			continue
		}
		switch arg {
		case "--debug", "-d":
			parsed.debug = true
		case "--verbose", "-v":
			parsed.verbose = true
		case "-m", "--message":
			value, err := flagValue(args, &i, arg)
			if err != nil {
				return parsed, err
			}
			parsed.message = value
		case "-s", "--session":
			value, err := flagValue(args, &i, arg)
			if err != nil {
				return parsed, err
			}
			parsed.sessionKey = value
		case "--agent":
			value, err := flagValue(args, &i, arg)
			if err != nil {
				return parsed, err
			}
			parsed.agentID = value
		case "--model":
			value, err := flagValue(args, &i, arg)
			if err != nil {
				return parsed, err
			}
			parsed.model = value
		case "--path", "--cwd":
			value, err := flagValue(args, &i, arg)
			if err != nil {
				return parsed, err
			}
			parsed.path = value
		case "-c", "--config-dir":
			// Global flag handled by main before dispatch; accept and
			// ignore, but still require its value like any other flag.
			if _, err := flagValue(args, &i, arg); err != nil {
				return parsed, err
			}
		default:
			if strings.HasPrefix(arg, "-") && arg != "-" {
				return parsed, fmt.Errorf("unknown flag %q for lele agent", unknownFlagName(arg))
			}
			// Bare positional args are ignored, as before.
		}
	}
	return parsed, nil
}

// flagValue consumes the argument following the flag at *i and advances
// *i to it. It reports an error when the flag is the last argument, so
// a missing value is a usage error instead of a silent fall-through.
func flagValue(args []string, i *int, flag string) (string, error) {
	if *i+1 >= len(args) {
		return "", fmt.Errorf("%s requires a value", flag)
	}
	*i++
	return args[*i], nil
}

// unknownFlagName reports the flag part of an unrecognised argument,
// dropping any "=value" suffix so "--bogus=42" is reported as "--bogus".
func unknownFlagName(arg string) string {
	if idx := strings.Index(arg, "="); idx >= 0 {
		return arg[:idx]
	}
	return arg
}

func availableAgentIDs(cfg *config.Config) []string {
	seen := make(map[string]bool)
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	for i := range cfg.Agents.List {
		add(routing.NormalizeAgentID(cfg.Agents.List[i].ID))
	}
	add(routing.ConfiguredDefaultAgentID(cfg))
	sort.Strings(ids)
	return ids
}

func validateAgentID(cfg *config.Config, agentID string) error {
	available := availableAgentIDs(cfg)
	for _, id := range available {
		if id == agentID {
			return nil
		}
	}
	return fmt.Errorf("unknown agent %q (available: %s)", agentID, strings.Join(available, ", "))
}

func expandHomePath(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}

func enterWorkingDir(path string) error {
	expanded, err := expandHomePath(path)
	if err != nil {
		return fmt.Errorf("--path %s is not a directory", path)
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return fmt.Errorf("--path %s is not a directory", path)
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("--path %s is not a directory", path)
	}
	return os.Chdir(abs)
}

func applySessionHints(prov channels.AgentProvidable, sessionKey, agentID, model string, out io.Writer) error {
	if agentID != "" {
		prov.PinSessionAgent(sessionKey, agentID)
	}
	if model == "" {
		return nil
	}
	resolved := prov.SetSessionModel(sessionKey, model)
	if resolved == "" {
		return fmt.Errorf("could not set model %q for session %s", model, sessionKey)
	}
	if out != nil {
		fmt.Fprintf(out, "Model: %s\n", resolved)
	}
	return nil
}

const configDirEnv = "LELE_CONFIG_DIR"

func anchorConfigDir() error {
	raw := os.Getenv(configDirEnv)
	if raw == "" {
		return nil
	}
	abs, err := filepath.Abs(config.GetLeleDir())
	if err != nil {
		return fmt.Errorf("resolving config directory %s: %w", raw, err)
	}
	if err := os.Setenv(configDirEnv, abs); err != nil {
		return fmt.Errorf("anchoring config directory %s: %w", abs, err)
	}
	return nil
}

var agentCmd = func(sessionID string) {
	if code := runAgentCommand(sessionID, os.Args[2:], os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

func runAgentCommand(sessionID string, argv []string, out, errOut io.Writer) int {
	if name, rest, ok := agentSubcommand(argv); ok {
		return agentControlMain(name, rest, sessionID, out, errOut)
	}
	parsed, err := parseCLIArgs(argv, sessionID)
	if err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return 1
	}
	if err := anchorConfigDir(); err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return 1
	}
	return runAgentSession(parsed, out, errOut)
}

func runAgentSession(args cliRunArgs, out, errOut io.Writer) int {
	logger.SetQuiet(true)

	if args.debug {
		logger.SetLevel(logger.DEBUG)
		logger.SetQuiet(false)
		fmt.Fprintln(out, "🔍 Debug mode enabled")
	} else if args.verbose {
		logger.SetLevel(logger.INFO)
		logger.SetQuiet(false)
	}

	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintf(out, "Error loading config: %v\n", err)
		return 1
	}

	if args.path != "" {
		if err := enterWorkingDir(args.path); err != nil {
			fmt.Fprintf(errOut, "Error: %v\n", err)
			return 1
		}
	}

	if args.agentID != "" {
		if err := validateAgentID(cfg, args.agentID); err != nil {
			fmt.Fprintf(errOut, "Error: %v\n", err)
			return 1
		}
	}

	setupFileLogging(cfg)

	msgBus := bus.NewMessageBus()

	dbPath := defaultDBPath()
	s, storeCleanup, storeErr := openSharedStore(dbPath, "agent-loop")
	if storeErr != nil {
		log.Printf("Failed to open SQLite store at %s: %v — falling back to JSON storage", dbPath, storeErr)
	}
	defer storeCleanup()
	agentLoop := agent.NewAgentLoopWithStore(cfg, msgBus, s)
	defer agentLoop.Stop()
	registerCronTool(agentLoop, cfg)

	hintOut := io.Writer(nil)
	if args.debug || args.verbose {
		hintOut = errOut
	}
	if err := applySessionHints(agentLoop.GetProvidable(), args.sessionKey, args.agentID, args.model, hintOut); err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return 1
	}

	startupInfo := agentLoop.GetStartupInfo()
	toolsInfo, _ := startupInfo["tools"].(map[string]interface{})
	skillsInfo, _ := startupInfo["skills"].(map[string]interface{})
	if toolsInfo == nil {
		toolsInfo = map[string]interface{}{"count": 0}
	}
	if skillsInfo == nil {
		skillsInfo = map[string]interface{}{"available": 0, "total": 0}
	}
	logger.InfoCF("agent", "Agent initialized",
		map[string]interface{}{
			"tools_count":      toolsInfo["count"],
			"skills_total":     skillsInfo["total"],
			"skills_available": skillsInfo["available"],
		})

	if args.message != "" {
		ctx := context.Background()
		response, err := agentLoop.GetProvidable().ProcessDirect(ctx, args.message, args.sessionKey)
		if err != nil {
			fmt.Fprintf(out, "Error: %v\n", err)
			return 1
		}
		fmt.Fprintf(out, "\n%s\n", response)
		return 0
	}

	fmt.Fprintf(out, "Interactive mode (Ctrl+C to exit)\n\n")
	interactiveMode(agentLoop, args.sessionKey)
	return 0
}

func interactiveMode(agentLoop *agent.AgentLoop, sessionKey string) {
	prompt := "You: "

	rl, err := readline.NewEx(&readline.Config{
		Prompt:          prompt,
		HistoryFile:     filepath.Join(os.TempDir(), ".lele_history"),
		HistoryLimit:    100,
		InterruptPrompt: "^C",
		EOFPrompt:       "exit",
	})

	if err != nil {
		fmt.Printf("Error initializing readline: %v\n", err)
		fmt.Println("Falling back to simple input mode...")
		simpleInteractiveMode(agentLoop, sessionKey)
		return
	}
	defer rl.Close()

	for {
		line, err := rl.Readline()
		if err != nil {
			if err == readline.ErrInterrupt || err == io.EOF {
				fmt.Println("\nGoodbye!")
				return
			}
			fmt.Printf("Error reading input: %v\n", err)
			continue
		}

		input := strings.TrimSpace(line)
		if input == "" {
			continue
		}

		if input == "exit" || input == "quit" {
			fmt.Println("Goodbye!")
			return
		}

		ctx := context.Background()
		response, err := agentLoop.GetProvidable().ProcessDirect(ctx, input, sessionKey)
		if err != nil {
			fmt.Printf("Error: %v\n", err)
			continue
		}

		fmt.Printf("\n%s\n\n", response)
	}
}

func simpleInteractiveMode(agentLoop *agent.AgentLoop, sessionKey string) {
	reader := bufio.NewReader(os.Stdin)
	for {
		fmt.Printf("You: ")
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				fmt.Println("\nGoodbye!")
				return
			}
			fmt.Printf("Error reading input: %v\n", err)
			continue
		}

		input := strings.TrimSpace(line)
		if input == "" {
			continue
		}

		if input == "exit" || input == "quit" {
			fmt.Println("Goodbye!")
			return
		}

		ctx := context.Background()
		response, err := agentLoop.GetProvidable().ProcessDirect(ctx, input, sessionKey)
		if err != nil {
			fmt.Printf("Error: %v\n", err)
			continue
		}

		fmt.Printf("\n%s\n\n", response)
	}
}
