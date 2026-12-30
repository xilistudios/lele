package main

import (
	"bytes"
	"net/http"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/channels"
)

var subagentControlNames = []string{"stop", "feedback"}

func subagentControlArgv(name, taskID string) []string {
	if name == "feedback" {
		return []string{name, taskID, "keep going"}
	}
	return []string{name, taskID}
}

func sessionControlArgv(name, sessionKey string) []string {
	if name == "feedback" {
		return []string{name, sessionKey, "keep going"}
	}
	return []string{name, sessionKey}
}

func ownedActiveSessions(owned map[string][]string) channels.ChatActiveResponse {
	keys := make([]string, 0, len(owned))
	for key := range owned {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	sessions := make([]channels.ActiveSessionInfo, 0, len(keys))
	for _, key := range keys {
		session := channels.ActiveSessionInfo{
			SessionKey: key,
			AgentID:    "coder",
			Processing: true,
			Updated:    time.Now(),
		}
		for _, taskID := range owned[key] {
			session.Subagents = append(session.Subagents, channels.SubagentTaskInfo{
				TaskID:     taskID,
				SessionKey: key + ":" + taskID,
				Status:     "running",
			})
		}
		sessions = append(sessions, session)
	}
	return channels.ChatActiveResponse{Sessions: sessions}
}

func taskOwnedBy(owned map[string][]string, sessionKey, taskID string) bool {
	for _, candidate := range owned[sessionKey] {
		if candidate == taskID {
			return true
		}
	}
	return false
}

func controlGatewayResponder(owned map[string][]string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeGatewayFakeJSON(w, http.StatusOK, ownedActiveSessions(owned))
			return
		}

		taskID := r.PathValue("taskID")
		if taskID != "" && !taskOwnedBy(owned, r.PathValue("sessionKey"), taskID) {
			writeGatewayFakeError(w, http.StatusNotFound, "subagent task not found: "+taskID, "subagent_not_found")
			return
		}
		if strings.HasSuffix(r.URL.Path, "/stop") {
			if taskID != "" {
				writeGatewayFakeJSON(w, http.StatusOK, channels.SubagentStopResponse{Stopped: true})
				return
			}
			writeGatewayFakeJSON(w, http.StatusOK, channels.SessionStopResponse{Result: "stopped"})
			return
		}
		writeGatewayFakeJSON(w, http.StatusOK, channels.FeedbackResponse{Delivery: "queued"})
	}
}

func runControlCommand(t *testing.T, owned map[string][]string, globalSession string, argv ...string) (int, string, string, *fakeGateway) {
	t.Helper()

	leleDir := newGatewayTestDir(t)
	g := newFakeGateway(t)
	g.respondWith(controlGatewayResponder(owned))
	writeGatewayConfigForDir(t, leleDir, g.server.URL)

	var out, errOut bytes.Buffer
	code := runAgentCommand(globalSession, argv, &out, &errOut)
	return code, out.String(), errOut.String(), g
}

func controlPostRequests(g *fakeGateway) []gatewayRequest {
	var posts []gatewayRequest
	for _, req := range g.recorded() {
		if req.Method == http.MethodPost {
			posts = append(posts, req)
		}
	}
	return posts
}

func assertSingleControlPost(t *testing.T, g *fakeGateway, wantPath string) {
	t.Helper()

	posts := controlPostRequests(g)
	if len(posts) != 1 {
		t.Fatalf("gateway control requests = %+v, want exactly one", posts)
	}
	if posts[0].Path != wantPath {
		t.Fatalf("control request path = %q, want %q", posts[0].Path, wantPath)
	}
}

func TestAgentControlQualifierNeverTouchesAnotherSessionsTask(t *testing.T) {
	for _, name := range subagentControlNames {
		t.Run(name, func(t *testing.T) {
			owned := map[string][]string{"native:owner": {"subagent-1"}}
			code, stdout, stderr, g := runControlCommand(t, owned, "native:requested", subagentControlArgv(name, "subagent-1")...)

			if code == 0 {
				t.Fatalf("lele -s native:requested agent %s subagent-1 exited 0, want the error from the qualified session", name)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want no output", stdout)
			}
			if !strings.Contains(stderr, "subagent task not found: subagent-1") {
				t.Errorf("stderr = %q, want the not-found error of the qualified session", stderr)
			}
			assertSingleControlPost(t, g, "/api/v1/chat/sessions/native:requested/subagents/subagent-1/"+name)
		})
	}
}

func TestAgentControlQualifierResolvesASharedTaskID(t *testing.T) {
	for _, name := range subagentControlNames {
		t.Run(name, func(t *testing.T) {
			owned := map[string][]string{
				"native:a":    {"subagent-1"},
				"cli:default": {"subagent-1"},
			}
			code, stdout, stderr, g := runControlCommand(t, owned, "native:a", subagentControlArgv(name, "subagent-1")...)

			if code != 0 {
				t.Fatalf("lele -s native:a agent %s subagent-1 exited %d: %s", name, code, stderr)
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want no error output", stderr)
			}
			if !strings.Contains(stdout, "subagent-1") {
				t.Errorf("stdout = %q, want the resolved task id", stdout)
			}
			assertSingleControlPost(t, g, "/api/v1/chat/sessions/native:a/subagents/subagent-1/"+name)
		})
	}
}

func TestAgentControlQualifierScopeForSessionTargets(t *testing.T) {
	t.Run("subcommand qualifier rejects a session target", func(t *testing.T) {
		for _, name := range subagentControlNames {
			rest := sessionControlArgv(name, "cli:default")[1:]
			argv := append([]string{name, "-s", "native:a"}, rest...)
			code, _, stderr, g := runControlCommand(t, nil, "", argv...)
			if code == 0 {
				t.Fatalf("lele agent %s -s native:a cli:default exited 0, want the qualifier rejection", name)
			}
			if !strings.Contains(stderr, "only qualifies a subagent task id") {
				t.Errorf("stderr = %q, want the qualifier rejection", stderr)
			}
			if reqs := g.recorded(); len(reqs) != 0 {
				t.Errorf("gateway requests = %+v, want none", reqs)
			}
		}
	})

	t.Run("global qualifier leaves a session target alone", func(t *testing.T) {
		for _, name := range subagentControlNames {
			code, stdout, stderr, g := runControlCommand(t, nil, "native:a", sessionControlArgv(name, "cli:default")...)
			if code != 0 {
				t.Fatalf("lele -s native:a agent %s cli:default exited %d: %s", name, code, stderr)
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want no error output", stderr)
			}
			if stdout == "" {
				t.Errorf("stdout is empty, want the control result")
			}
			assertSingleControlPost(t, g, "/api/v1/chat/sessions/cli:default/"+name)
		}
	})
}

func TestMainForwardsTheSessionQualifierToControlSubcommands(t *testing.T) {
	cases := []struct {
		argv             []string
		wantName         string
		wantAgentSession string
		wantLocalFlag    bool
	}{
		{argv: []string{"lele", "agent", "stop", "-s", "project-a", "subagent-1"}, wantName: "stop", wantAgentSession: "", wantLocalFlag: true},
		{argv: []string{"lele", "-s", "project-a", "agent", "stop", "subagent-1"}, wantName: "stop", wantAgentSession: "project-a"},
		{argv: []string{"lele", "agent", "feedback", "--session", "project-a", "subagent-1", "keep going"}, wantName: "feedback", wantAgentSession: "", wantLocalFlag: true},
	}

	for _, tc := range cases {
		t.Run(strings.Join(tc.argv[1:], " "), func(t *testing.T) {
			capture := captureDispatch(t, tc.argv)
			assertCapturedSessions(t, "agentCmd", capture.agentSessions, []string{tc.wantAgentSession})

			name, rest, ok := agentSubcommand(os.Args[2:])
			if !ok {
				t.Fatalf("main() left os.Args = %v, want a control subcommand after the program and command", os.Args)
			}
			if name != tc.wantName {
				t.Fatalf("control subcommand = %q, want %q", name, tc.wantName)
			}
			carriesFlag := false
			for _, arg := range rest {
				if arg == "-s" || arg == "--session" || strings.HasPrefix(arg, "-s=") || strings.HasPrefix(arg, "--session=") {
					carriesFlag = true
				}
			}
			if carriesFlag != tc.wantLocalFlag {
				t.Errorf("control arguments %v carry session flag = %v, want %v", rest, carriesFlag, tc.wantLocalFlag)
			}
		})
	}
}

func runDispatchedControlCommand(t *testing.T, owned map[string][]string, argv ...string) (int, string, string, *fakeGateway) {
	t.Helper()

	leleDir := newGatewayTestDir(t)
	g := newFakeGateway(t)
	g.respondWith(controlGatewayResponder(owned))
	writeGatewayConfigForDir(t, leleDir, g.server.URL)

	sessionID, remaining := parseSessionFlag(argv)
	if len(remaining) == 0 || remaining[0] != "agent" {
		t.Fatalf("parseSessionFlag(%v) left %v, want the agent subcommand first", argv, remaining)
	}

	var out, errOut bytes.Buffer
	code := runAgentCommand(sessionID, remaining[1:], &out, &errOut)
	return code, out.String(), errOut.String(), g
}

func TestDispatchedControlQualifierScopeForSessionTargets(t *testing.T) {
	for _, name := range subagentControlNames {
		t.Run(name+" with local qualifier rejects a session target", func(t *testing.T) {
			rest := sessionControlArgv(name, "cli:default")[1:]
			argv := append([]string{"agent", name, "-s", "native:a"}, rest...)
			code, _, stderr, g := runDispatchedControlCommand(t, nil, argv...)
			if code == 0 {
				t.Fatalf("lele agent %s -s native:a cli:default exited 0, want the qualifier rejection", name)
			}
			if !strings.Contains(stderr, "only qualifies a subagent task id") {
				t.Errorf("stderr = %q, want the qualifier rejection", stderr)
			}
			if reqs := g.recorded(); len(reqs) != 0 {
				t.Errorf("gateway requests = %+v, want none", reqs)
			}
		})

		t.Run(name+" with local qualifier resolves a subagent target", func(t *testing.T) {
			argv := subagentControlArgv(name, "subagent-1")
			argv = append([]string{"agent", name, "-s", "native:a"}, argv[1:]...)
			code, stdout, stderr, g := runDispatchedControlCommand(t, map[string][]string{"native:a": {"subagent-1"}}, argv...)
			if code != 0 {
				t.Fatalf("lele agent %s -s native:a subagent-1 exited %d: %s", name, code, stderr)
			}
			if !strings.Contains(stdout, "subagent-1") {
				t.Errorf("stdout = %q, want the resolved task id", stdout)
			}
			assertSingleControlPost(t, g, "/api/v1/chat/sessions/native:a/subagents/subagent-1/"+name)
		})
	}
}
