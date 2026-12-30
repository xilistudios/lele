package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/channels"
	"github.com/xilistudios/lele/pkg/config"
)

type gatewayRequest struct {
	Method     string
	Path       string
	RawPath    string
	SessionKey string
	TaskID     string
	Auth       string
	Body       string
}

type fakeGateway struct {
	mu       sync.Mutex
	requests []gatewayRequest
	token    string
	respond  func(http.ResponseWriter, *http.Request)
	server   *httptest.Server
}

func newFakeGateway(t *testing.T) *fakeGateway {
	t.Helper()
	g := &fakeGateway{}

	record := func(w http.ResponseWriter, r *http.Request) {
		g.recordAndRespond(w, r)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/chat/active", record)
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/stop", record)
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/feedback", record)
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/ask", record)
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/subagents/{taskID}/stop", record)
	mux.HandleFunc("POST /api/v1/chat/sessions/{sessionKey}/subagents/{taskID}/feedback", record)

	g.server = httptest.NewServer(mux)
	t.Cleanup(g.server.Close)
	return g
}

func (g *fakeGateway) recordAndRespond(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	g.mu.Lock()
	g.requests = append(g.requests, gatewayRequest{
		Method:     r.Method,
		Path:       r.URL.Path,
		RawPath:    r.URL.EscapedPath(),
		SessionKey: r.PathValue("sessionKey"),
		TaskID:     r.PathValue("taskID"),
		Auth:       r.Header.Get("Authorization"),
		Body:       string(body),
	})
	token, respond := g.token, g.respond
	g.mu.Unlock()

	if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
		writeGatewayFakeError(w, http.StatusUnauthorized, "invalid token", "unauthorized")
		return
	}
	if respond != nil {
		respond(w, r)
		return
	}
	writeGatewayFakeJSON(w, http.StatusOK, map[string]string{})
}

func (g *fakeGateway) respondWith(fn func(http.ResponseWriter, *http.Request)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.respond = fn
}

func (g *fakeGateway) requireToken(token string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.token = token
}

func (g *fakeGateway) recorded() []gatewayRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]gatewayRequest(nil), g.requests...)
}

func writeGatewayFakeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeGatewayFakeError(w http.ResponseWriter, status int, message, code string) {
	writeGatewayFakeJSON(w, status, map[string]string{"error": message, "code": code})
}

func newGatewayTestDir(t *testing.T) string {
	t.Helper()
	leleDir := filepath.Join(t.TempDir(), "lele")
	if err := os.MkdirAll(leleDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", leleDir, err)
	}
	t.Setenv("LELE_CONFIG_DIR", leleDir)
	writeSecretsTestConfig(t, leleDir, secretsTestConfig)
	return leleDir
}

func gatewayTestConfig(t *testing.T, serverURL string) *config.Config {
	t.Helper()
	parsed, err := url.Parse(serverURL)
	if err != nil {
		t.Fatalf("parsing %s: %v", serverURL, err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatalf("parsing the port of %s: %v", serverURL, err)
	}
	cfg := defaultTestConfig()
	cfg.Server.Host = parsed.Hostname()
	cfg.Server.Port = port
	return cfg
}

func (g *fakeGateway) client(t *testing.T) *gatewayClient {
	t.Helper()
	client, err := newGatewayClient(gatewayTestConfig(t, g.server.URL))
	if err != nil {
		t.Fatalf("newGatewayClient: %v", err)
	}
	return client
}

func newGatewayTestClient(t *testing.T, respond func(http.ResponseWriter, *http.Request)) (*gatewayClient, *fakeGateway, string) {
	t.Helper()
	leleDir := newGatewayTestDir(t)
	g := newFakeGateway(t)
	g.respondWith(respond)
	return g.client(t), g, leleDir
}

func gatewayTokenPath(leleDir string) string {
	return filepath.Join(leleDir, cliTokenFileName)
}

func readGatewayTokenFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var cached cliTokenCache
	if err := json.Unmarshal(data, &cached); err != nil {
		t.Fatalf("%s is not a token cache document: %v (%s)", path, err, data)
	}
	return cached.Token
}

func singleGatewayRequest(t *testing.T, g *fakeGateway) gatewayRequest {
	t.Helper()
	reqs := g.recorded()
	if len(reqs) != 1 {
		t.Fatalf("gateway recorded %d requests, want 1", len(reqs))
	}
	return reqs[0]
}

func assertGatewayRequest(t *testing.T, req gatewayRequest, method, path, body, token string) {
	t.Helper()
	if req.Method != method {
		t.Errorf("method = %q, want %q", req.Method, method)
	}
	if req.Path != path {
		t.Errorf("path = %q, want %q", req.Path, path)
	}
	if req.Body != body {
		t.Errorf("body = %q, want %q", req.Body, body)
	}
	if req.Auth != "Bearer "+token {
		t.Errorf("Authorization = %q, want %q", req.Auth, "Bearer "+token)
	}
}

func TestGatewayClientMintsAdminTokenAndListsActiveSessions(t *testing.T) {
	leleDir := newGatewayTestDir(t)
	g := newFakeGateway(t)
	updated := time.Date(2026, 12, 29, 10, 11, 12, 0, time.UTC)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		writeGatewayFakeJSON(w, http.StatusOK, channels.ChatActiveResponse{Sessions: []channels.ActiveSessionInfo{{
			SessionKey: "cli:default",
			Name:       "Default",
			AgentID:    "coder",
			Model:      "anthropic:claude-sonnet",
			Processing: true,
			Updated:    updated,
			Subagents: []channels.SubagentTaskInfo{{
				TaskID:     "subagent-1",
				SessionKey: "cli:default:subagent-1",
				Label:      "scan the repo",
				AgentID:    "coder",
				Status:     "running",
				Summary:    "two files left",
				Iterations: 3,
			}},
		}}})
	})

	cfg := gatewayTestConfig(t, g.server.URL)
	client, err := newGatewayClient(cfg)
	if err != nil {
		t.Fatalf("newGatewayClient: %v", err)
	}
	if client.baseURL != g.server.URL {
		t.Fatalf("baseURL = %q, want %q", client.baseURL, g.server.URL)
	}
	if len(g.recorded()) != 0 {
		t.Fatalf("constructing the client called the gateway %d times, want 0", len(g.recorded()))
	}

	token := readGatewayTokenFile(t, gatewayTokenPath(leleDir))
	if token == "" {
		t.Fatal("cli-token.json holds an empty token after minting")
	}
	if client.token != token {
		t.Fatalf("client token = %q, want the cached token %q", client.token, token)
	}

	authMgr, cleanup, err := newClientAuthManager(cfg, leleDir)
	if err != nil {
		t.Fatalf("newClientAuthManager: %v", err)
	}
	defer cleanup()
	info, ok := authMgr.ValidateToken(token)
	if !ok {
		t.Fatal("the minted CLI token does not validate against the shared store")
	}
	if info.ClientID != channels.LocalCLIClientID {
		t.Fatalf("minted client id = %q, want %q", info.ClientID, channels.LocalCLIClientID)
	}

	resp, err := client.listActive()
	if err != nil {
		t.Fatalf("listActive: %v", err)
	}
	if len(resp.Sessions) != 1 {
		t.Fatalf("listActive returned %d sessions, want 1", len(resp.Sessions))
	}
	session := resp.Sessions[0]
	if session.SessionKey != "cli:default" || session.AgentID != "coder" || session.Model != "anthropic:claude-sonnet" {
		t.Errorf("session = %+v, want the key, agent and model from the gateway", session)
	}
	if !session.Processing {
		t.Error("session.Processing = false, want true")
	}
	if !session.Updated.Equal(updated) {
		t.Errorf("session.Updated = %v, want %v", session.Updated, updated)
	}
	if len(session.Subagents) != 1 {
		t.Fatalf("session has %d subagents, want 1", len(session.Subagents))
	}
	sub := session.Subagents[0]
	if sub.TaskID != "subagent-1" || sub.Status != "running" || sub.Label != "scan the repo" || sub.Iterations != 3 {
		t.Errorf("subagent = %+v, want the task from the gateway", sub)
	}

	req := singleGatewayRequest(t, g)
	assertGatewayRequest(t, req, http.MethodGet, "/api/v1/chat/active", "", token)
}

func TestGatewayClientWrapperRequestsAndResponses(t *testing.T) {
	updated := time.Date(2026, 12, 29, 9, 8, 7, 0, time.UTC)

	cases := []struct {
		name     string
		response any
		call     func(*gatewayClient) error
		method   string
		path     string
		body     string
	}{
		{
			name:     "listActive",
			response: channels.ChatActiveResponse{Sessions: []channels.ActiveSessionInfo{{SessionKey: "cli:default", AgentID: "coder", Processing: true, Updated: updated}}},
			call: func(c *gatewayClient) error {
				resp, err := c.listActive()
				if err != nil {
					return err
				}
				if len(resp.Sessions) != 1 || resp.Sessions[0].SessionKey != "cli:default" {
					return fmt.Errorf("sessions = %+v, want the gateway session", resp.Sessions)
				}
				if !resp.Sessions[0].Processing || !resp.Sessions[0].Updated.Equal(updated) {
					return fmt.Errorf("session = %+v, want processing and the gateway timestamp", resp.Sessions[0])
				}
				return nil
			},
			method: http.MethodGet,
			path:   "/api/v1/chat/active",
		},
		{
			name:     "stopSession",
			response: channels.SessionStopResponse{Result: "interrupted"},
			call: func(c *gatewayClient) error {
				resp, err := c.stopSession("cli:default", "turn")
				if err != nil {
					return err
				}
				if resp.Result != "interrupted" {
					return fmt.Errorf("result = %q, want interrupted", resp.Result)
				}
				return nil
			},
			method: http.MethodPost,
			path:   "/api/v1/chat/sessions/cli:default/stop",
			body:   `{"scope":"turn"}`,
		},
		{
			name:     "sessionFeedback",
			response: channels.FeedbackResponse{Delivery: "injected"},
			call: func(c *gatewayClient) error {
				resp, err := c.sessionFeedback("cli:default", "focus on the tests")
				if err != nil {
					return err
				}
				if resp.Delivery != "injected" {
					return fmt.Errorf("delivery = %q, want injected", resp.Delivery)
				}
				return nil
			},
			method: http.MethodPost,
			path:   "/api/v1/chat/sessions/cli:default/feedback",
			body:   `{"content":"focus on the tests"}`,
		},
		{
			name:     "askSession",
			response: channels.SessionAskResponse{Answer: "two files changed", SessionKey: "cli:default"},
			call: func(c *gatewayClient) error {
				resp, err := c.askSession("cli:default", "what changed?")
				if err != nil {
					return err
				}
				if resp.Answer != "two files changed" || resp.SessionKey != "cli:default" {
					return fmt.Errorf("ask response = %+v, want the answer and the session key", resp)
				}
				return nil
			},
			method: http.MethodPost,
			path:   "/api/v1/chat/sessions/cli:default/ask",
			body:   `{"question":"what changed?"}`,
		},
		{
			name:     "stopSubagent",
			response: channels.SubagentStopResponse{Stopped: true},
			call: func(c *gatewayClient) error {
				resp, err := c.stopSubagent("cli:default", "subagent-1")
				if err != nil {
					return err
				}
				if !resp.Stopped {
					return errors.New("stopped = false, want true")
				}
				return nil
			},
			method: http.MethodPost,
			path:   "/api/v1/chat/sessions/cli:default/subagents/subagent-1/stop",
		},
		{
			name:     "subagentFeedback",
			response: channels.FeedbackResponse{Delivery: "queued"},
			call: func(c *gatewayClient) error {
				resp, err := c.subagentFeedback("cli:default", "subagent-1", "skip step two")
				if err != nil {
					return err
				}
				if resp.Delivery != "queued" {
					return fmt.Errorf("delivery = %q, want queued", resp.Delivery)
				}
				return nil
			},
			method: http.MethodPost,
			path:   "/api/v1/chat/sessions/cli:default/subagents/subagent-1/feedback",
			body:   `{"content":"skip step two"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, g, leleDir := newGatewayTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				writeGatewayFakeJSON(w, http.StatusOK, tc.response)
			})
			if err := tc.call(client); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			token := readGatewayTokenFile(t, gatewayTokenPath(leleDir))
			req := singleGatewayRequest(t, g)
			assertGatewayRequest(t, req, tc.method, tc.path, tc.body, token)
		})
	}
}

func TestGatewayClientTokenCacheMintsOnceAndReuses(t *testing.T) {
	leleDir := newGatewayTestDir(t)
	g := newFakeGateway(t)

	first, err := newGatewayClient(gatewayTestConfig(t, g.server.URL))
	if err != nil {
		t.Fatalf("newGatewayClient: %v", err)
	}
	tokenPath := gatewayTokenPath(leleDir)
	info, err := os.Stat(tokenPath)
	if err != nil {
		t.Fatalf("stat %s: %v", tokenPath, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("cli-token.json mode = %o, want 600", perm)
	}
	firstToken := readGatewayTokenFile(t, tokenPath)
	if firstToken == "" || first.token != firstToken {
		t.Fatalf("client token = %q, cached token = %q, want the same non-empty token", first.token, firstToken)
	}

	second, err := newGatewayClient(gatewayTestConfig(t, g.server.URL))
	if err != nil {
		t.Fatalf("newGatewayClient (cached): %v", err)
	}
	if second.token != firstToken {
		t.Fatalf("second client token = %q, want the cached token %q (must not re-mint)", second.token, firstToken)
	}
	if cached := readGatewayTokenFile(t, tokenPath); cached != firstToken {
		t.Fatalf("cli-token.json = %q after the second client, want the first token %q", cached, firstToken)
	}

	if err := os.Chmod(tokenPath, 0o644); err != nil {
		t.Fatalf("chmod %s: %v", tokenPath, err)
	}
	info, err = os.Stat(tokenPath)
	if err != nil {
		t.Fatalf("stat %s: %v", tokenPath, err)
	}
	if perm := info.Mode().Perm(); perm == 0o600 {
		t.Fatalf("cli-token.json mode = %o, want a relaxed mode before the repair path", perm)
	}
	if err := os.WriteFile(tokenPath, []byte(`{"token":""}`), 0o644); err != nil {
		t.Fatalf("write %s: %v", tokenPath, err)
	}
	third, err := newGatewayClient(gatewayTestConfig(t, g.server.URL))
	if err != nil {
		t.Fatalf("newGatewayClient (empty cache): %v", err)
	}
	if third.token == "" || third.token == firstToken {
		t.Fatalf("third client token = %q, want a freshly minted token", third.token)
	}
	if cached := readGatewayTokenFile(t, tokenPath); cached != third.token {
		t.Fatalf("cli-token.json = %q after re-minting, want %q", cached, third.token)
	}
	info, err = os.Stat(tokenPath)
	if err != nil {
		t.Fatalf("stat %s: %v", tokenPath, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("cli-token.json mode = %o after re-minting, want 600", perm)
	}

	if err := os.WriteFile(tokenPath, []byte("not a token cache"), 0o600); err != nil {
		t.Fatalf("write %s: %v", tokenPath, err)
	}
	fourth, err := newGatewayClient(gatewayTestConfig(t, g.server.URL))
	if err != nil {
		t.Fatalf("newGatewayClient (corrupt cache): %v", err)
	}
	if fourth.token == "" {
		t.Fatal("a corrupt cli-token.json must be replaced by a minted token")
	}
	if cached := readGatewayTokenFile(t, tokenPath); cached != fourth.token {
		t.Fatalf("cli-token.json = %q after a corrupt cache, want %q", cached, fourth.token)
	}

	if reqs := g.recorded(); len(reqs) != 0 {
		t.Fatalf("minting called the gateway %d times, want 0", len(reqs))
	}
}

func TestGatewayClientRetriesOnceAfter401(t *testing.T) {
	leleDir := newGatewayTestDir(t)
	g := newFakeGateway(t)
	staleToken := "stale-cli-token-0001"
	if err := writeCLIToken(gatewayTokenPath(leleDir), staleToken); err != nil {
		t.Fatalf("seeding the token cache: %v", err)
	}

	retryArrived := make(chan struct{}, 1)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+staleToken {
			writeGatewayFakeError(w, http.StatusUnauthorized, "invalid token", "unauthorized")
			return
		}
		retryArrived <- struct{}{}
		writeGatewayFakeJSON(w, http.StatusOK, channels.FeedbackResponse{Delivery: "queued"})
	})

	client, err := newGatewayClient(gatewayTestConfig(t, g.server.URL))
	if err != nil {
		t.Fatalf("newGatewayClient: %v", err)
	}
	if client.retryWait == nil {
		t.Fatal("newGatewayClient left retryWait unset, want the grace wait injected by default")
	}
	release := make(chan time.Time)
	waits := make(chan time.Duration, 1)
	client.retryWait = func(d time.Duration) <-chan time.Time {
		waits <- d
		return release
	}

	type feedbackOutcome struct {
		resp channels.FeedbackResponse
		err  error
	}
	outcome := make(chan feedbackOutcome, 1)
	go func() {
		resp, err := client.sessionFeedback("cli:default", "keep going")
		outcome <- feedbackOutcome{resp: resp, err: err}
	}()

	var delay time.Duration
	select {
	case delay = <-waits:
	case <-time.After(5 * time.Second):
		t.Fatal("the client never asked for the reload grace after the 401")
	}
	if delay <= 0 {
		t.Errorf("reload grace wait = %v, want a positive wait", delay)
	}

	select {
	case release <- time.Time{}:
	case <-retryArrived:
		t.Fatal("the client retried before the reload grace elapsed")
	}

	select {
	case <-retryArrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the retry never reached the gateway after the reload grace elapsed")
	}

	var result feedbackOutcome
	select {
	case result = <-outcome:
	case <-time.After(5 * time.Second):
		t.Fatal("sessionFeedback did not return after the gateway accepted the retry")
	}
	if result.err != nil {
		t.Fatalf("sessionFeedback after a 401: %v", result.err)
	}
	if result.resp.Delivery != "queued" {
		t.Fatalf("delivery = %q, want queued", result.resp.Delivery)
	}

	select {
	case second := <-waits:
		t.Errorf("the client asked for a second reload grace of %v, want only one", second)
	default:
	}

	reqs := g.recorded()
	if len(reqs) != 2 {
		t.Fatalf("gateway recorded %d requests, want 2 (attempt + retry)", len(reqs))
	}
	if reqs[0].Auth != "Bearer "+staleToken {
		t.Errorf("first attempt Authorization = %q, want the stale token", reqs[0].Auth)
	}
	refreshed := readGatewayTokenFile(t, gatewayTokenPath(leleDir))
	if refreshed == "" || refreshed == staleToken {
		t.Fatalf("cli-token.json = %q, want a freshly minted token", refreshed)
	}
	if reqs[1].Auth != "Bearer "+refreshed {
		t.Errorf("retry Authorization = %q, want the refreshed token", reqs[1].Auth)
	}
	if reqs[1].Method != reqs[0].Method || reqs[1].Path != reqs[0].Path || reqs[1].Body != reqs[0].Body {
		t.Errorf("retry request = %+v, want the same method, path and body as %+v", reqs[1], reqs[0])
	}
	if !strings.Contains(reqs[1].Body, "keep going") {
		t.Errorf("retry body = %q, want the feedback content", reqs[1].Body)
	}
}

func TestGatewayClientDouble401Fails(t *testing.T) {
	leleDir := newGatewayTestDir(t)
	g := newFakeGateway(t)
	g.requireToken("a-token-the-cli-never-holds")

	client, err := newGatewayClient(gatewayTestConfig(t, g.server.URL))
	if err != nil {
		t.Fatalf("newGatewayClient: %v", err)
	}
	initialToken := client.token

	if _, err := client.sessionFeedback("cli:default", "hi"); err == nil {
		t.Fatal("sessionFeedback succeeded against a gateway that rejects every token")
	} else {
		if !strings.Contains(err.Error(), "invalid token") {
			t.Errorf("error = %q, want the server message", err)
		}
		if !strings.Contains(err.Error(), "unauthorized") {
			t.Errorf("error = %q, want the server error code", err)
		}
	}

	if reqs := g.recorded(); len(reqs) != 2 {
		t.Fatalf("gateway recorded %d requests, want 2 (attempt + one retry)", len(reqs))
	}
	refreshed := readGatewayTokenFile(t, gatewayTokenPath(leleDir))
	if refreshed == "" || refreshed == initialToken {
		t.Fatalf("cli-token.json = %q, want the re-minted token %q replaced", refreshed, initialToken)
	}
}

func TestGatewayClientUnreachableGateway(t *testing.T) {
	newGatewayTestDir(t)
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	serverURL := closed.URL
	closed.Close()

	client, err := newGatewayClient(gatewayTestConfig(t, serverURL))
	if err != nil {
		t.Fatalf("newGatewayClient: %v", err)
	}

	_, err = client.listActive()
	if err == nil {
		t.Fatal("listActive succeeded against a closed gateway")
	}
	message := err.Error()
	if !strings.Contains(message, "not reachable") {
		t.Errorf("error = %q, want a not-reachable message", message)
	}
	if !strings.Contains(message, client.baseURL) {
		t.Errorf("error = %q, want the gateway URL %q", message, client.baseURL)
	}
	if !strings.Contains(message, "lele gateway") {
		t.Errorf("error = %q, want the 'lele gateway' start hint", message)
	}
}

func TestGatewayClientServerErrorIncludesMessageAndCode(t *testing.T) {
	t.Run("json error body", func(t *testing.T) {
		client, _, _ := newGatewayTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeGatewayFakeError(w, http.StatusConflict, "subagent task subagent-1 is not active (status: completed)", "subagent_not_active")
		})

		_, err := client.subagentFeedback("cli:default", "subagent-1", "keep going")
		if err == nil {
			t.Fatal("subagentFeedback succeeded on a 409 response")
		}
		message := err.Error()
		if !strings.Contains(message, "subagent task subagent-1 is not active (status: completed)") {
			t.Errorf("error = %q, want the server message", message)
		}
		if !strings.Contains(message, "subagent_not_active") {
			t.Errorf("error = %q, want the server error code", message)
		}

		var apiErr *gatewayAPIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("error = %v, want a *gatewayAPIError", err)
		}
		if apiErr.Status != http.StatusConflict {
			t.Errorf("status = %d, want %d", apiErr.Status, http.StatusConflict)
		}
		if apiErr.Code != "subagent_not_active" {
			t.Errorf("code = %q, want subagent_not_active", apiErr.Code)
		}
	})

	t.Run("undecodable body", func(t *testing.T) {
		client, _, _ := newGatewayTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusServiceUnavailable)
		})

		_, err := client.stopSession("cli:default", "session")
		if err == nil {
			t.Fatal("stopSession succeeded on a 503 response")
		}
		message := err.Error()
		if !strings.Contains(message, "503") || !strings.Contains(message, http.StatusText(http.StatusServiceUnavailable)) {
			t.Errorf("error = %q, want the status code and text", message)
		}
	})
}

func TestGatewayClientEscapesSessionKeysAndTaskIDs(t *testing.T) {
	sessionKeys := []string{
		"cli:default",
		"native:31ad80d5-0000-4000-8000-000000000000:subagent-1",
		"tui:with space",
		"cli:per%cent",
		"cli:slash/key",
	}

	for _, key := range sessionKeys {
		t.Run(key, func(t *testing.T) {
			client, g, _ := newGatewayTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				writeGatewayFakeJSON(w, http.StatusOK, channels.FeedbackResponse{Delivery: "queued"})
			})

			if _, err := client.subagentFeedback(key, "subagent-7", "go on"); err != nil {
				t.Fatalf("subagentFeedback(%q): %v", key, err)
			}

			req := singleGatewayRequest(t, g)
			if req.SessionKey != key {
				t.Errorf("handler sessionKey = %q, want %q (raw path %q)", req.SessionKey, key, req.RawPath)
			}
			if req.TaskID != "subagent-7" {
				t.Errorf("handler taskID = %q, want subagent-7", req.TaskID)
			}
			if req.Method != http.MethodPost {
				t.Errorf("method = %q, want POST", req.Method)
			}
			if strings.Contains(req.RawPath, " ") {
				t.Errorf("raw path %q carries an unescaped space", req.RawPath)
			}
		})
	}
}

type gatewayTransportCall struct {
	Method      string
	Auth        string
	Deadline    time.Time
	HasDeadline bool
	CapturedAt  time.Time
}

type gatewayRecordingTransport struct {
	started chan gatewayTransportCall
	gate    chan struct{}
}

func newGatewayRecordingTransport() *gatewayRecordingTransport {
	return &gatewayRecordingTransport{
		started: make(chan gatewayTransportCall, 8),
		gate:    make(chan struct{}),
	}
}

func (rt *gatewayRecordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	deadline, hasDeadline := req.Context().Deadline()
	call := gatewayTransportCall{
		Method:      req.Method,
		Auth:        req.Header.Get("Authorization"),
		Deadline:    deadline,
		HasDeadline: hasDeadline,
		CapturedAt:  time.Now(),
	}
	rt.started <- call
	<-rt.gate

	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader("{}")),
		Request:    req,
	}, nil
}

func (rt *gatewayRecordingTransport) perform(t *testing.T, run func() error) gatewayTransportCall {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- run() }()

	var call gatewayTransportCall
	select {
	case call = <-rt.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the gateway client issued no request through the transport")
	}
	rt.gate <- struct{}{}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("request through the recording transport: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the gateway request did not complete after the transport released the response")
	}
	return call
}

func assertGatewayDeadlineBudget(t *testing.T, name string, call gatewayTransportCall, timeout time.Duration) {
	t.Helper()
	if !call.HasDeadline {
		t.Fatalf("%s request carries no deadline", name)
	}
	if !call.Deadline.After(call.CapturedAt) {
		t.Errorf("%s deadline = %v, want it after the request was issued (%v)", name, call.Deadline, call.CapturedAt)
	}
	budget := call.Deadline.Sub(call.CapturedAt)
	if budget > timeout {
		t.Errorf("%s deadline budget = %v, want no more than %v", name, budget, timeout)
	}
	if budget < timeout/2 {
		t.Errorf("%s deadline budget = %v, want comfortably more than half of %v", name, budget, timeout)
	}
}

func TestGatewayClientTimeouts(t *testing.T) {
	if gatewayAskTimeout <= gatewayDefaultTimeout {
		t.Fatalf("gatewayAskTimeout = %v, want more than gatewayDefaultTimeout = %v", gatewayAskTimeout, gatewayDefaultTimeout)
	}

	leleDir := newGatewayTestDir(t)
	cfg := defaultTestConfig()
	cfg.Server.Host = "127.0.0.1"
	cfg.Server.Port = 18790
	client, err := newGatewayClient(cfg)
	if err != nil {
		t.Fatalf("newGatewayClient: %v", err)
	}
	transport := newGatewayRecordingTransport()
	client.httpClient.Transport = transport

	list := transport.perform(t, func() error {
		_, err := client.listActive()
		return err
	})
	assertGatewayDeadlineBudget(t, "listActive", list, gatewayDefaultTimeout)

	ask := transport.perform(t, func() error {
		_, err := client.askSession("cli:default", "why so slow?")
		return err
	})
	assertGatewayDeadlineBudget(t, "askSession", ask, gatewayAskTimeout)
	if !ask.Deadline.After(list.Deadline) {
		t.Errorf("askSession deadline = %v, want it further out than the listActive deadline %v", ask.Deadline, list.Deadline)
	}

	stop := transport.perform(t, func() error {
		_, err := client.stopSession("cli:default", "session")
		return err
	})
	assertGatewayDeadlineBudget(t, "stopSession", stop, gatewayDefaultTimeout)

	token := readGatewayTokenFile(t, gatewayTokenPath(leleDir))
	if token == "" {
		t.Fatal("cli-token.json holds an empty token")
	}
	for _, call := range []gatewayTransportCall{list, ask, stop} {
		if call.Auth != "Bearer "+token {
			t.Errorf("%s Authorization = %q, want the cached token reused across calls", call.Method, call.Auth)
		}
	}
}

func TestGatewayClientLoopbackHostGuard(t *testing.T) {
	const port = 18790

	cases := []struct {
		name       string
		host       string
		wantBase   string
		wantReject bool
	}{
		{name: "unset host", host: "", wantBase: "http://127.0.0.1:18790"},
		{name: "ipv4 loopback", host: "127.0.0.1", wantBase: "http://127.0.0.1:18790"},
		{name: "ipv4 loopback range", host: "127.0.0.5", wantBase: "http://127.0.0.5:18790"},
		{name: "ipv6 loopback", host: "::1", wantBase: "http://[::1]:18790"},
		{name: "bracketed ipv6 loopback", host: "[::1]", wantBase: "http://[::1]:18790"},
		{name: "localhost", host: "localhost", wantBase: "http://localhost:18790"},
		{name: "localhost mixed case", host: "LocalHost", wantBase: "http://localhost:18790"},
		{name: "ipv4 wildcard", host: "0.0.0.0", wantBase: "http://127.0.0.1:18790"},
		{name: "ipv6 wildcard", host: "::", wantBase: "http://127.0.0.1:18790"},
		{name: "bracketed ipv6 wildcard", host: "[::]", wantBase: "http://127.0.0.1:18790"},
		{name: "lan ip", host: "192.168.1.5", wantReject: true},
		{name: "lan ipv6", host: "fd00::7", wantReject: true},
		{name: "public hostname", host: "gateway.example.com", wantReject: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			leleDir := newGatewayTestDir(t)
			cfg := defaultTestConfig()
			cfg.Server.Host = tc.host
			cfg.Server.Port = port

			client, err := newGatewayClient(cfg)

			if !tc.wantReject {
				if err != nil {
					t.Fatalf("newGatewayClient(%q): %v", tc.host, err)
				}
				if client.baseURL != tc.wantBase {
					t.Fatalf("baseURL = %q, want %q", client.baseURL, tc.wantBase)
				}
				return
			}

			if err == nil {
				t.Fatalf("newGatewayClient(%q) built baseURL %q, want a refusal to send the admin token off the loopback interface", tc.host, client.baseURL)
			}
			message := err.Error()
			if !strings.Contains(message, "loopback gateway") {
				t.Errorf("error = %q, want a loopback-only explanation", message)
			}
			if !strings.Contains(message, tc.host) {
				t.Errorf("error = %q, want the configured host %q named", message, tc.host)
			}
			if !strings.Contains(message, "lele gateway") {
				t.Errorf("error = %q, want the 'lele gateway' hint", message)
			}

			tokenPath := gatewayTokenPath(leleDir)
			if _, statErr := os.Stat(tokenPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("stat %s = %v, want no CLI token minted for a non-loopback host", tokenPath, statErr)
			}
			authMgr, cleanup, err := newClientAuthManager(cfg, leleDir)
			if err != nil {
				t.Fatalf("newClientAuthManager: %v", err)
			}
			defer cleanup()
			if clients := authMgr.ListClients(); len(clients) != 0 {
				t.Errorf("client store holds %d clients, want none registered for a non-loopback host", len(clients))
			}
		})
	}
}
