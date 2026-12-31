package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xilistudios/lele/pkg/agent"
	"github.com/xilistudios/lele/pkg/auth"
	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/mcp"
	"github.com/xilistudios/lele/pkg/skills"
)

func TestParseCLIArgs_Default(t *testing.T) {
	args, err := parseCLIArgs([]string{}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.message != "" {
		t.Errorf("message = %q, want %q", args.message, "")
	}
	if args.sessionKey != "cli:default" {
		t.Errorf("session = %q, want %q", args.sessionKey, "cli:default")
	}
	if args.verbose {
		t.Error("verbose = true, want false")
	}
	if args.debug {
		t.Error("debug = true, want false")
	}
}

func TestParseCLIArgs_MessageShort(t *testing.T) {
	args, err := parseCLIArgs([]string{"-m", "hello world"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.message != "hello world" {
		t.Errorf("message = %q, want %q", args.message, "hello world")
	}
	if args.sessionKey != "cli:default" {
		t.Errorf("session = %q, want %q", args.sessionKey, "cli:default")
	}
}

func TestParseCLIArgs_MessageLong(t *testing.T) {
	args, err := parseCLIArgs([]string{"--message", "test message"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.message != "test message" {
		t.Errorf("message = %q, want %q", args.message, "test message")
	}
	if args.sessionKey != "cli:default" {
		t.Errorf("session = %q, want %q", args.sessionKey, "cli:default")
	}
}

func TestParseCLIArgs_SessionShort(t *testing.T) {
	args, err := parseCLIArgs([]string{"-s", "my-session"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.message != "" {
		t.Errorf("message = %q, want %q", args.message, "")
	}
	if args.sessionKey != "my-session" {
		t.Errorf("session = %q, want %q", args.sessionKey, "my-session")
	}
}

func TestParseCLIArgs_SessionLong(t *testing.T) {
	args, err := parseCLIArgs([]string{"--session", "custom-session"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.message != "" {
		t.Errorf("message = %q, want %q", args.message, "")
	}
	if args.sessionKey != "custom-session" {
		t.Errorf("session = %q, want %q", args.sessionKey, "custom-session")
	}
}

func TestParseCLIArgs_DebugFlag(t *testing.T) {
	args, err := parseCLIArgs([]string{"--debug"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if !args.debug {
		t.Error("debug = false, want true")
	}
}

func TestParseCLIArgs_DebugShort(t *testing.T) {
	args, err := parseCLIArgs([]string{"-d"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if !args.debug {
		t.Error("debug = false, want true")
	}
}

func TestParseCLIArgs_DebugAndVerboseCombined(t *testing.T) {
	args, err := parseCLIArgs([]string{"--debug", "--verbose"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if !args.debug {
		t.Error("debug = false, want true")
	}
	if !args.verbose {
		t.Error("verbose = false, want true")
	}
}

func TestParseCLIArgs_VerboseAndDebugCombined(t *testing.T) {
	args, err := parseCLIArgs([]string{"-v", "-d"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if !args.debug {
		t.Error("debug = false, want true")
	}
	if !args.verbose {
		t.Error("verbose = false, want true")
	}
}

func TestParseCLIArgs_VerboseFlag(t *testing.T) {
	args, err := parseCLIArgs([]string{"--verbose"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if !args.verbose {
		t.Error("verbose = false, want true")
	}
}

func TestParseCLIArgs_VerboseShort(t *testing.T) {
	args, err := parseCLIArgs([]string{"-v"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if !args.verbose {
		t.Error("verbose = false, want true")
	}
}

func TestParseCLIArgs_AllFlags(t *testing.T) {
	args, err := parseCLIArgs([]string{
		"-d", "-v", "-m", "hello", "-s", "test-sess",
	}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.message != "hello" {
		t.Errorf("message = %q, want %q", args.message, "hello")
	}
	if args.sessionKey != "test-sess" {
		t.Errorf("session = %q, want %q", args.sessionKey, "test-sess")
	}
	if !args.debug {
		t.Error("debug = false, want true")
	}
	if !args.verbose {
		t.Error("verbose = false, want true")
	}
}

func TestParseCLIArgs_UnknownFlagRejected(t *testing.T) {
	// M2: an unrecognised flag must be a usage error, not silently
	// ignored (the old behaviour ran the message anyway).
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "long flag", args: []string{"--bogus", "-m", "hi"}, want: `unknown flag "--bogus" for lele agent`},
		{name: "long flag with equals", args: []string{"--bogus=42", "-m", "hi"}, want: `unknown flag "--bogus" for lele agent`},
		{name: "short flag", args: []string{"-z", "-m", "hi"}, want: `unknown flag "-z" for lele agent`},
		{name: "typo of --model", args: []string{"--modle", "x", "-m", "hi"}, want: `unknown flag "--modle" for lele agent`},
		{name: "typo of --session", args: []string{"--sesssion", "x", "-m", "hi"}, want: `unknown flag "--sesssion" for lele agent`},
		{name: "unknown flag after a valid one", args: []string{"-m", "hi", "--bogus"}, want: `unknown flag "--bogus" for lele agent`},
		{name: "combined short flags are not recognised", args: []string{"-dv", "-m", "hi"}, want: `unknown flag "-dv" for lele agent`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := parseCLIArgs(tt.args, ""); err == nil {
				t.Fatalf("parseCLIArgs(%v) error = nil, want %q", tt.args, tt.want)
			} else if err.Error() != tt.want {
				t.Errorf("parseCLIArgs(%v) error = %q, want %q", tt.args, err.Error(), tt.want)
			}
		})
	}
}

func TestParseCLIArgs_MessageMissingValue(t *testing.T) {
	// M2: `agent -m` / `--message` with no following argument is a
	// usage error, not interactive mode.
	for _, args := range [][]string{{"-m"}, {"--message"}} {
		if _, err := parseCLIArgs(args, ""); err == nil {
			t.Errorf("parseCLIArgs(%v) error = nil, want a missing-value error", args)
		} else if !strings.Contains(err.Error(), "requires a value") {
			t.Errorf("parseCLIArgs(%v) error = %q, want a 'requires a value' error", args, err.Error())
		}
	}
}

func TestParseCLIArgs_SessionMissingValue(t *testing.T) {
	if _, err := parseCLIArgs([]string{"-s"}, ""); err == nil {
		t.Fatal("parseCLIArgs([-s]) error = nil, want a missing-value error")
	} else if !strings.Contains(err.Error(), "-s requires a value") {
		t.Errorf("parseCLIArgs([-s]) error = %q, want a '-s requires a value' error", err.Error())
	}
}

func TestParseCLIArgs_ValueFlagMissingValue(t *testing.T) {
	// Every value-taking flag, not just -m/-s, errors at end of args.
	for _, args := range [][]string{
		{"--session"}, {"--agent"}, {"--model"}, {"--path"}, {"--cwd"}, {"-c"}, {"--config-dir"},
	} {
		if _, err := parseCLIArgs(args, ""); err == nil {
			t.Errorf("parseCLIArgs(%v) error = nil, want a missing-value error", args)
		} else if !strings.Contains(err.Error(), "requires a value") {
			t.Errorf("parseCLIArgs(%v) error = %q, want a 'requires a value' error", args, err.Error())
		}
	}
}

func TestParseCLIArgs_RecognisedFlagsStillParse(t *testing.T) {
	// M2 guard: rejecting unknown flags must not break valid flags,
	// their values, or a message/session in either order.
	args, err := parseCLIArgs([]string{"-m", "hi", "-s", "x"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.message != "hi" || args.sessionKey != "x" {
		t.Errorf("parseCLIArgs(-m hi -s x) = message %q session %q, want %q / %q", args.message, args.sessionKey, "hi", "x")
	}

	args, err = parseCLIArgs([]string{
		"--agent", "coder", "--model=anthropic:claude-sonnet", "--path", "/tmp/project",
		"-m", "run", "--session", "work", "-v", "-d",
	}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.agentID != "coder" || args.model != "anthropic:claude-sonnet" || args.path != "/tmp/project" ||
		args.message != "run" || args.sessionKey != "work" || !args.verbose || !args.debug {
		t.Errorf("combined parse = %+v, want agent coder, model anthropic:claude-sonnet, path /tmp/project, message run, session work, verbose+debug", args)
	}

	// The global -c/--config-dir flag is accepted (main handles it
	// before dispatch) and does not consume the message.
	args, err = parseCLIArgs([]string{"-c", "/tmp/cfg", "-m", "hi"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs with -c: %v", err)
	}
	if args.message != "hi" {
		t.Errorf("message = %q, want %q", args.message, "hi")
	}
}

func TestParseCLIArgs_MessageWithSession(t *testing.T) {
	args, err := parseCLIArgs([]string{
		"-m", "query", "-s", "work-session",
	}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.message != "query" {
		t.Errorf("message = %q, want %q", args.message, "query")
	}
	if args.sessionKey != "work-session" {
		t.Errorf("session = %q, want %q", args.sessionKey, "work-session")
	}
}

func TestParseCLIArgs_SessionWithMessage(t *testing.T) {
	args, err := parseCLIArgs([]string{
		"-s", "work-session", "-m", "query",
	}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.message != "query" {
		t.Errorf("message = %q, want %q", args.message, "query")
	}
	if args.sessionKey != "work-session" {
		t.Errorf("session = %q, want %q", args.sessionKey, "work-session")
	}
}

func TestParseCLIArgs_DebugFlagMultipleTimes(t *testing.T) {
	args, err := parseCLIArgs([]string{"--debug", "-d"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if !args.debug {
		t.Error("debug = false, want true")
	}
}

func TestParseCLIArgs_OnlyFlagsNoArgs(t *testing.T) {
	args, err := parseCLIArgs([]string{"-d", "-s", "cli:default"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.message != "" {
		t.Errorf("message = %q, want %q", args.message, "")
	}
	if args.sessionKey != "cli:default" {
		t.Errorf("session = %q, want %q", args.sessionKey, "cli:default")
	}
	if !args.debug {
		t.Error("debug = false, want true")
	}
}

func TestParseCLIArgs_EqualsSyntax(t *testing.T) {
	args, err := parseCLIArgs([]string{"--session=574f2fc5-3e50-4415-9e7d-aa70e4d4ab36", "--message=hello"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.sessionKey != "574f2fc5-3e50-4415-9e7d-aa70e4d4ab36" {
		t.Errorf("session = %q, want %q", args.sessionKey, "574f2fc5-3e50-4415-9e7d-aa70e4d4ab36")
	}
	if args.message != "hello" {
		t.Errorf("msg = %q, want %q", args.message, "hello")
	}

	args2, err := parseCLIArgs([]string{"-s=test-session", "-m=world"}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args2.sessionKey != "test-session" {
		t.Errorf("session = %q, want %q", args2.sessionKey, "test-session")
	}
	if args2.message != "world" {
		t.Errorf("msg = %q, want %q", args2.message, "world")
	}
}

func TestParseCLIArgs_AgentAndModelAndPath(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantAgent string
		wantModel string
		wantPath  string
	}{
		{name: "agent with a separate value", args: []string{"--agent", "coder"}, wantAgent: "coder"},
		{name: "agent with equals", args: []string{"--agent=coder"}, wantAgent: "coder"},
		{name: "model with a separate value", args: []string{"--model", "anthropic:claude-sonnet"}, wantModel: "anthropic:claude-sonnet"},
		{name: "model with equals", args: []string{"--model=anthropic:claude-sonnet"}, wantModel: "anthropic:claude-sonnet"},
		{name: "path with a separate value", args: []string{"--path", "/tmp/project"}, wantPath: "/tmp/project"},
		{name: "path with equals", args: []string{"--path=/tmp/project"}, wantPath: "/tmp/project"},
		{name: "cwd alias with a separate value", args: []string{"--cwd", "/tmp/project"}, wantPath: "/tmp/project"},
		{name: "cwd alias with equals", args: []string{"--cwd=/tmp/project"}, wantPath: "/tmp/project"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args, err := parseCLIArgs(tt.args, "")
			if err != nil {
				t.Fatalf("parseCLIArgs: %v", err)
			}
			if args.agentID != tt.wantAgent {
				t.Errorf("agentID = %q, want %q", args.agentID, tt.wantAgent)
			}
			if args.model != tt.wantModel {
				t.Errorf("model = %q, want %q", args.model, tt.wantModel)
			}
			if args.path != tt.wantPath {
				t.Errorf("path = %q, want %q", args.path, tt.wantPath)
			}
			if args.sessionKey != "cli:default" {
				t.Errorf("session = %q, want %q", args.sessionKey, "cli:default")
			}
		})
	}
}

func TestParseCLIArgs_AgentModelPathCombined(t *testing.T) {
	args, err := parseCLIArgs([]string{
		"--agent", "coder",
		"--model=anthropic:claude-sonnet",
		"--path", "/tmp/project",
		"-m", "run",
		"-s", "work",
		"-v",
	}, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.agentID != "coder" {
		t.Errorf("agentID = %q, want %q", args.agentID, "coder")
	}
	if args.model != "anthropic:claude-sonnet" {
		t.Errorf("model = %q, want %q", args.model, "anthropic:claude-sonnet")
	}
	if args.path != "/tmp/project" {
		t.Errorf("path = %q, want %q", args.path, "/tmp/project")
	}
	if args.message != "run" {
		t.Errorf("message = %q, want %q", args.message, "run")
	}
	if args.sessionKey != "work" {
		t.Errorf("session = %q, want %q", args.sessionKey, "work")
	}
	if !args.verbose {
		t.Error("verbose = false, want true")
	}
}

func TestParseCLIArgs_MessageListStaysRunMode(t *testing.T) {
	for _, argv := range [][]string{
		{"-m", "list"},
		{"--message", "list"},
		{"--message=list"},
		{"-m=list"},
	} {
		if _, _, ok := agentSubcommand(argv); ok {
			t.Fatalf("agentSubcommand(%v) routed the message to a gateway subcommand", argv)
		}
		args, err := parseCLIArgs(argv, "")
		if err != nil {
			t.Fatalf("parseCLIArgs: %v", err)
		}
		if args.message != "list" {
			t.Errorf("parseCLIArgs(%v).message = %q, want %q", argv, args.message, "list")
		}
	}
}

func TestAgentSessionFlagReachesAgentCmd(t *testing.T) {
	tests := []struct {
		name string
		argv []string
	}{
		{name: "global flag before the subcommand", argv: []string{"-s", "project-a", "agent", "-m", "hi"}},
		{name: "short flag after the subcommand", argv: []string{"agent", "-s", "project-a", "-m", "hi"}},
		{name: "short flag with equals after the subcommand", argv: []string{"agent", "-s=project-a", "-m", "hi"}},
		{name: "long flag with equals after the subcommand", argv: []string{"agent", "--session=project-a", "-m", "hi"}},
		{name: "long flag with a separate value after the subcommand", argv: []string{"agent", "--session", "project-a", "-m", "hi"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sessionID, remaining := parseSessionFlag(tt.argv)
			if len(remaining) == 0 || remaining[0] != "agent" {
				t.Fatalf("parseSessionFlag(%v) left %v, want the agent subcommand first", tt.argv, remaining)
			}
			args, err := parseCLIArgs(remaining[1:], sessionID)
			if err != nil {
				t.Fatalf("parseCLIArgs: %v", err)
			}
			if args.sessionKey != "project-a" {
				t.Errorf("lele agent ran with session %q, want the requested %q", args.sessionKey, "project-a")
			}
		})
	}
}

func TestParseCLIArgs_DefaultSession(t *testing.T) {
	args, err := parseCLIArgs(nil, "project-a")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.sessionKey != "project-a" {
		t.Errorf("session = %q, want the globally requested %q", args.sessionKey, "project-a")
	}

	args, err = parseCLIArgs([]string{"-s", "explicit"}, "project-a")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.sessionKey != "explicit" {
		t.Errorf("session = %q, want the per-command %q", args.sessionKey, "explicit")
	}

	args, err = parseCLIArgs(nil, "")
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if args.sessionKey != "cli:default" {
		t.Errorf("session = %q, want the fallback %q", args.sessionKey, "cli:default")
	}
}

func TestAvailableAgentIDs_ConfiguredAndDefault(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Agents.List = []config.AgentConfig{{ID: "zeta"}, {ID: "alpha", Default: true}}

	ids := availableAgentIDs(cfg)
	want := []string{"alpha", "zeta"}
	if len(ids) != len(want) {
		t.Fatalf("availableAgentIDs = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("availableAgentIDs = %v, want %v", ids, want)
		}
	}

	empty := config.DefaultConfig()
	emptyIDs := availableAgentIDs(empty)
	if len(emptyIDs) != 1 || emptyIDs[0] != "main" {
		t.Fatalf("availableAgentIDs(empty) = %v, want [main]", emptyIDs)
	}
}

func TestValidateAgentID(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Agents.List = []config.AgentConfig{{ID: "alpha"}, {ID: "beta"}}

	if err := validateAgentID(cfg, "beta"); err != nil {
		t.Errorf("validateAgentID(beta) = %v, want nil", err)
	}

	err := validateAgentID(cfg, "gamma")
	if err == nil {
		t.Fatal("validateAgentID(gamma) = nil, want an unknown-agent error")
	}
	if got, want := err.Error(), `unknown agent "gamma" (available: alpha, beta)`; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}

	empty := config.DefaultConfig()
	if err := validateAgentID(empty, "main"); err != nil {
		t.Errorf("validateAgentID(main) with no configured agents = %v, want nil", err)
	}
	if err := validateAgentID(empty, "gamma"); err == nil {
		t.Fatal("validateAgentID(gamma) with no configured agents = nil, want an error")
	}
}

func TestExpandHomePath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("os.UserHomeDir: %v", err)
	}

	cases := []struct {
		input string
		want  string
	}{
		{input: "relative/dir", want: "relative/dir"},
		{input: "/absolute/dir", want: "/absolute/dir"},
		{input: "~", want: home},
		{input: "~/project", want: filepath.Join(home, "project")},
	}

	for _, tc := range cases {
		got, err := expandHomePath(tc.input)
		if err != nil {
			t.Fatalf("expandHomePath(%q): %v", tc.input, err)
		}
		if got != tc.want {
			t.Errorf("expandHomePath(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestEnterWorkingDir_ChangesDirectory(t *testing.T) {
	original, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(original)
	})

	target := t.TempDir()
	if err := enterWorkingDir(target); err != nil {
		t.Fatalf("enterWorkingDir(%s): %v", target, err)
	}
	current, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	currentInfo, err := os.Stat(current)
	if err != nil {
		t.Fatalf("stat %s: %v", current, err)
	}
	targetInfo, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat %s: %v", target, err)
	}
	if !os.SameFile(currentInfo, targetInfo) {
		t.Errorf("cwd = %q, want %q", current, target)
	}
}

func TestEnterWorkingDir_RejectsMissingAndFiles(t *testing.T) {
	original, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(original)
	})

	missing := filepath.Join(t.TempDir(), "does-not-exist")
	err = enterWorkingDir(missing)
	if err == nil {
		t.Fatal("enterWorkingDir(missing) = nil, want an error")
	}
	if want := "--path " + missing + " is not a directory"; err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}

	file := filepath.Join(t.TempDir(), "plain.txt")
	if writeErr := os.WriteFile(file, []byte("x"), 0o600); writeErr != nil {
		t.Fatalf("write %s: %v", file, writeErr)
	}
	err = enterWorkingDir(file)
	if err == nil {
		t.Fatal("enterWorkingDir(file) = nil, want an error")
	}
	if !strings.Contains(err.Error(), "is not a directory") {
		t.Errorf("error = %q, want a 'is not a directory' message", err.Error())
	}

	current, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	if current != original {
		t.Errorf("cwd = %q after failed calls, want %q", current, original)
	}
}

func newHintTestLoop(t *testing.T) *agent.AgentLoop {
	t.Helper()
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = t.TempDir()
	cfg.Agents.Defaults.Model = "base-model"
	cfg.Agents.List = []config.AgentConfig{{ID: "alpha"}, {ID: "beta"}}
	loop := agent.NewAgentLoopWithStore(cfg, bus.NewMessageBus(), nil)
	t.Cleanup(func() { loop.Stop() })
	return loop
}

func TestApplySessionHints_SetsAgentAndModel(t *testing.T) {
	loop := newHintTestLoop(t)
	prov := loop.GetProvidable()

	if err := applySessionHints(prov, "cli:hinted", "beta", "session-model", nil); err != nil {
		t.Fatalf("applySessionHints: %v", err)
	}
	if got := prov.GetSessionAgent("cli:hinted"); got != "beta" {
		t.Errorf("session agent = %q, want beta", got)
	}
	if got := prov.GetSessionModel("cli:hinted"); got != "session-model" {
		t.Errorf("session model = %q, want session-model", got)
	}

	var out strings.Builder
	if err := applySessionHints(prov, "cli:hinted", "alpha", "another-model", &out); err != nil {
		t.Fatalf("applySessionHints with output: %v", err)
	}
	if got := prov.GetSessionAgent("cli:hinted"); got != "alpha" {
		t.Errorf("session agent = %q, want alpha", got)
	}
	if !strings.Contains(out.String(), "another-model") {
		t.Errorf("output = %q, want the resolved model", out.String())
	}
}

func TestApplySessionHints_ModelFailureIsReported(t *testing.T) {
	loop := newHintTestLoop(t)
	prov := loop.GetProvidable()

	err := applySessionHints(prov, "", "", "session-model", nil)
	if err == nil {
		t.Fatal("applySessionHints with an empty session key = nil, want an error")
	}
	if !strings.Contains(err.Error(), "session-model") {
		t.Errorf("error = %q, want the requested model", err.Error())
	}
}

const agentRunTestConfig = `{
  "agents": {
    "defaults": {"provider": "test", "model": "main-model"},
    "list": [
      {"id": "main", "default": true},
      {"id": "reviewer", "model": {"primary": "review-model"}}
    ]
  },
  "bindings": [{"agent_id": "reviewer", "match": {"channel": "cli"}}],
  "providers": {
    "test": {
      "api_key": "test-key",
      "models": {
        "main-model": {"model": "main-model"},
        "review-model": {"model": "review-model"},
        "custom-model": {"model": "custom-model"}
      }
    }
  }
}`

func samePath(t *testing.T, a, b string) bool {
	t.Helper()
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return false
	}
	return os.SameFile(infoA, infoB)
}

func preserveWorkingDir(t *testing.T) {
	t.Helper()
	original, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(original)
	})
}

func writeAgentRunTestConfig(t *testing.T, leleDir string) {
	t.Helper()
	if err := os.MkdirAll(leleDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", leleDir, err)
	}
	writeSecretsTestConfig(t, leleDir, agentRunTestConfig)
}

func resetGlobalStoreRepos(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		auth.UseStore(nil)
		skills.SetUsageRepo(nil)
		mcp.SetUsageRepo(nil)
	})
}

func newAgentRunTestConfigDir(t *testing.T) string {
	t.Helper()
	leleDir := filepath.Join(t.TempDir(), "lele")
	writeAgentRunTestConfig(t, leleDir)
	t.Setenv("LELE_CONFIG_DIR", leleDir)
	resetGlobalStoreRepos(t)
	return leleDir
}

func runAgentCommandForTest(sessionID string, argv ...string) (stdout, stderr string, code int) {
	var out, errOut bytes.Buffer
	code = runAgentCommand(sessionID, argv, &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestRunAgentCommand_AppliesRunOptions(t *testing.T) {
	tests := []struct {
		name       string
		argv       []string
		wantCode   int
		wantStdout []string
		denyStdout []string
		wantStderr []string
	}{
		{
			name:       "the agent flag overrides the cli route binding",
			argv:       []string{"--agent", "main", "-m", "/status"},
			wantStdout: []string{"main-model"},
			denyStdout: []string{"review-model"},
		},
		{
			name:       "without the agent flag the route binding serves the session",
			argv:       []string{"-m", "/status"},
			wantStdout: []string{"review-model"},
			denyStdout: []string{"main-model"},
		},
		{
			name:       "the model flag resolves and applies the session model",
			argv:       []string{"--model", "custom-model", "-v", "-m", "/status"},
			wantStdout: []string{"custom-model"},
			wantStderr: []string{"Model: test:custom-model"},
		},
		{
			name:       "an unknown agent stops the run before any turn",
			argv:       []string{"--agent", "ghost", "-m", "/status"},
			wantCode:   1,
			wantStderr: []string{`unknown agent "ghost"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newAgentRunTestConfigDir(t)

			stdout, stderr, code := runAgentCommandForTest("", tt.argv...)
			if code != tt.wantCode {
				t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tt.wantCode, stdout, stderr)
			}
			for _, want := range tt.wantStdout {
				if !strings.Contains(stdout, want) {
					t.Errorf("stdout is missing %q\nstdout:\n%s", want, stdout)
				}
			}
			for _, deny := range tt.denyStdout {
				if strings.Contains(stdout, deny) {
					t.Errorf("stdout mentions %q\nstdout:\n%s", deny, stdout)
				}
			}
			for _, want := range tt.wantStderr {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr is missing %q\nstderr:\n%s", want, stderr)
				}
			}
		})
	}
}

func TestRunAgentCommand_UnknownFlagAndMissingValueAreUsageErrors(t *testing.T) {
	// M2: unknown flags and a valueless -m/--message must fail with
	// rc != 0 before any session runs (in particular, `-m` alone
	// must not drop into interactive mode). No config fixture is
	// needed: parsing happens before loadConfig.
	tests := []struct {
		name string
		argv []string
		want string
	}{
		{name: "unknown long flag", argv: []string{"--bogus", "-m", "/status"}, want: `unknown flag "--bogus" for lele agent`},
		{name: "unknown long flag with equals", argv: []string{"--bogus=42", "-m", "/status"}, want: `unknown flag "--bogus" for lele agent`},
		{name: "unknown short flag", argv: []string{"-z", "-m", "/status"}, want: `unknown flag "-z" for lele agent`},
		{name: "typo of --model", argv: []string{"--modle", "x", "-m", "/status"}, want: `unknown flag "--modle" for lele agent`},
		{name: "message flag without a value", argv: []string{"-m"}, want: "-m requires a value"},
		{name: "long message flag without a value", argv: []string{"--message"}, want: "--message requires a value"},
		{name: "session flag without a value", argv: []string{"-s"}, want: "-s requires a value"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := runAgentCommandForTest("", tt.argv...)
			if code == 0 {
				t.Fatalf("runAgentCommand(%v) code = 0, want != 0\nstdout:\n%s\nstderr:\n%s", tt.argv, stdout, stderr)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tt.want)
			}
			if strings.Contains(stdout, "Interactive mode") {
				t.Errorf("stdout entered interactive mode for %v\nstdout:\n%s", tt.argv, stdout)
			}
		})
	}
}

func TestRunAgentCommand_PathMovesTheWorkingDirectory(t *testing.T) {
	preserveWorkingDir(t)
	newAgentRunTestConfigDir(t)

	target := t.TempDir()
	stdout, stderr, code := runAgentCommandForTest("", "--path", target, "-m", "/status")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	current, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	currentInfo, err := os.Stat(current)
	if err != nil {
		t.Fatalf("stat %s: %v", current, err)
	}
	targetInfo, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat %s: %v", target, err)
	}
	if !os.SameFile(currentInfo, targetInfo) {
		t.Errorf("working directory during the run = %q, want %q", current, target)
	}

	missing := filepath.Join(t.TempDir(), "does-not-exist")
	_, stderr, code = runAgentCommandForTest("", "--path", missing, "-m", "/status")
	if code == 0 {
		t.Fatal("exit code for a missing --path = 0, want a failure")
	}
	if !strings.Contains(stderr, "is not a directory") {
		t.Errorf("stderr = %q, want a 'is not a directory' message", stderr)
	}
}

func TestRunAgentCommand_AnchorsRelativeConfigDirBeforeChdir(t *testing.T) {
	preserveWorkingDir(t)
	resetGlobalStoreRepos(t)

	root := t.TempDir()
	if err := os.Chdir(root); err != nil {
		t.Fatalf("os.Chdir(%s): %v", root, err)
	}
	configDir := filepath.Join(root, "cfg")
	writeAgentRunTestConfig(t, configDir)
	t.Setenv("LELE_CONFIG_DIR", "cfg")

	target := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", target, err)
	}

	stdout, stderr, code := runAgentCommandForTest("", "--path", target, "--agent", "main", "-m", "/status")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	if got := os.Getenv("LELE_CONFIG_DIR"); !filepath.IsAbs(got) {
		t.Errorf("LELE_CONFIG_DIR after the run = %q, want an absolute path", got)
	}
	if got := config.GetLeleDir(); !samePath(t, got, configDir) {
		t.Errorf("config.GetLeleDir() after the run = %q, want %q", got, configDir)
	}
	wantDB := filepath.Join(configDir, "lele.db")
	if got := defaultDBPath(); !samePath(t, got, wantDB) {
		t.Errorf("defaultDBPath() after the run = %q, want %q", got, wantDB)
	}
	if _, err := os.Stat(wantDB); err != nil {
		t.Errorf("store database %s: %v", wantDB, err)
	}
	if _, err := os.Stat(filepath.Join(target, "lele.db")); err == nil {
		t.Errorf("the store was created in the --path directory %s instead of the config directory", target)
	}
}
