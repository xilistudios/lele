package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/channels"
	"github.com/xilistudios/lele/pkg/config"
)

func newClosedGatewayURL(t *testing.T) string {
	t.Helper()
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	serverURL := closed.URL
	closed.Close()
	return serverURL
}

func activeSessionFixture() channels.ChatActiveResponse {
	now := time.Now()
	return channels.ChatActiveResponse{Sessions: []channels.ActiveSessionInfo{
		{
			SessionKey: "cli:default",
			Name:       "Default",
			AgentID:    "coder",
			Model:      "anthropic:claude-sonnet",
			Processing: true,
			Updated:    now.Add(-2 * time.Minute),
			Subagents: []channels.SubagentTaskInfo{
				{
					TaskID:     "subagent-1",
					SessionKey: "cli:default:subagent-1",
					Label:      "scan the repo",
					AgentID:    "coder",
					Status:     "running",
				},
			},
		},
		{
			SessionKey: "native:abc",
			AgentID:    "reviewer",
			Model:      "anthropic:claude-haiku",
			Processing: false,
			Updated:    now.Add(-3 * time.Hour),
			Subagents: []channels.SubagentTaskInfo{
				{
					TaskID:     "subagent-2",
					SessionKey: "native:abc:subagent-2",
					Status:     "needs_context",
				},
			},
		},
	}}
}

func TestAgentSubcommandDispatch(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantName string
		wantRest []string
		wantOK   bool
	}{
		{name: "list", args: []string{"list"}, wantName: "list", wantOK: true},
		{name: "list with json", args: []string{"list", "--json"}, wantName: "list", wantRest: []string{"--json"}, wantOK: true},
		{name: "stop", args: []string{"stop", "cli:default", "--turn"}, wantName: "stop", wantRest: []string{"cli:default", "--turn"}, wantOK: true},
		{name: "feedback", args: []string{"feedback", "cli:default", "go", "on"}, wantName: "feedback", wantRest: []string{"cli:default", "go", "on"}, wantOK: true},
		{name: "ask", args: []string{"ask", "-s", "cli:x", "why?"}, wantName: "ask", wantRest: []string{"-s", "cli:x", "why?"}, wantOK: true},
		{name: "empty", args: nil, wantOK: false},
		{name: "short message flag", args: []string{"-m", "list"}, wantOK: false},
		{name: "long message flag", args: []string{"--message", "list"}, wantOK: false},
		{name: "debug flag first", args: []string{"--debug", "list"}, wantOK: false},
		{name: "session flag first", args: []string{"-s", "cli:x"}, wantOK: false},
		{name: "case sensitive", args: []string{"LIST"}, wantOK: false},
		{name: "unknown command", args: []string{"run", "list"}, wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			name, rest, ok := agentSubcommand(tt.args)
			if ok != tt.wantOK {
				t.Fatalf("agentSubcommand(%v) ok = %v, want %v", tt.args, ok, tt.wantOK)
			}
			if name != tt.wantName {
				t.Errorf("agentSubcommand(%v) name = %q, want %q", tt.args, name, tt.wantName)
			}
			if len(rest) != len(tt.wantRest) {
				t.Fatalf("agentSubcommand(%v) rest = %v, want %v", tt.args, rest, tt.wantRest)
			}
			for i := range tt.wantRest {
				if rest[i] != tt.wantRest[i] {
					t.Errorf("agentSubcommand(%v) rest = %v, want %v", tt.args, rest, tt.wantRest)
				}
			}
		})
	}
}

func TestFormatRelativeAge(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		updated time.Time
		want    string
	}{
		{name: "zero", updated: time.Time{}, want: "never"},
		{name: "seconds", updated: now.Add(-30 * time.Second), want: "just now"},
		{name: "minutes", updated: now.Add(-2 * time.Minute), want: "2m ago"},
		{name: "hours", updated: now.Add(-3 * time.Hour), want: "3h ago"},
		{name: "days", updated: now.Add(-5 * 24 * time.Hour), want: "5d ago"},
		{name: "future", updated: now.Add(5 * time.Minute), want: "just now"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatRelativeAge(tc.updated, now); got != tc.want {
				t.Errorf("formatRelativeAge = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRunAgentListHumanTable(t *testing.T) {
	leleDir := newGatewayTestDir(t)
	g := newFakeGateway(t)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		writeGatewayFakeJSON(w, http.StatusOK, activeSessionFixture())
	})

	var out bytes.Buffer
	if err := runAgentList(gatewayTestConfig(t, g.server.URL), nil, &out); err != nil {
		t.Fatalf("runAgentList: %v", err)
	}

	output := out.String()
	if strings.Contains(output, "\t") {
		t.Errorf("output contains a raw tab, want aligned columns: %q", output)
	}
	for _, want := range []string{
		"SESSION",
		"AGENT",
		"MODEL",
		"STATE",
		"UPDATED",
		"cli:default",
		"coder",
		"anthropic:claude-sonnet",
		"processing",
		"idle",
		"native:abc",
		"reviewer",
		"subagent-1",
		"running",
		"scan the repo",
		"subagent-2",
		"needs_context",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q:\n%s", want, output)
		}
	}
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, "subagent-1") && !strings.HasPrefix(line, "  subagent-1") {
			t.Errorf("subagent line %q is not indented", line)
		}
		if strings.Contains(line, "subagent-2") && !strings.HasPrefix(line, "  subagent-2") {
			t.Errorf("subagent line %q is not indented", line)
		}
		if strings.Contains(line, "subagent-2") && strings.HasSuffix(strings.TrimRight(line, " "), "needs_context ") {
			t.Errorf("subagent line %q has trailing padding", line)
		}
	}

	token := readGatewayTokenFile(t, gatewayTokenPath(leleDir))
	req := singleGatewayRequest(t, g)
	assertGatewayRequest(t, req, http.MethodGet, "/api/v1/chat/active", "", token)
}

func TestRunAgentListEmpty(t *testing.T) {
	g := newFakeGateway(t)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		writeGatewayFakeJSON(w, http.StatusOK, channels.ChatActiveResponse{})
	})

	var out bytes.Buffer
	if err := runAgentList(gatewayTestConfig(t, g.server.URL), nil, &out); err != nil {
		t.Fatalf("runAgentList: %v", err)
	}
	if got, want := out.String(), "No active agent sessions.\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestRunAgentListJSON(t *testing.T) {
	g := newFakeGateway(t)
	fixture := activeSessionFixture()
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		writeGatewayFakeJSON(w, http.StatusOK, fixture)
	})

	var out bytes.Buffer
	if err := runAgentList(gatewayTestConfig(t, g.server.URL), []string{"--json"}, &out); err != nil {
		t.Fatalf("runAgentList: %v", err)
	}

	var decoded channels.ChatActiveResponse
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("output is not JSON: %v (%s)", err, out.String())
	}
	if len(decoded.Sessions) != len(fixture.Sessions) {
		t.Fatalf("decoded %d sessions, want %d", len(decoded.Sessions), len(fixture.Sessions))
	}
	if decoded.Sessions[0].SessionKey != "cli:default" || !decoded.Sessions[0].Processing {
		t.Errorf("first session = %+v, want cli:default processing", decoded.Sessions[0])
	}
	if len(decoded.Sessions[0].Subagents) != 1 || decoded.Sessions[0].Subagents[0].TaskID != "subagent-1" {
		t.Errorf("subagents = %+v, want subagent-1", decoded.Sessions[0].Subagents)
	}
	if !strings.Contains(out.String(), "\n  \"sessions\"") {
		t.Errorf("output is not indented JSON: %s", out.String())
	}
}

func TestRunAgentListRejectsUnknownArguments(t *testing.T) {
	for _, args := range [][]string{{"--bogus"}, {"extra"}} {
		var out bytes.Buffer
		err := runAgentList(gatewayTestConfig(t, newClosedGatewayURL(t)), args, &out)
		if err == nil {
			t.Fatalf("runAgentList(%v) = nil, want an error", args)
		}
		if out.Len() != 0 {
			t.Errorf("runAgentList(%v) wrote %q, want no output", args, out.String())
		}
	}
}

func TestRunAgentStopSessionUsesSessionScope(t *testing.T) {
	g := newFakeGateway(t)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		writeGatewayFakeJSON(w, http.StatusOK, channels.SessionStopResponse{Result: "stopped"})
	})

	var out bytes.Buffer
	if err := runAgentStop(gatewayTestConfig(t, g.server.URL), []string{"cli:default"}, &out); err != nil {
		t.Fatalf("runAgentStop: %v", err)
	}
	if got, want := out.String(), "stopped\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	req := singleGatewayRequest(t, g)
	if req.Method != http.MethodPost || req.Path != "/api/v1/chat/sessions/cli:default/stop" {
		t.Errorf("request = %s %s, want POST /api/v1/chat/sessions/cli:default/stop", req.Method, req.Path)
	}
	if req.Body != `{"scope":"session"}` {
		t.Errorf("body = %q, want the session scope", req.Body)
	}
}

func TestRunAgentStopTurnUsesTurnScope(t *testing.T) {
	g := newFakeGateway(t)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		writeGatewayFakeJSON(w, http.StatusOK, channels.SessionStopResponse{Result: "interrupted"})
	})

	var out bytes.Buffer
	if err := runAgentStop(gatewayTestConfig(t, g.server.URL), []string{"cli:default", "--turn"}, &out); err != nil {
		t.Fatalf("runAgentStop: %v", err)
	}
	if got, want := out.String(), "interrupted\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	req := singleGatewayRequest(t, g)
	if req.Body != `{"scope":"turn"}` {
		t.Errorf("body = %q, want the turn scope", req.Body)
	}
}

func TestRunAgentStopSubagentResolvesItsSession(t *testing.T) {
	g := newFakeGateway(t)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeGatewayFakeJSON(w, http.StatusOK, activeSessionFixture())
			return
		}
		writeGatewayFakeJSON(w, http.StatusOK, channels.SubagentStopResponse{Stopped: true})
	})

	var out bytes.Buffer
	if err := runAgentStop(gatewayTestConfig(t, g.server.URL), []string{"subagent-2"}, &out); err != nil {
		t.Fatalf("runAgentStop: %v", err)
	}
	if !strings.Contains(out.String(), "subagent-2") {
		t.Errorf("output = %q, want the stopped task id", out.String())
	}

	reqs := g.recorded()
	if len(reqs) != 2 {
		t.Fatalf("gateway recorded %d requests, want 2 (list then stop)", len(reqs))
	}
	if reqs[0].Method != http.MethodGet || reqs[0].Path != "/api/v1/chat/active" {
		t.Errorf("first request = %s %s, want the active list", reqs[0].Method, reqs[0].Path)
	}
	if reqs[1].Method != http.MethodPost {
		t.Errorf("second request method = %s, want POST", reqs[1].Method)
	}
	if reqs[1].SessionKey != "native:abc:subagent-2" || reqs[1].TaskID != "subagent-2" {
		t.Errorf("second request sessionKey = %q taskID = %q, want native:abc:subagent-2 and subagent-2", reqs[1].SessionKey, reqs[1].TaskID)
	}
}

func TestRunAgentStopUnknownSubagent(t *testing.T) {
	g := newFakeGateway(t)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		writeGatewayFakeJSON(w, http.StatusOK, activeSessionFixture())
	})

	var out bytes.Buffer
	err := runAgentStop(gatewayTestConfig(t, g.server.URL), []string{"subagent-9"}, &out)
	if err == nil {
		t.Fatal("runAgentStop(subagent-9) = nil, want an error")
	}
	if got, want := err.Error(), "subagent task subagent-9 not found among active sessions"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if out.Len() != 0 {
		t.Errorf("output = %q, want no output", out.String())
	}
}

func TestRunAgentStopMissingTarget(t *testing.T) {
	for _, args := range [][]string{nil, {"--turn"}, {"a", "b"}} {
		var out bytes.Buffer
		err := runAgentStop(gatewayTestConfig(t, newClosedGatewayURL(t)), args, &out)
		if err == nil {
			t.Fatalf("runAgentStop(%v) = nil, want a usage error", args)
		}
		if got, want := err.Error(), "usage: lele agent stop <session|task-id> [--turn]"; got != want {
			t.Errorf("runAgentStop(%v) error = %q, want %q", args, got, want)
		}
	}
}

func TestRunAgentStopRejectsUnknownFlag(t *testing.T) {
	var out bytes.Buffer
	err := runAgentStop(gatewayTestConfig(t, newClosedGatewayURL(t)), []string{"cli:default", "--bogus"}, &out)
	if err == nil {
		t.Fatal("runAgentStop with an unknown flag = nil, want an error")
	}
	if !strings.Contains(err.Error(), "unknown flag") {
		t.Errorf("error = %q, want an unknown flag error", err.Error())
	}
}

func TestRunAgentFeedbackSessionFromPositionals(t *testing.T) {
	g := newFakeGateway(t)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		writeGatewayFakeJSON(w, http.StatusOK, channels.FeedbackResponse{Delivery: "injected"})
	})

	var out bytes.Buffer
	if err := runAgentFeedback(gatewayTestConfig(t, g.server.URL), []string{"cli:default", "focus", "on", "tests"}, &out); err != nil {
		t.Fatalf("runAgentFeedback: %v", err)
	}
	if got, want := out.String(), "Feedback injected for cli:default.\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	req := singleGatewayRequest(t, g)
	if req.Path != "/api/v1/chat/sessions/cli:default/feedback" {
		t.Errorf("path = %q, want the session feedback endpoint", req.Path)
	}
	if req.Body != `{"content":"focus on tests"}` {
		t.Errorf("body = %q, want the joined message", req.Body)
	}
}

func TestRunAgentFeedbackSessionFromMessageFlag(t *testing.T) {
	for _, args := range [][]string{
		{"cli:default", "-m", "keep going"},
		{"cli:default", "--message=keep going"},
		{"-m", "keep going", "cli:default"},
	} {
		g := newFakeGateway(t)
		g.respondWith(func(w http.ResponseWriter, r *http.Request) {
			writeGatewayFakeJSON(w, http.StatusOK, channels.FeedbackResponse{Delivery: "queued"})
		})

		var out bytes.Buffer
		if err := runAgentFeedback(gatewayTestConfig(t, g.server.URL), args, &out); err != nil {
			t.Fatalf("runAgentFeedback(%v): %v", args, err)
		}
		if got, want := out.String(), "Feedback queued for cli:default.\n"; got != want {
			t.Errorf("output = %q, want %q", got, want)
		}
		req := singleGatewayRequest(t, g)
		if req.Body != `{"content":"keep going"}` {
			t.Errorf("runAgentFeedback(%v) body = %q, want the flag message", args, req.Body)
		}
	}
}

func TestRunAgentFeedbackSubagentResolvesItsSession(t *testing.T) {
	g := newFakeGateway(t)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeGatewayFakeJSON(w, http.StatusOK, activeSessionFixture())
			return
		}
		writeGatewayFakeJSON(w, http.StatusOK, channels.FeedbackResponse{Delivery: "queued"})
	})

	var out bytes.Buffer
	if err := runAgentFeedback(gatewayTestConfig(t, g.server.URL), []string{"subagent-1", "skip", "step", "two"}, &out); err != nil {
		t.Fatalf("runAgentFeedback: %v", err)
	}
	if got, want := out.String(), "Feedback queued for subagent-1.\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	reqs := g.recorded()
	if len(reqs) != 2 {
		t.Fatalf("gateway recorded %d requests, want 2 (list then feedback)", len(reqs))
	}
	if reqs[1].SessionKey != "cli:default:subagent-1" || reqs[1].TaskID != "subagent-1" {
		t.Errorf("feedback request sessionKey = %q taskID = %q, want the resolved task", reqs[1].SessionKey, reqs[1].TaskID)
	}
	if reqs[1].Body != `{"content":"skip step two"}` {
		t.Errorf("body = %q, want the joined feedback", reqs[1].Body)
	}
}

func TestRunAgentFeedbackUsageErrors(t *testing.T) {
	cases := [][]string{
		nil,
		{"cli:default"},
		{"-m", "hello"},
		{"cli:default", "   "},
	}
	for _, args := range cases {
		var out bytes.Buffer
		err := runAgentFeedback(gatewayTestConfig(t, newClosedGatewayURL(t)), args, &out)
		if err == nil {
			t.Fatalf("runAgentFeedback(%v) = nil, want a usage error", args)
		}
		if got, want := err.Error(), "usage: lele agent feedback <session|task-id> <message>"; got != want {
			t.Errorf("runAgentFeedback(%v) error = %q, want %q", args, got, want)
		}
	}
}

func TestRunAgentAskPrintsAnswerVerbatim(t *testing.T) {
	g := newFakeGateway(t)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		writeGatewayFakeJSON(w, http.StatusOK, channels.SessionAskResponse{
			Answer:     "two files changed",
			SessionKey: "cli:default",
		})
	})

	var out bytes.Buffer
	if err := runAgentAsk(gatewayTestConfig(t, g.server.URL), []string{"what", "changed?"}, "", &out); err != nil {
		t.Fatalf("runAgentAsk: %v", err)
	}
	if got, want := out.String(), "two files changed\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	req := singleGatewayRequest(t, g)
	if req.Path != "/api/v1/chat/sessions/cli:default/ask" {
		t.Errorf("path = %q, want the ask endpoint for the default session", req.Path)
	}
	if req.Body != `{"question":"what changed?"}` {
		t.Errorf("body = %q, want the joined question", req.Body)
	}
}

func TestRunAgentAskSessionPrecedence(t *testing.T) {
	cases := []struct {
		name          string
		args          []string
		globalSession string
		wantSession   string
		wantQuestion  string
	}{
		{name: "fallback to cli:default", args: []string{"why?"}, globalSession: "", wantSession: "cli:default", wantQuestion: "why?"},
		{name: "global session wins over the default", args: []string{"why?"}, globalSession: "project-a", wantSession: "project-a", wantQuestion: "why?"},
		{name: "local short flag wins over the global", args: []string{"-s", "local", "why?"}, globalSession: "project-a", wantSession: "local", wantQuestion: "why?"},
		{name: "local short flag with equals", args: []string{"-s=local", "why?"}, globalSession: "project-a", wantSession: "local", wantQuestion: "why?"},
		{name: "local long flag with equals", args: []string{"--session=local", "why?"}, globalSession: "project-a", wantSession: "local", wantQuestion: "why?"},
		{name: "local long flag with a separate value", args: []string{"--session", "local", "why?"}, globalSession: "project-a", wantSession: "local", wantQuestion: "why?"},
		{name: "question from the message flag", args: []string{"-s", "local", "-m", "why?"}, globalSession: "project-a", wantSession: "local", wantQuestion: "why?"},
		{name: "question from the long message flag with equals", args: []string{"--message=why?"}, globalSession: "", wantSession: "cli:default", wantQuestion: "why?"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newFakeGateway(t)
			g.respondWith(func(w http.ResponseWriter, r *http.Request) {
				writeGatewayFakeJSON(w, http.StatusOK, channels.SessionAskResponse{Answer: "because", SessionKey: tc.wantSession})
			})

			var out bytes.Buffer
			if err := runAgentAsk(gatewayTestConfig(t, g.server.URL), tc.args, tc.globalSession, &out); err != nil {
				t.Fatalf("runAgentAsk(%v): %v", tc.args, err)
			}
			if got, want := out.String(), "because\n"; got != want {
				t.Errorf("output = %q, want %q", got, want)
			}
			req := singleGatewayRequest(t, g)
			if req.SessionKey != tc.wantSession {
				t.Errorf("session = %q, want %q", req.SessionKey, tc.wantSession)
			}
			if req.Body != `{"question":"`+tc.wantQuestion+`"}` {
				t.Errorf("body = %q, want question %q", req.Body, tc.wantQuestion)
			}
		})
	}
}

func TestRunAgentAskUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"-s", "cli:default"}, {"what", "--bogus"}} {
		var out bytes.Buffer
		err := runAgentAsk(gatewayTestConfig(t, newClosedGatewayURL(t)), args, "", &out)
		if err == nil {
			t.Fatalf("runAgentAsk(%v) = nil, want an error", args)
		}
		if out.Len() != 0 {
			t.Errorf("runAgentAsk(%v) wrote %q, want no output", args, out.String())
		}
	}

	var out bytes.Buffer
	err := runAgentAsk(gatewayTestConfig(t, newClosedGatewayURL(t)), nil, "", &out)
	if got, want := err.Error(), "usage: lele agent ask [-s <session>] <question>"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestRunAgentSubcommandGatewayErrors(t *testing.T) {
	closed := newClosedGatewayURL(t)
	cfg := gatewayTestConfig(t, closed)

	commandArgs := map[string][]string{
		"list":     nil,
		"stop":     {"cli:default"},
		"feedback": {"cli:default", "hello"},
		"ask":      {"hello"},
	}
	for _, name := range []string{"list", "stop", "feedback", "ask"} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			args := commandArgs[name]
			err := runAgentSubcommand(cfg, name, args, "", &out)
			if err == nil {
				t.Fatalf("runAgentSubcommand(%s) = nil, want a gateway error", name)
			}
			message := err.Error()
			if !strings.Contains(message, "not reachable") {
				t.Errorf("error = %q, want a not-reachable message", message)
			}
			if !strings.Contains(message, "lele gateway") {
				t.Errorf("error = %q, want the 'lele gateway' start hint", message)
			}
			if out.Len() != 0 {
				t.Errorf("output = %q, want no output", out.String())
			}
		})
	}
}

func TestAgentControlMainPrintsGatewayErrors(t *testing.T) {
	leleDir := newGatewayTestDir(t)
	cfg := gatewayTestConfig(t, newClosedGatewayURL(t))
	cfg.Keyring.Enabled = true
	cfg.Keyring.Backend = "file"
	if err := config.SaveConfig(filepath.Join(leleDir, "config.json"), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	var out, stderr bytes.Buffer
	code := agentControlMain("list", nil, "", &out, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want no output", out.String())
	}
	if !strings.Contains(stderr.String(), "Error: ") {
		t.Errorf("stderr = %q, want an Error: line", stderr.String())
	}
	if !strings.Contains(stderr.String(), "not reachable") {
		t.Errorf("stderr = %q, want the gateway not-reachable message", stderr.String())
	}
}

func TestRunAgentControlUnknownSubcommand(t *testing.T) {
	newGatewayTestDir(t)
	var out bytes.Buffer
	err := runAgentControl("bogus", nil, "", &out)
	if err == nil {
		t.Fatal("runAgentControl(bogus) = nil, want an error")
	}
	if !strings.Contains(err.Error(), "unknown agent subcommand") {
		t.Errorf("error = %q, want an unknown subcommand error", err.Error())
	}
}
