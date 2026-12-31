package main

import (
	"bytes"
	"os"
	"reflect"
	"testing"
)

func TestParseSessionFlag(t *testing.T) {
	tests := []struct {
		name          string
		args          []string
		wantSessionID string
		wantRemaining []string
	}{
		{
			name:          "no session flag",
			args:          []string{"tui"},
			wantSessionID: "",
			wantRemaining: []string{"tui"},
		},
		{
			name:          "session flag long equals",
			args:          []string{"--session=574f2fc5-3e50-4415-9e7d-aa70e4d4ab36"},
			wantSessionID: "574f2fc5-3e50-4415-9e7d-aa70e4d4ab36",
			wantRemaining: []string{},
		},
		{
			name:          "session flag long space",
			args:          []string{"--session", "574f2fc5-3e50-4415-9e7d-aa70e4d4ab36"},
			wantSessionID: "574f2fc5-3e50-4415-9e7d-aa70e4d4ab36",
			wantRemaining: []string{},
		},
		{
			name:          "session flag short equals",
			args:          []string{"-s=574f2fc5-3e50-4415-9e7d-aa70e4d4ab36"},
			wantSessionID: "574f2fc5-3e50-4415-9e7d-aa70e4d4ab36",
			wantRemaining: []string{},
		},
		{
			name:          "session flag short space",
			args:          []string{"-s", "574f2fc5-3e50-4415-9e7d-aa70e4d4ab36"},
			wantSessionID: "574f2fc5-3e50-4415-9e7d-aa70e4d4ab36",
			wantRemaining: []string{},
		},
		{
			name:          "session flag after subcommand stays for the subcommand",
			args:          []string{"tui", "-s", "abc-123"},
			wantSessionID: "",
			wantRemaining: []string{"tui", "-s", "abc-123"},
		},
		{
			name:          "session flag equals after subcommand stays for the subcommand",
			args:          []string{"tui", "--session=abc-123"},
			wantSessionID: "",
			wantRemaining: []string{"tui", "--session=abc-123"},
		},
		{
			name:          "session flag before subcommand",
			args:          []string{"--session=abc-123", "tui"},
			wantSessionID: "abc-123",
			wantRemaining: []string{"tui"},
		},
		{
			name:          "session flag missing value",
			args:          []string{"-s"},
			wantSessionID: "",
			wantRemaining: []string{"-s"},
		},
		{
			name:          "session-like value of a secrets flag survives",
			args:          []string{"secrets", "set", "token", "--value", "-s", "--description", "note"},
			wantSessionID: "",
			wantRemaining: []string{"secrets", "set", "token", "--value", "-s", "--description", "note"},
		},
		{
			name:          "secret name after end of flags survives",
			args:          []string{"secrets", "get", "--", "--session=example"},
			wantSessionID: "",
			wantRemaining: []string{"secrets", "get", "--", "--session=example"},
		},
		{
			name:          "session flag of a non-session command survives",
			args:          []string{"status", "--session=example"},
			wantSessionID: "",
			wantRemaining: []string{"status", "--session=example"},
		},
		{
			name:          "agent flag value after end of flags survives",
			args:          []string{"agent", "--", "--session=example"},
			wantSessionID: "",
			wantRemaining: []string{"agent", "--", "--session=example"},
		},
		{
			name:          "agent message value that looks like a session flag survives",
			args:          []string{"agent", "-m", "--session=example"},
			wantSessionID: "",
			wantRemaining: []string{"agent", "-m", "--session=example"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotSessionID, gotRemaining := parseSessionFlag(tt.args)
			if gotSessionID != tt.wantSessionID {
				t.Errorf("parseSessionFlag() gotSessionID = %q, want %q", gotSessionID, tt.wantSessionID)
			}
			if len(gotRemaining) == 0 && len(tt.wantRemaining) == 0 {
				return
			}
			if !reflect.DeepEqual(gotRemaining, tt.wantRemaining) {
				t.Errorf("parseSessionFlag() gotRemaining = %v, want %v", gotRemaining, tt.wantRemaining)
			}
		})
	}
}

func TestParseConfigDirFlag(t *testing.T) {
	dir := t.TempDir()

	tests := []struct {
		name          string
		args          []string
		wantConfigDir string
		wantRemaining []string
	}{
		{
			name:          "short flag before the subcommand",
			args:          []string{"-c", dir, "agent", "-m", "hi"},
			wantConfigDir: dir,
			wantRemaining: []string{"agent", "-m", "hi"},
		},
		{
			name:          "short flag with equals before the subcommand",
			args:          []string{"-c=" + dir, "tui"},
			wantConfigDir: dir,
			wantRemaining: []string{"tui"},
		},
		{
			name:          "long flag before the subcommand",
			args:          []string{"--config-dir", dir, "status"},
			wantConfigDir: dir,
			wantRemaining: []string{"status"},
		},
		{
			name:          "long flag with equals before the subcommand",
			args:          []string{"--config-dir=" + dir, "status"},
			wantConfigDir: dir,
			wantRemaining: []string{"status"},
		},
		{
			name:          "session flag before the config flag",
			args:          []string{"-s", "sess", "-c", dir, "tui"},
			wantConfigDir: dir,
			wantRemaining: []string{"-s", "sess", "tui"},
		},
		{
			name:          "global flag before a subcommand that has its own -c",
			args:          []string{"-c", dir, "cron", "add", "-c", "0 9 * * *"},
			wantConfigDir: dir,
			wantRemaining: []string{"cron", "add", "-c", "0 9 * * *"},
		},
		{
			name:          "cron expression after the subcommand stays a cron expression",
			args:          []string{"cron", "add", "-n", "r", "-m", "x", "-c", dir},
			wantConfigDir: "",
			wantRemaining: []string{"cron", "add", "-n", "r", "-m", "x", "-c", dir},
		},
		{
			name:          "update --check is not a config directory",
			args:          []string{"update", "-c", "-y"},
			wantConfigDir: "",
			wantRemaining: []string{"update", "-c", "-y"},
		},
		{
			name:          "flag without a value",
			args:          []string{"-c"},
			wantConfigDir: "",
			wantRemaining: []string{"-c"},
		},
		{
			name:          "no flag",
			args:          []string{"agent", "-m", "hi"},
			wantConfigDir: "",
			wantRemaining: []string{"agent", "-m", "hi"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotConfigDir, gotRemaining := parseConfigDirFlag(tt.args)
			if gotConfigDir != tt.wantConfigDir {
				t.Errorf("configDir = %q, want %q", gotConfigDir, tt.wantConfigDir)
			}
			if !reflect.DeepEqual(gotRemaining, tt.wantRemaining) {
				t.Errorf("remaining = %v, want %v", gotRemaining, tt.wantRemaining)
			}
		})
	}
}

func TestMainKeepsSecretArgumentsIntact(t *testing.T) {
	newSecretsTestEnv(t)

	originalArgs, originalSecretsCmd := os.Args, secretsCmd
	t.Cleanup(func() {
		os.Args, secretsCmd = originalArgs, originalSecretsCmd
	})

	var out bytes.Buffer
	codes := []int{}
	secretsCmd = func() { codes = append(codes, runSecrets(&out, os.Args[2:])) }

	os.Args = []string{"lele", "secrets", "set", "token", "--value", "-s", "--description", "note"}
	main()

	if len(codes) != 1 || codes[0] != 0 {
		t.Fatalf("secrets dispatch codes = %v, want one 0; output: %s", codes, out.String())
	}
	if got, code := runSecretsTest(t, "get", "token"); code != 0 || got != "-s\n" {
		t.Errorf("stored value = %q (code %d), want %q", got, code, "-s\n")
	}
}

type dispatchCapture struct {
	agentSessions []string
	tuiSessions   []string
}

func captureDispatch(t *testing.T, argv []string) *dispatchCapture {
	t.Helper()

	originalArgs, originalAgentCmd, originalTuiCmd := os.Args, agentCmd, tuiCmd
	t.Cleanup(func() {
		os.Args, agentCmd, tuiCmd = originalArgs, originalAgentCmd, originalTuiCmd
	})

	capture := &dispatchCapture{}
	agentCmd = func(sessionID string) {
		capture.agentSessions = append(capture.agentSessions, sessionID)
	}
	tuiCmd = func(sessionID string) {
		capture.tuiSessions = append(capture.tuiSessions, sessionID)
	}

	os.Args = argv
	main()

	return capture
}

func assertCapturedSessions(t *testing.T, handler string, got, want []string) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("%s called with %q (%d times), want %q (%d times)", handler, got, len(got), want, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s call %d received session %q, want %q", handler, i, got[i], want[i])
		}
	}
}

func TestMainDispatchesSessionToCommandHandlers(t *testing.T) {
	tests := []struct {
		name                string
		argv                []string
		wantAgentSessions   []string
		wantTuiSessions     []string
		wantAgentSessionKey string
	}{
		{
			name:                "session flag before the subcommand reaches the agent",
			argv:                []string{"lele", "-s", "project-a", "agent", "-m", "hi"},
			wantAgentSessions:   []string{"project-a"},
			wantAgentSessionKey: "project-a",
		},
		{
			name:                "session flag after the subcommand is parsed by the agent",
			argv:                []string{"lele", "agent", "-s", "project-a", "-m", "hi"},
			wantAgentSessions:   []string{""},
			wantAgentSessionKey: "project-a",
		},
		{
			name:                "long session flag after the subcommand is parsed by the agent",
			argv:                []string{"lele", "agent", "--session", "project-a", "-m", "hi"},
			wantAgentSessions:   []string{""},
			wantAgentSessionKey: "project-a",
		},
		{
			name:                "agent without a session flag falls back to the CLI session",
			argv:                []string{"lele", "agent", "-m", "hi"},
			wantAgentSessions:   []string{""},
			wantAgentSessionKey: defaultCLISession,
		},
		{
			name:            "tui subcommand leaves the session flag for tuiCmd",
			argv:            []string{"lele", "tui", "-s", "project-a"},
			wantTuiSessions: []string{""},
		},
		{
			name:            "lone session flag starts the tui",
			argv:            []string{"lele", "-s", "project-a"},
			wantTuiSessions: []string{"project-a"},
		},
		{
			name:            "tui without a session flag is still dispatched",
			argv:            []string{"lele", "tui"},
			wantTuiSessions: []string{""},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			capture := captureDispatch(t, tt.argv)

			assertCapturedSessions(t, "agentCmd", capture.agentSessions, tt.wantAgentSessions)
			assertCapturedSessions(t, "tuiCmd", capture.tuiSessions, tt.wantTuiSessions)

			if tt.wantAgentSessionKey == "" {
				return
			}
			if len(os.Args) < 3 {
				t.Fatalf("main() left os.Args = %v, want the agent arguments after the subcommand", os.Args)
			}
			args, err := parseCLIArgs(os.Args[2:], capture.agentSessions[0])
			if err != nil {
				t.Fatalf("parseCLIArgs: %v", err)
			}
			if args.sessionKey != tt.wantAgentSessionKey {
				t.Errorf("lele agent ran with session %q, want %q", args.sessionKey, tt.wantAgentSessionKey)
			}
		})
	}
}
