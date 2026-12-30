package main

import "testing"

func TestLocalSessionFlag(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "no flag", args: []string{}, want: ""},
		{name: "short flag with a separate value", args: []string{"-s", "project-a"}, want: "project-a"},
		{name: "short flag with equals", args: []string{"-s=project-a"}, want: "project-a"},
		{name: "long flag with a separate value", args: []string{"--session", "project-a"}, want: "project-a"},
		{name: "long flag with equals", args: []string{"--session=project-a"}, want: "project-a"},
		{name: "flag after other arguments", args: []string{"--verbose", "-s", "project-a"}, want: "project-a"},
		{name: "flag missing value", args: []string{"-s"}, want: ""},
		{name: "flag after end of flags", args: []string{"--", "-s", "project-a"}, want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := localSessionFlag(tt.args); got != tt.want {
				t.Errorf("localSessionFlag(%v) = %q, want %q", tt.args, got, tt.want)
			}
		})
	}
}
