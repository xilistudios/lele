package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/chzyer/readline"
	"github.com/xilistudios/lele/pkg/agent"
	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/logger"
)

const defaultCLISession = "cli:default"

func parseCLIArgs(args []string, defaultSession string) (message, sessionKey string, debug bool, verbose bool) {
	sessionKey = defaultSession
	if sessionKey == "" {
		sessionKey = defaultCLISession
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "--session=") {
			sessionKey = strings.TrimPrefix(arg, "--session=")
			continue
		}
		if strings.HasPrefix(arg, "-s=") {
			sessionKey = strings.TrimPrefix(arg, "-s=")
			continue
		}
		if strings.HasPrefix(arg, "--message=") {
			message = strings.TrimPrefix(arg, "--message=")
			continue
		}
		if strings.HasPrefix(arg, "-m=") {
			message = strings.TrimPrefix(arg, "-m=")
			continue
		}
		switch arg {
		case "--debug", "-d":
			debug = true
		case "--verbose", "-v":
			verbose = true
		case "-m", "--message":
			if i+1 < len(args) {
				message = args[i+1]
				i++
			}
		case "-s", "--session":
			if i+1 < len(args) {
				sessionKey = args[i+1]
				i++
			}
		}
	}
	return message, sessionKey, debug, verbose
}

var agentCmd = func(sessionID string) {
	message, sessionKey, debug, verbose := parseCLIArgs(os.Args[2:], sessionID)

	logger.SetQuiet(true)

	if debug {
		logger.SetLevel(logger.DEBUG)
		logger.SetQuiet(false)
		fmt.Println("🔍 Debug mode enabled")
	} else if verbose {
		logger.SetLevel(logger.INFO)
		logger.SetQuiet(false)
	}

	cfg, err := loadConfig()
	if err != nil {
		fmt.Printf("Error loading config: %v\n", err)
		os.Exit(1)
	}

	setupFileLogging(cfg)

	msgBus := bus.NewMessageBus()

	dbPath := defaultDBPath()
	s, storeCleanup, storeErr := openSharedStore(dbPath, "agent-loop")
	if storeErr != nil {
		log.Printf("Failed to open SQLite store at %s: %v — falling back to JSON storage", dbPath, storeErr)
	}
	if s == nil {
		defer storeCleanup()
	}
	agentLoop := agent.NewAgentLoopWithStore(cfg, msgBus, s)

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

	if message != "" {
		ctx := context.Background()
		response, err := agentLoop.GetProvidable().ProcessDirect(ctx, message, sessionKey)
		if err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("\n%s\n", response)
	} else {
		fmt.Printf("Interactive mode (Ctrl+C to exit)\n\n")
		interactiveMode(agentLoop, sessionKey)
	}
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
