package main

import (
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
			name:          "session flag after subcommand",
			args:          []string{"tui", "-s", "abc-123"},
			wantSessionID: "abc-123",
			wantRemaining: []string{"tui"},
		},
		{
			name:          "session flag equals after subcommand",
			args:          []string{"tui", "--session=abc-123"},
			wantSessionID: "abc-123",
			wantRemaining: []string{"tui"},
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
