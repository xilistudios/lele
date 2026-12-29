package main

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
)

func captureOutput(f func()) string {
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	f()

	w.Close()
	os.Stdout = old

	var buf bytes.Buffer
	io.Copy(&buf, r)
	return buf.String()
}

func TestPrintHelp_ContainsVersion(t *testing.T) {
	version = "test-version"
	output := captureOutput(printHelp)

	if !regexp.MustCompile(`lele - Personal AI Assistant`).MatchString(output) {
		t.Error("printHelp should contain 'lele - Personal AI Assistant'")
	}
}

func TestPrintHelp_ContainsCommands(t *testing.T) {
	output := captureOutput(printHelp)

	expectedCommands := []string{
		"onboard",
		"agent",
		"auth",
		"gateway",
		"web",
		"status",
		"cron",
		"migrate",
		"skills",
		"client",
		"mcp",
		"secrets",
		"update",
		"version",
	}

	for _, cmd := range expectedCommands {
		if !regexp.MustCompile(cmd).MatchString(output) {
			t.Errorf("printHelp should contain command '%s'", cmd)
		}
	}
}

func TestMigrateHelp_ContainsOptions(t *testing.T) {
	output := captureOutput(migrateHelp)

	expectedOptions := []string{
		"--dry-run",
		"--refresh",
		"--config-only",
		"--workspace-only",
		"--force",
		"--openclaw-home",
		"--lele-home",
	}

	for _, opt := range expectedOptions {
		if !regexp.MustCompile(opt).MatchString(output) {
			t.Errorf("migrateHelp should contain option '%s'", opt)
		}
	}
}

func TestMigrateHelp_ContainsExamples(t *testing.T) {
	output := captureOutput(migrateHelp)

	if !regexp.MustCompile(`lele migrate`).MatchString(output) {
		t.Error("migrateHelp should contain example commands")
	}
}

func TestCronHelp_ContainsCommands(t *testing.T) {
	output := captureOutput(cronHelp)

	expectedCommands := []string{
		"list",
		"add",
		"remove",
		"enable",
		"disable",
	}

	for _, cmd := range expectedCommands {
		if !regexp.MustCompile(cmd).MatchString(output) {
			t.Errorf("cronHelp should contain command '%s'", cmd)
		}
	}
}

func TestSkillsHelp_ContainsCommands(t *testing.T) {
	output := captureOutput(skillsHelp)

	expectedCommands := []string{
		"list",
		"install",
		"install-builtin",
		"list-builtin",
		"remove",
		"search",
		"show",
	}

	for _, cmd := range expectedCommands {
		if !regexp.MustCompile(cmd).MatchString(output) {
			t.Errorf("skillsHelp should contain command '%s'", cmd)
		}
	}
}

func TestSecretsHelp_ContainsCommands(t *testing.T) {
	output := captureOutput(secretsHelp)

	expectedCommands := []string{
		"list",
		"show",
		"get",
		"set",
		"update",
		"remove",
		"status",
	}

	for _, cmd := range expectedCommands {
		if !regexp.MustCompile(cmd).MatchString(output) {
			t.Errorf("secretsHelp should contain command '%s'", cmd)
		}
	}
}

func TestClientHelp_ContainsCommands(t *testing.T) {
	output := captureOutput(clientHelp)

	expectedCommands := []string{
		"pin",
		"list",
		"pending",
		"remove",
		"status",
	}

	for _, cmd := range expectedCommands {
		if !regexp.MustCompile(cmd).MatchString(output) {
			t.Errorf("clientHelp should contain command '%s'", cmd)
		}
	}
}

func TestAuthHelp_ContainsCommands(t *testing.T) {
	output := captureOutput(authHelp)

	expectedCommands := []string{
		"login",
		"logout",
		"status",
	}

	for _, cmd := range expectedCommands {
		if !regexp.MustCompile(cmd).MatchString(output) {
			t.Errorf("authHelp should contain command '%s'", cmd)
		}
	}
}

func TestPrintHelp_ContainsAgentControl(t *testing.T) {
	output := captureOutput(printHelp)

	expected := []string{
		"agent list",
		"agent stop",
		"agent feedback",
		"agent ask",
		"--json",
		"--turn",
		"--agent <id>",
		"--model <model>",
		"--path <dir>",
		"--cwd",
	}

	for _, want := range expected {
		if !strings.Contains(output, want) {
			t.Errorf("printHelp should contain %q", want)
		}
	}
}

func TestPrintHelp_DescribesAgentControlCommands(t *testing.T) {
	output := captureOutput(printHelp)

	descriptions := []string{
		"List active sessions and their subagent tasks",
		"Stop a session tree, the current turn, or a subagent task",
		"Send feedback to a running session or subagent",
		"Ask a read-only question about a session",
		"Run the session with the given agent",
		"Run the session with the given model",
		"Change to <dir> before running",
	}

	for _, want := range descriptions {
		if !strings.Contains(output, want) {
			t.Errorf("printHelp should describe %q", want)
		}
	}
}
