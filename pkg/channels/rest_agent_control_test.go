package channels

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/providers"
)

type agentControlErrorLoop struct {
	*nativeTestAgentLoop
	sessionFeedbackErr  error
	subagentFeedbackErr error
	askErr              error
}

func (m *agentControlErrorLoop) SendSessionFeedback(sessionKey, content string) (string, error) {
	if m.sessionFeedbackErr != nil {
		return "", m.sessionFeedbackErr
	}
	return m.nativeTestAgentLoop.SendSessionFeedback(sessionKey, content)
}

func (m *agentControlErrorLoop) SendSubagentFeedback(ctx context.Context, sessionKey, taskID, content string) (string, error) {
	if m.subagentFeedbackErr != nil {
		return "", m.subagentFeedbackErr
	}
	return m.nativeTestAgentLoop.SendSubagentFeedback(ctx, sessionKey, taskID, content)
}

func (m *agentControlErrorLoop) AskAboutSession(ctx context.Context, sessionKey, question string) (string, error) {
	if m.askErr != nil {
		return "", m.askErr
	}
	return m.nativeTestAgentLoop.AskAboutSession(ctx, sessionKey, question)
}

func registerLocalCLIToken(t *testing.T, ts *nativeTestServer) string {
	t.Helper()

	token, err := ts.channel.auth.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("RegisterLocalCLIClient() error = %v", err)
	}
	return token
}

func doAgentControlRequest(t *testing.T, ts *nativeTestServer, token, method, path, body string) (int, []byte) {
	t.Helper()

	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, ts.server.URL+path, reader)
	if err != nil {
		t.Fatalf("NewRequest() error = %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	return resp.StatusCode, data
}

func sessionPath(sessionKey, suffix string) string {
	return "/api/v1/chat/sessions/" + url.PathEscape(sessionKey) + suffix
}

func jsonBody(v interface{}) string {
	return string(mustMarshal(v))
}

func decodeAgentControlError(t *testing.T, data []byte) APIError {
	t.Helper()

	var payload APIError
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal(%s) error = %v", string(data), err)
	}
	return payload
}

func requireAgentControlError(t *testing.T, status int, data []byte, wantStatus int, wantCode string) {
	t.Helper()

	if status != wantStatus {
		t.Fatalf("status = %d, want %d (body %s)", status, wantStatus, string(data))
	}
	payload := decodeAgentControlError(t, data)
	if payload.Code != wantCode {
		t.Fatalf("error code = %q, want %q (body %s)", payload.Code, wantCode, string(data))
	}
}

func seedActiveSession(loop *nativeTestAgentLoop, sessionKey string) {
	loop.histories[sessionKey] = []providers.Message{{Role: "user", Content: "hello"}}
	loop.processing[sessionKey] = true
}

func seedSubagentTask(loop *nativeTestAgentLoop, sessionKey, taskID, status string) {
	loop.sessionSubagents[sessionKey] = append(loop.sessionSubagents[sessionKey], SubagentTaskInfo{
		TaskID:     taskID,
		SessionKey: sessionKey + ":" + taskID,
		Status:     status,
	})
}

func TestChatActive_RequiresAuth(t *testing.T) {
	ts := newNativeTestServer(t)

	status, data := doAgentControlRequest(t, ts, "", http.MethodGet, "/api/v1/chat/active", "")
	requireAgentControlError(t, status, data, http.StatusUnauthorized, "auth_missing")
}

func TestChatActive_ListsEveryActiveSession(t *testing.T) {
	ts := newNativeTestServer(t)

	keys := []string{"native:" + ts.clientID, "native:other-client-id", "tui:chat:abc"}
	for _, key := range keys {
		seedActiveSession(ts.loop, key)
	}

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodGet, "/api/v1/chat/active", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload ChatActiveResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if len(payload.Sessions) != len(keys) {
		t.Fatalf("sessions = %d, want %d (body %s)", len(payload.Sessions), len(keys), string(data))
	}
	seen := make(map[string]bool, len(payload.Sessions))
	for _, entry := range payload.Sessions {
		seen[entry.SessionKey] = true
		if !entry.Processing {
			t.Errorf("session %q processing = false, want true", entry.SessionKey)
		}
	}
	for _, key := range keys {
		if !seen[key] {
			t.Errorf("active session %q missing from %v", key, seen)
		}
	}
}

func TestChatActive_CliLocalSeesEverySession(t *testing.T) {
	ts := newNativeTestServer(t)

	keys := []string{
		"native:" + ts.clientID,
		"native:other-client-id",
		"tui:chat:abc",
		"cli:default",
	}
	for _, key := range keys {
		seedActiveSession(ts.loop, key)
	}

	token := registerLocalCLIToken(t, ts)

	status, data := doAgentControlRequest(t, ts, token, http.MethodGet, "/api/v1/chat/active", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload ChatActiveResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}

	seen := make(map[string]bool, len(payload.Sessions))
	for _, entry := range payload.Sessions {
		seen[entry.SessionKey] = true
	}
	for _, key := range keys {
		if !seen[key] {
			t.Errorf("expected session %q in active list, got %v", key, seen)
		}
	}
}

func TestChatActive_NilAgentLoopReturnsEmptyList(t *testing.T) {
	ts := newNativeTestServer(t)
	ts.channel.agentLoop = nil

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodGet, "/api/v1/chat/active", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload ChatActiveResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if len(payload.Sessions) != 0 {
		t.Fatalf("sessions = %d, want 0", len(payload.Sessions))
	}
}

func TestSessionStop_RequiresAuth(t *testing.T) {
	ts := newNativeTestServer(t)

	status, data := doAgentControlRequest(t, ts, "", http.MethodPost, sessionPath("native:other", "/stop"), "")
	requireAgentControlError(t, status, data, http.StatusUnauthorized, "auth_missing")
}

func TestSessionStop_DefaultsToSessionScope(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/stop"), "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload SessionStopResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if payload.Result != "stopped" {
		t.Fatalf("result = %q, want %q", payload.Result, "stopped")
	}
}

func TestSessionStop_TurnScopeInterrupts(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	body := jsonBody(SessionStopRequest{Scope: CancelScopeTurn})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/stop"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload SessionStopResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if payload.Result != "interrupted" {
		t.Fatalf("result = %q, want %q", payload.Result, "interrupted")
	}
}

func TestSessionStop_InvalidScope(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	body := jsonBody(SessionStopRequest{Scope: "everything"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/stop"), body)
	requireAgentControlError(t, status, data, http.StatusBadRequest, "scope_invalid")
}

func TestSessionStop_BodyInvalid(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/stop"), "{not json")
	requireAgentControlError(t, status, data, http.StatusBadRequest, "body_invalid")
}

func TestSessionStop_StopsAnySession(t *testing.T) {
	ts := newNativeTestServer(t)

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath("native:other-client-id", "/stop"), "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload SessionStopResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if payload.Result != "stopped" {
		t.Fatalf("result = %q, want %q", payload.Result, "stopped")
	}
}

func TestSessionStop_CliLocalAllowedOnAnySession(t *testing.T) {
	ts := newNativeTestServer(t)
	token := registerLocalCLIToken(t, ts)

	for _, sessionKey := range []string{"tui:chat:abc", "cli:default", "native:other-client-id"} {
		status, data := doAgentControlRequest(t, ts, token, http.MethodPost, sessionPath(sessionKey, "/stop"), "")
		if status != http.StatusOK {
			t.Fatalf("session %q: status = %d, want %d (body %s)", sessionKey, status, http.StatusOK, string(data))
		}
	}
}

func TestSessionFeedback_QueuedForIdleSession(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	body := jsonBody(SessionFeedbackRequest{Content: "  focus on the tests  "})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/feedback"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload FeedbackResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if payload.Delivery != "queued" {
		t.Fatalf("delivery = %q, want %q", payload.Delivery, "queued")
	}

	calls := ts.loop.sessionFeedbackCalls()
	if len(calls) != 1 {
		t.Fatalf("feedback calls = %d, want 1", len(calls))
	}
	if calls[0].sessionKey != sessionKey {
		t.Errorf("session_key = %q, want %q", calls[0].sessionKey, sessionKey)
	}
	if calls[0].content != "focus on the tests" {
		t.Errorf("content = %q, want %q", calls[0].content, "focus on the tests")
	}
}

func TestSessionFeedback_InjectedForProcessingSession(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID
	seedActiveSession(ts.loop, sessionKey)

	body := jsonBody(SessionFeedbackRequest{Content: "stop digging"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/feedback"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload FeedbackResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if payload.Delivery != "injected" {
		t.Fatalf("delivery = %q, want %q", payload.Delivery, "injected")
	}
}

func TestSessionFeedback_ContentMissing(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	body := jsonBody(SessionFeedbackRequest{Content: "   "})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/feedback"), body)
	requireAgentControlError(t, status, data, http.StatusBadRequest, "content_missing")

	if calls := ts.loop.sessionFeedbackCalls(); len(calls) != 0 {
		t.Fatalf("feedback calls = %d, want 0", len(calls))
	}
}

func TestSessionFeedback_BodyInvalid(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/feedback"), "nope")
	requireAgentControlError(t, status, data, http.StatusBadRequest, "body_invalid")
}

func TestSessionFeedback_RequiresAuth(t *testing.T) {
	ts := newNativeTestServer(t)

	body := jsonBody(SessionFeedbackRequest{Content: "hi"})
	status, data := doAgentControlRequest(t, ts, "", http.MethodPost, sessionPath("native:"+ts.clientID, "/feedback"), body)
	requireAgentControlError(t, status, data, http.StatusUnauthorized, "auth_missing")
}

func TestSessionFeedback_CarriesToAnySession(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:other-client-id"

	body := jsonBody(SessionFeedbackRequest{Content: "hi"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/feedback"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload FeedbackResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if payload.Delivery != "queued" {
		t.Fatalf("delivery = %q, want %q", payload.Delivery, "queued")
	}

	calls := ts.loop.sessionFeedbackCalls()
	if len(calls) != 1 || calls[0].sessionKey != sessionKey {
		t.Fatalf("feedback calls = %+v, want one call for %q", calls, sessionKey)
	}
}

func TestSessionFeedback_CliLocalAllowedOnAnySession(t *testing.T) {
	ts := newNativeTestServer(t)
	token := registerLocalCLIToken(t, ts)
	sessionKey := "cli:default"

	body := jsonBody(SessionFeedbackRequest{Content: "carry on"})
	status, data := doAgentControlRequest(t, ts, token, http.MethodPost, sessionPath(sessionKey, "/feedback"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	calls := ts.loop.sessionFeedbackCalls()
	if len(calls) != 1 || calls[0].sessionKey != sessionKey {
		t.Fatalf("feedback calls = %+v, want one call for %q", calls, sessionKey)
	}
}

func TestSessionFeedback_LoopErrorReturns500(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID
	ts.channel.agentLoop = &agentControlErrorLoop{
		nativeTestAgentLoop: ts.loop,
		sessionFeedbackErr:  errors.New("inbound publish failed"),
	}

	body := jsonBody(SessionFeedbackRequest{Content: "hi"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/feedback"), body)
	requireAgentControlError(t, status, data, http.StatusInternalServerError, "feedback_failed")

	if payload := decodeAgentControlError(t, data); payload.Message != "inbound publish failed" {
		t.Fatalf("message = %q, want %q", payload.Message, "inbound publish failed")
	}
}

func TestSessionAsk_ReturnsAnswer(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID
	seedActiveSession(ts.loop, sessionKey)
	ts.loop.askAnswer = "The session is running the test suite."

	body := jsonBody(SessionAskRequest{Question: "  what is it doing?  "})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/ask"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload SessionAskResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if payload.Answer != "The session is running the test suite." {
		t.Fatalf("answer = %q, want %q", payload.Answer, "The session is running the test suite.")
	}
	if payload.SessionKey != sessionKey {
		t.Fatalf("session_key = %q, want %q", payload.SessionKey, sessionKey)
	}

	calls := ts.loop.sessionAskCalls()
	if len(calls) != 1 {
		t.Fatalf("ask calls = %d, want 1", len(calls))
	}
	if calls[0].sessionKey != sessionKey || calls[0].question != "what is it doing?" {
		t.Fatalf("ask call = %+v, want %q / %q", calls[0], sessionKey, "what is it doing?")
	}
}

func TestSessionAsk_QuestionMissing(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID
	seedActiveSession(ts.loop, sessionKey)

	body := jsonBody(SessionAskRequest{Question: " "})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/ask"), body)
	requireAgentControlError(t, status, data, http.StatusBadRequest, "question_missing")
}

func TestSessionAsk_BodyInvalid(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/ask"), "[")
	requireAgentControlError(t, status, data, http.StatusBadRequest, "body_invalid")
}

func TestSessionAsk_RequiresAuth(t *testing.T) {
	ts := newNativeTestServer(t)

	body := jsonBody(SessionAskRequest{Question: "hi"})
	status, data := doAgentControlRequest(t, ts, "", http.MethodPost, sessionPath("native:"+ts.clientID, "/ask"), body)
	requireAgentControlError(t, status, data, http.StatusUnauthorized, "auth_missing")
}

func TestSessionAsk_AnswersAboutAnySession(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:other-client-id"
	seedActiveSession(ts.loop, sessionKey)

	body := jsonBody(SessionAskRequest{Question: "hi"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/ask"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload SessionAskResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if payload.SessionKey != sessionKey {
		t.Fatalf("session_key = %q, want %q", payload.SessionKey, sessionKey)
	}
	if calls := ts.loop.sessionAskCalls(); len(calls) != 1 || calls[0].sessionKey != sessionKey {
		t.Fatalf("ask calls = %+v, want one call for %q", calls, sessionKey)
	}
}

func TestSessionAsk_EmptySessionReturns404(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	body := jsonBody(SessionAskRequest{Question: "what happened?"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/ask"), body)
	requireAgentControlError(t, status, data, http.StatusNotFound, "session_not_found")
}

func TestSessionAsk_ProviderFailureReturns502(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID
	seedActiveSession(ts.loop, sessionKey)
	ts.channel.agentLoop = &agentControlErrorLoop{
		nativeTestAgentLoop: ts.loop,
		askErr:              errors.New("provider unreachable"),
	}

	body := jsonBody(SessionAskRequest{Question: "what happened?"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/ask"), body)
	requireAgentControlError(t, status, data, http.StatusBadGateway, "ask_failed")
}

func TestSessionAsk_CliLocalAllowedOnAnySession(t *testing.T) {
	ts := newNativeTestServer(t)
	seedActiveSession(ts.loop, "tui:chat:abc")
	ts.loop.askAnswer = "It is waiting for approval."
	token := registerLocalCLIToken(t, ts)

	body := jsonBody(SessionAskRequest{Question: "status?"})
	status, data := doAgentControlRequest(t, ts, token, http.MethodPost, sessionPath("tui:chat:abc", "/ask"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload SessionAskResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if payload.Answer != "It is waiting for approval." {
		t.Fatalf("answer = %q, want %q", payload.Answer, "It is waiting for approval.")
	}
	if payload.SessionKey != "tui:chat:abc" {
		t.Fatalf("session_key = %q, want %q", payload.SessionKey, "tui:chat:abc")
	}
}

func TestSubagentStop_StopsRunningTask(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID
	seedSubagentTask(ts.loop, sessionKey, "subagent-1", "running")

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-1/stop"), "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload SubagentStopResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if !payload.Stopped {
		t.Fatal("expected stopped = true")
	}

	tasks := ts.loop.GetSessionSubagents(sessionKey)
	if len(tasks) != 1 || tasks[0].Status != "cancelled" {
		t.Fatalf("tasks = %+v, want one cancelled task", tasks)
	}
}

func TestSubagentStop_StopsOnlyOwnedTaskWhenIDsCollideAcrossSessions(t *testing.T) {
	ts := newNativeTestServer(t)
	ownKey := "native:" + ts.clientID
	foreignKey := "native:other-client-id"
	seedSubagentTask(ts.loop, ownKey, "subagent-1", "running")
	seedSubagentTask(ts.loop, foreignKey, "subagent-1", "running")

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(ownKey, "/subagents/subagent-1/stop"), "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	own := ts.loop.GetSessionSubagents(ownKey)
	if len(own) != 1 || own[0].Status != "cancelled" {
		t.Errorf("own tasks = %+v, want subagent-1 cancelled", own)
	}
	foreign := ts.loop.GetSessionSubagents(foreignKey)
	if len(foreign) != 1 || foreign[0].Status != "running" {
		t.Errorf("foreign tasks = %+v, want subagent-1 untouched", foreign)
	}
}

func TestSubagentStop_ForeignTaskIDReturns404(t *testing.T) {
	ts := newNativeTestServer(t)
	ownKey := "native:" + ts.clientID
	foreignKey := "native:other-client-id"
	seedActiveSession(ts.loop, ownKey)
	seedSubagentTask(ts.loop, ownKey, "subagent-1", "running")
	seedSubagentTask(ts.loop, foreignKey, "subagent-2", "running")

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(ownKey, "/subagents/subagent-2/stop"), "")
	requireAgentControlError(t, status, data, http.StatusNotFound, "subagent_not_found")

	foreign := ts.loop.GetSessionSubagents(foreignKey)
	if len(foreign) != 1 || foreign[0].Status != "running" {
		t.Errorf("foreign tasks = %+v, want subagent-2 untouched", foreign)
	}
}

func TestSubagentStop_UnknownTaskReturns404(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-9/stop"), "")
	requireAgentControlError(t, status, data, http.StatusNotFound, "subagent_not_found")
}

func TestSubagentStop_InvalidTaskID(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	for _, taskID := range []string{"abc", "subagent-", "subagent-1x", "subagent-" + strings.Repeat("9", 60)} {
		status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/"+taskID+"/stop"), "")
		requireAgentControlError(t, status, data, http.StatusBadRequest, "subagent_id_invalid")
	}
}

func TestSubagentStop_RequiresAuth(t *testing.T) {
	ts := newNativeTestServer(t)

	status, data := doAgentControlRequest(t, ts, "", http.MethodPost, sessionPath("native:other", "/subagents/subagent-1/stop"), "")
	requireAgentControlError(t, status, data, http.StatusUnauthorized, "auth_missing")
}

func TestSubagentStop_StopsAnySubagent(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:other-client-id"
	seedSubagentTask(ts.loop, sessionKey, "subagent-1", "running")

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-1/stop"), "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload SubagentStopResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if !payload.Stopped {
		t.Fatal("stopped = false, want true")
	}

	tasks := ts.loop.GetSessionSubagents(sessionKey)
	if len(tasks) != 1 || tasks[0].Status != "cancelled" {
		t.Fatalf("tasks = %+v, want the task cancelled", tasks)
	}
}

func TestSubagentStop_CliLocalAllowedOnAnySession(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "tui:chat:abc"
	seedSubagentTask(ts.loop, sessionKey, "subagent-2", "pending")
	token := registerLocalCLIToken(t, ts)

	status, data := doAgentControlRequest(t, ts, token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-2/stop"), "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}
}

func TestSubagentFeedback_QueuesForRunningTask(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID
	seedSubagentTask(ts.loop, sessionKey, "subagent-1", "running")

	body := jsonBody(SessionFeedbackRequest{Content: "  prefer table tests  "})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-1/feedback"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload FeedbackResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if payload.Delivery != "queued" {
		t.Fatalf("delivery = %q, want %q", payload.Delivery, "queued")
	}

	calls := ts.loop.subagentFeedbackCalls()
	if len(calls) != 1 {
		t.Fatalf("subagent feedback calls = %d, want 1", len(calls))
	}
	if calls[0].sessionKey != sessionKey || calls[0].taskID != "subagent-1" || calls[0].content != "prefer table tests" {
		t.Fatalf("subagent feedback call = %+v, want %q / %q / %q", calls[0], sessionKey, "subagent-1", "prefer table tests")
	}
}

func TestSubagentFeedback_ContinuesNeedsContextTask(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID
	seedSubagentTask(ts.loop, sessionKey, "subagent-3", "needs_context")

	body := jsonBody(SessionFeedbackRequest{Content: "use the staging key"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-3/feedback"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload FeedbackResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if payload.Delivery != "continued" {
		t.Fatalf("delivery = %q, want %q", payload.Delivery, "continued")
	}
}

func TestSubagentFeedback_TerminalTaskReturns409(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID
	seedSubagentTask(ts.loop, sessionKey, "subagent-4", "completed")

	body := jsonBody(SessionFeedbackRequest{Content: "one more thing"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-4/feedback"), body)
	requireAgentControlError(t, status, data, http.StatusConflict, "subagent_not_active")
}

func TestSubagentFeedback_OwnSessionKeyWithForeignTaskIDReturns404(t *testing.T) {
	ts := newNativeTestServer(t)
	ownKey := "native:" + ts.clientID
	foreignKey := "native:other-client-id"
	seedActiveSession(ts.loop, ownKey)
	seedSubagentTask(ts.loop, ownKey, "subagent-1", "running")
	seedSubagentTask(ts.loop, foreignKey, "subagent-2", "running")

	body := jsonBody(SessionFeedbackRequest{Content: "steer it"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(ownKey, "/subagents/subagent-2/feedback"), body)
	requireAgentControlError(t, status, data, http.StatusNotFound, "subagent_not_found")

	if calls := ts.loop.subagentFeedbackCalls(); len(calls) != 0 {
		t.Fatalf("subagent feedback calls = %+v, want none", calls)
	}
	foreign := ts.loop.GetSessionSubagents(foreignKey)
	if len(foreign) != 1 || foreign[0].Status != "running" {
		t.Errorf("foreign tasks = %+v, want subagent-2 untouched", foreign)
	}
}

func TestSubagentFeedback_ScopesQueuedFeedbackToOwnedTask(t *testing.T) {
	ts := newNativeTestServer(t)
	ownKey := "native:" + ts.clientID
	foreignKey := "native:other-client-id"
	seedActiveSession(ts.loop, ownKey)
	seedSubagentTask(ts.loop, ownKey, "subagent-1", "running")
	seedSubagentTask(ts.loop, foreignKey, "subagent-1", "running")

	body := jsonBody(SessionFeedbackRequest{Content: "steer it"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(ownKey, "/subagents/subagent-1/feedback"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	calls := ts.loop.subagentFeedbackCalls()
	if len(calls) != 1 || calls[0].sessionKey != ownKey || calls[0].taskID != "subagent-1" {
		t.Fatalf("subagent feedback calls = %+v, want one call scoped to %q", calls, ownKey)
	}
}

func TestSubagentFeedback_UnknownTaskReturns404(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	body := jsonBody(SessionFeedbackRequest{Content: "hello?"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-9/feedback"), body)
	requireAgentControlError(t, status, data, http.StatusNotFound, "subagent_not_found")
}

func TestSubagentFeedback_Validation(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID
	seedSubagentTask(ts.loop, sessionKey, "subagent-1", "running")

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/not-a-task/feedback"), jsonBody(SessionFeedbackRequest{Content: "x"}))
	requireAgentControlError(t, status, data, http.StatusBadRequest, "subagent_id_invalid")

	status, data = doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-1/feedback"), "{")
	requireAgentControlError(t, status, data, http.StatusBadRequest, "body_invalid")

	status, data = doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-1/feedback"), jsonBody(SessionFeedbackRequest{Content: "\t"}))
	requireAgentControlError(t, status, data, http.StatusBadRequest, "content_missing")

	if calls := ts.loop.subagentFeedbackCalls(); len(calls) != 0 {
		t.Fatalf("subagent feedback calls = %d, want 0", len(calls))
	}
}

func TestSubagentFeedback_RequiresAuth(t *testing.T) {
	ts := newNativeTestServer(t)

	body := jsonBody(SessionFeedbackRequest{Content: "hi"})
	status, data := doAgentControlRequest(t, ts, "", http.MethodPost, sessionPath("native:other", "/subagents/subagent-1/feedback"), body)
	requireAgentControlError(t, status, data, http.StatusUnauthorized, "auth_missing")
}

func TestSubagentFeedback_CarriesToAnySubagent(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:other-client-id"
	seedSubagentTask(ts.loop, sessionKey, "subagent-1", "running")

	body := jsonBody(SessionFeedbackRequest{Content: "hi"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-1/feedback"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var payload FeedbackResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if payload.Delivery != "queued" {
		t.Fatalf("delivery = %q, want %q", payload.Delivery, "queued")
	}

	calls := ts.loop.subagentFeedbackCalls()
	if len(calls) != 1 || calls[0].sessionKey != sessionKey {
		t.Fatalf("subagent feedback calls = %+v, want one call for %q", calls, sessionKey)
	}
}

func TestSubagentFeedback_UnexpectedErrorReturns500(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID
	seedSubagentTask(ts.loop, sessionKey, "subagent-1", "running")
	ts.channel.agentLoop = &agentControlErrorLoop{
		nativeTestAgentLoop: ts.loop,
		subagentFeedbackErr: errors.New("queue exploded"),
	}

	body := jsonBody(SessionFeedbackRequest{Content: "hi"})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-1/feedback"), body)
	requireAgentControlError(t, status, data, http.StatusInternalServerError, "feedback_failed")
}

func TestSubagentFeedback_CliLocalAllowedOnAnySession(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "cli:default"
	seedSubagentTask(ts.loop, sessionKey, "subagent-7", "running")
	token := registerLocalCLIToken(t, ts)

	body := jsonBody(SessionFeedbackRequest{Content: "carry on"})
	status, data := doAgentControlRequest(t, ts, token, http.MethodPost, sessionPath(sessionKey, "/subagents/subagent-7/feedback"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	calls := ts.loop.subagentFeedbackCalls()
	if len(calls) != 1 || calls[0].sessionKey != sessionKey || calls[0].taskID != "subagent-7" {
		t.Fatalf("subagent feedback calls = %+v, want one call for %q / %q", calls, sessionKey, "subagent-7")
	}
}

func TestSessionStop_EmitsCancelAckToSubscribers(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID

	subscriber := &WSClient{
		ID:         "stop-subscriber",
		SessionKey: "other-session",
		ClientInfo: &ClientInfo{ClientID: "stop-subscriber"},
		Subscriptions: map[string]bool{
			sessionKey: true,
		},
		SendChan: make(chan []byte, 16),
		done:     make(chan struct{}),
	}

	ts.channel.mu.Lock()
	ts.channel.wsClients[subscriber.ID] = subscriber
	ts.channel.mu.Unlock()
	defer func() {
		ts.channel.mu.Lock()
		delete(ts.channel.wsClients, subscriber.ID)
		ts.channel.mu.Unlock()
	}()

	body := jsonBody(SessionStopRequest{Scope: CancelScopeTurn})
	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/stop"), body)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var frame WSMessage
	select {
	case raw := <-subscriber.SendChan:
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatalf("Unmarshal(frame) error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("no cancel.ack frame sent to the subscribed client")
	}

	if frame.Event != "cancel.ack" {
		t.Fatalf("event = %q, want %q", frame.Event, "cancel.ack")
	}

	var ack struct {
		Status     string `json:"status"`
		SessionKey string `json:"session_key"`
		Scope      string `json:"scope"`
	}
	decodeWSData(t, frame.Data, &ack)
	if ack.Scope != CancelScopeTurn {
		t.Errorf("scope = %q, want %q", ack.Scope, CancelScopeTurn)
	}
	if ack.SessionKey != sessionKey {
		t.Errorf("session_key = %q, want %q", ack.SessionKey, sessionKey)
	}
	if ack.Status != "cancelled" {
		t.Errorf("status = %q, want %q", ack.Status, "cancelled")
	}
}
