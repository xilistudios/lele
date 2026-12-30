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

func parseCLIArgs(args []string, defaultSession string) cliRunArgs {
	parsed := cliRunArgs{sessionKey: defaultSession}
	if parsed.sessionKey == "" {
		parsed.sessionKey = defaultCLISession
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "--session=") {
			parsed.sessionKey = strings.TrimPrefix(arg, "--session=")
			continue
		}
		if strings.HasPrefix(arg, "-s=") {
			parsed.sessionKey = strings.TrimPrefix(arg, "-s=")
			continue
		}
		if strings.HasPrefix(arg, "--message=") {
			parsed.message = strings.TrimPrefix(arg, "--message=")
			continue
		}
		if strings.HasPrefix(arg, "-m=") {
			parsed.message = strings.TrimPrefix(arg, "-m=")
			continue
		}
		switch arg {
		case "--debug", "-d":
			parsed.debug = true
		case "--verbose", "-v":
			parsed.verbose = true
		case "-m", "--message":
			if i+1 < len(args) {
				parsed.message = args[i+1]
				i++
			}
		case "-s", "--session":
			if i+1 < len(args) {
				parsed.sessionKey = args[i+1]
				i++
			}
		case "--agent":
			if i+1 < len(args) {
				parsed.agentID = args[i+1]
				i++
			}
		case "--model":
			if i+1 < len(args) {
				parsed.model = args[i+1]
				i++
			}
		case "--path", "--cwd":
			if i+1 < len(args) {
				parsed.path = args[i+1]
				i++
			}
		default:
			switch {
			case strings.HasPrefix(arg, "--agent="):
				parsed.agentID = strings.TrimPrefix(arg, "--agent=")
			case strings.HasPrefix(arg, "--model="):
				parsed.model = strings.TrimPrefix(arg, "--model=")
			case strings.HasPrefix(arg, "--path="):
				parsed.path = strings.TrimPrefix(arg, "--path=")
			case strings.HasPrefix(arg, "--cwd="):
				parsed.path = strings.TrimPrefix(arg, "--cwd=")
			}
		}
	}
	return parsed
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
	if err := anchorConfigDir(); err != nil {
		fmt.Fprintf(errOut, "Error: %v\n", err)
		return 1
	}
	return runAgentSession(parseCLIArgs(argv, sessionID), out, errOut)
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
