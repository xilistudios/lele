package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/notices"
	"github.com/xilistudios/lele/pkg/providers"
	"github.com/xilistudios/lele/pkg/session"
	"github.com/xilistudios/lele/pkg/store"
	"github.com/xilistudios/lele/pkg/tools"
)

type btwRecordedRequest struct {
	messages []providers.Message
	tools    []providers.ToolDefinition
	model    string
	options  map[string]interface{}
}

func (r btwRecordedRequest) systemContent() string {
	for _, msg := range r.messages {
		if msg.Role == "system" {
			return msg.Content
		}
	}
	return ""
}

func (r btwRecordedRequest) userContent() string {
	for _, msg := range r.messages {
		if msg.Role == "user" {
			return msg.Content
		}
	}
	return ""
}

type btwRecordingProvider struct {
	mu       sync.Mutex
	requests []btwRecordedRequest
	response string
	err      error

	blockFirst  chan struct{}
	entered     chan struct{}
	enteredOnce sync.Once
}

func newBtwRecordingProvider(response string) *btwRecordingProvider {
	return &btwRecordingProvider{response: response, entered: make(chan struct{})}
}

func (p *btwRecordingProvider) Chat(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, options map[string]interface{}) (*providers.LLMResponse, error) {
	copied := make(map[string]interface{}, len(options))
	for k, v := range options {
		copied[k] = v
	}

	p.mu.Lock()
	p.requests = append(p.requests, btwRecordedRequest{
		messages: append([]providers.Message(nil), messages...),
		tools:    append([]providers.ToolDefinition(nil), tools...),
		model:    model,
		options:  copied,
	})
	call := len(p.requests)
	p.mu.Unlock()

	if call == 1 {
		p.enteredOnce.Do(func() { close(p.entered) })
		if p.blockFirst != nil {
			select {
			case <-p.blockFirst:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}

	p.mu.Lock()
	response := p.response
	err := p.err
	p.mu.Unlock()

	if err != nil {
		return nil, err
	}
	if response == "" {
		return &providers.LLMResponse{}, nil
	}
	return &providers.LLMResponse{Content: response, ToolCalls: []providers.ToolCall{}}, nil
}

func (p *btwRecordingProvider) GetDefaultModel() string { return "btw-recording-model" }

func (p *btwRecordingProvider) requestCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

func (p *btwRecordingProvider) request(i int) btwRecordedRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	if i < 0 || i >= len(p.requests) {
		return btwRecordedRequest{}
	}
	return p.requests[i]
}

func seedBtwSessionHistory(t *testing.T, agent *AgentInstance, sessionKey string) {
	t.Helper()

	agent.Sessions.AddMessage(sessionKey, "user", "please fix the parser")
	agent.Sessions.AddFullMessage(sessionKey, providers.Message{
		Role:    "assistant",
		Content: "looking at the parser",
		ToolCalls: []providers.ToolCall{{
			ID:       "call-btw-1",
			Type:     "function",
			Name:     "exec",
			Function: &providers.FunctionCall{Name: "exec", Arguments: `{"command":"grep -n parser parser.go"}`},
		}},
	})
	agent.Sessions.AddFullMessage(sessionKey, providers.Message{
		Role:       "tool",
		ToolCallID: "call-btw-1",
		Content:    "parser.go:12: func Parse()",
	})
	agent.Sessions.AddMessage(sessionKey, "assistant", "the parser fails on empty input")
}

func TestAskAboutSession_AnswersWithTranscriptStatusAndNoTools(t *testing.T) {
	provider := newBtwRecordingProvider("the session is fixing the parser")
	al, _ := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	const sessionKey = "session-btw-transcript"

	seedBtwSessionHistory(t, agent, sessionKey)

	answer, err := al.AskAboutSession(context.Background(), sessionKey, "  what is the session working on?  ")
	if err != nil {
		t.Fatalf("AskAboutSession returned error: %v", err)
	}
	if answer != "the session is fixing the parser" {
		t.Fatalf("answer = %q, want the provider content", answer)
	}

	if provider.requestCount() != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.requestCount())
	}
	request := provider.request(0)
	if len(request.tools) != 0 {
		t.Errorf("the observer request carries %d tool definitions, want none", len(request.tools))
	}
	if request.model != "test-model" {
		t.Errorf("model = %q, want %q", request.model, "test-model")
	}
	if got := request.systemContent(); !strings.Contains(got, "read-only observer") {
		t.Errorf("system prompt does not declare the observer role:\n%s", got)
	}

	user := request.userContent()
	for _, want := range []string{
		"what is the session working on?",
		"please fix the parser",
		"looking at the parser",
		"TOOL CALL: exec(",
		"parser.go:12: func Parse()",
		"the parser fails on empty input",
		"processing: false",
		"agent: " + agent.ID,
		"model: test-model",
		"tokens: input=0 output=0",
	} {
		if !strings.Contains(user, want) {
			t.Errorf("the observer request is missing %q:\n%s", want, user)
		}
	}
}

func TestAskAboutSession_UsesUnbilledIdleOptions(t *testing.T) {
	provider := newBtwRecordingProvider("observer answer")
	al, _ := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	const sessionKey = "session-btw-options"

	seedBtwSessionHistory(t, agent, sessionKey)
	al.setSessionAlias("session-btw-options-alias", sessionKey)

	inputBefore, outputBefore := agent.Sessions.GetTokenCounts(sessionKey)

	if _, err := al.AskAboutSession(context.Background(), "session-btw-options-alias", "how many tokens?"); err != nil {
		t.Fatalf("AskAboutSession returned error: %v", err)
	}

	request := provider.request(0)
	if got := request.options["max_tokens"]; got != 1024 {
		t.Errorf("max_tokens = %v, want %d", got, 1024)
	}
	if got := request.options["temperature"]; got != 0.3 {
		t.Errorf("temperature = %v, want %v", got, 0.3)
	}

	wire, _ := request.options[providers.OptWireSessionID].(string)
	if wire == "" {
		t.Fatalf("options carry no wire session id: %+v", request.options)
	}
	if wire == providers.WireSessionID(sessionKey) {
		t.Error("the ask reuses the main session wire id and would share its prompt cache bucket")
	}
	if !strings.Contains(request.userContent(), "how many tokens?") {
		t.Errorf("the aliased session key was not resolved:\n%s", request.userContent())
	}

	inputAfter, outputAfter := agent.Sessions.GetTokenCounts(sessionKey)
	if inputAfter != inputBefore || outputAfter != outputBefore {
		t.Errorf("token counts moved from (%d, %d) to (%d, %d); the ask must stay unbilled",
			inputBefore, outputBefore, inputAfter, outputAfter)
	}
}

func TestAskAboutSession_DoesNotMutateSessionHistory(t *testing.T) {
	provider := newBtwRecordingProvider("observer answer")
	al, _ := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	const sessionKey = "session-btw-readonly"

	dbPath := filepath.Join(t.TempDir(), "btw-readonly.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open(%q): %v", dbPath, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	agent.Sessions.SetSessionRepo(db.Sessions())

	seedBtwSessionHistory(t, agent, sessionKey)
	if err := agent.Sessions.Save(sessionKey); err != nil {
		t.Fatalf("Save(%q): %v", sessionKey, err)
	}

	observer, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open(%q) observer: %v", dbPath, err)
	}
	t.Cleanup(func() { _ = observer.Close() })
	commitBaseline := btwStoreDataVersion(t, observer)

	historyBefore := agent.Sessions.GetHistoryView(sessionKey)
	updatedBefore := agent.Sessions.GetUpdated(sessionKey)
	persistedBefore := reloadBtwHistory(t, dbPath, sessionKey)

	if _, err := al.AskAboutSession(context.Background(), sessionKey, "what happened so far?"); err != nil {
		t.Fatalf("AskAboutSession returned error: %v", err)
	}

	historyAfter := agent.Sessions.GetHistoryView(sessionKey)
	if len(historyAfter) != len(historyBefore) {
		t.Fatalf("history length changed from %d to %d", len(historyBefore), len(historyAfter))
	}
	if !reflect.DeepEqual(historyAfter, historyBefore) {
		t.Fatalf("the ask mutated the session history:\nbefore: %+v\nafter:  %+v", historyBefore, historyAfter)
	}
	if got := agent.Sessions.GetUpdated(sessionKey); !got.Equal(updatedBefore) {
		t.Errorf("session timestamp moved from %v to %v", updatedBefore, got)
	}
	if persisted := reloadBtwHistory(t, dbPath, sessionKey); !reflect.DeepEqual(persisted, persistedBefore) {
		t.Errorf("the persisted session changed:\nbefore: %+v\nafter:  %+v", persistedBefore, persisted)
	}
	if got := btwStoreDataVersion(t, observer); got != commitBaseline {
		t.Errorf("the ask committed a write to the session store (data_version %d → %d)", commitBaseline, got)
	}
}

func reloadBtwHistory(t *testing.T, dbPath, sessionKey string) []providers.Message {
	t.Helper()

	reloadedStore, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open(%q) on reload: %v", dbPath, err)
	}
	defer func() { _ = reloadedStore.Close() }()

	reloaded := session.NewSessionManager()
	reloaded.SetSessionRepo(reloadedStore.Sessions())
	return reloaded.GetHistoryView(sessionKey)
}

func btwStoreDataVersion(t *testing.T, s *store.Store) int64 {
	t.Helper()

	var version int64
	if err := s.DB().QueryRow("PRAGMA data_version").Scan(&version); err != nil {
		t.Fatalf("PRAGMA data_version: %v", err)
	}
	return version
}

func TestAskAboutSession_WorksWhileTurnIsProcessing(t *testing.T) {
	provider := newBtwRecordingProvider("observer answer")
	provider.blockFirst = make(chan struct{})
	al, msgBus := newDurableInboundTestLoop(t, provider)
	const sessionKey = "session-btw-midturn"

	agent := al.registry.GetDefaultAgent()
	seedBtwSessionHistory(t, agent, sessionKey)

	cancel := startResumeLoop(t, al)
	defer cancel()

	publishUserTurn(t, msgBus, sessionKey)
	select {
	case <-provider.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the initial turn never entered the provider")
	}
	if !al.isSessionProcessing(sessionKey) {
		t.Fatal("the session is not processing while the turn blocks in the provider")
	}

	type askOutcome struct {
		answer string
		err    error
	}
	outcome := make(chan askOutcome, 1)
	go func() {
		answer, err := al.AskAboutSession(context.Background(), sessionKey, "what is happening?")
		outcome <- askOutcome{answer: answer, err: err}
	}()

	select {
	case got := <-outcome:
		if got.err != nil {
			t.Fatalf("AskAboutSession returned error: %v", got.err)
		}
		if got.answer != "observer answer" {
			t.Fatalf("answer = %q, want the provider content", got.answer)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("AskAboutSession blocked while the turn was mid-flight")
	}

	if text := provider.request(1).userContent(); !strings.Contains(text, "processing: true") {
		t.Errorf("the live status does not report the running turn:\n%s", text)
	}

	assertNoInbound(t, msgBus, "btw ask mid-turn")

	observerCall := provider.requestCount() - 1
	close(provider.blockFirst)
	drainUntil(t, msgBus, 10*time.Second, "observer answer")

	btwAssertNoObserverTraffic(t, provider, observerCall, agent.Sessions.GetHistoryView(sessionKey), "what is happening?")
}

func btwAssertNoObserverTraffic(t *testing.T, provider *btwRecordingProvider, observerCall int, history []providers.Message, question string) {
	t.Helper()

	for call := 0; call < provider.requestCount(); call++ {
		btwAssertMessagesCarryNoObserverTraffic(t, fmt.Sprintf("provider request %d", call),
			provider.request(call).messages, question, call == observerCall)
	}
	btwAssertMessagesCarryNoObserverTraffic(t, "session history", history, question, false)
}

func btwAssertMessagesCarryNoObserverTraffic(t *testing.T, source string, messages []providers.Message, question string, allowQuestion bool) {
	t.Helper()

	noticeMarkers := []string{
		midTurnNoticePrefix,
		notices.SystemNotice(midTurnFeedbackSender, ""),
	}
	for _, msg := range messages {
		for _, marker := range noticeMarkers {
			if strings.Contains(msg.Content, marker) {
				t.Errorf("%s carries an injected mid-turn notice (%q):\n%s", source, marker, msg.Content)
			}
		}
		if !allowQuestion && strings.Contains(msg.Content, question) {
			t.Errorf("%s carries the observer question:\n%s", source, msg.Content)
		}
	}
}

func TestAskAboutSession_EmptyQuestionErrors(t *testing.T) {
	provider := newBtwRecordingProvider("observer answer")
	al, _ := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	const sessionKey = "session-btw-empty-question"

	seedBtwSessionHistory(t, agent, sessionKey)

	for _, question := range []string{"", "   ", "\n\t"} {
		answer, err := al.AskAboutSession(context.Background(), sessionKey, question)
		if err == nil {
			t.Errorf("AskAboutSession(%q) returned %q and no error", question, answer)
		}
	}
	if provider.requestCount() != 0 {
		t.Errorf("provider calls = %d, want 0 (no provider call for a rejected question)", provider.requestCount())
	}
}

func TestAskAboutSession_UnknownAndEmptySessionError(t *testing.T) {
	provider := newBtwRecordingProvider("observer answer")
	al, _ := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	const emptyKey = "session-btw-no-history"

	agent.Sessions.AddMessage("session-btw-other", "user", "unrelated")

	answer, err := al.AskAboutSession(context.Background(), emptyKey, "what happened?")
	if err == nil {
		t.Fatalf("AskAboutSession on a session without history returned %q and no error", answer)
	}
	if !strings.Contains(err.Error(), emptyKey) {
		t.Errorf("error = %q, want it to name the resolved session key %q", err.Error(), emptyKey)
	}
	if !strings.Contains(err.Error(), "not found or has no history") {
		t.Errorf("error = %q, want the documented not-found message", err.Error())
	}

	answer, err = al.AskAboutSession(context.Background(), "", "what happened?")
	if err == nil {
		t.Fatalf("AskAboutSession with an empty session key returned %q and no error", answer)
	}
	if !strings.Contains(err.Error(), "session") {
		t.Errorf("error = %q, want it to mention the session key", err.Error())
	}
	if provider.requestCount() != 0 {
		t.Errorf("provider calls = %d, want 0", provider.requestCount())
	}
}

func TestAskAboutSession_TruncatesLongMessages(t *testing.T) {
	provider := newBtwRecordingProvider("observer answer")
	al, _ := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	const sessionKey = "session-btw-truncation"

	assistantPrefix := strings.Repeat("a", btwAssistantChars)
	assistantContent := assistantPrefix + "ASSISTANT_TAIL_MARKER"
	toolPrefix := strings.Repeat("t", btwToolChars)
	toolContent := toolPrefix + "TOOL_TAIL_MARKER"
	userPrefix := strings.Repeat("u", btwUserChars)
	userContent := userPrefix + "USER_TAIL_MARKER"

	agent.Sessions.AddMessage(sessionKey, "user", userContent)
	agent.Sessions.AddMessage(sessionKey, "assistant", assistantContent)
	agent.Sessions.AddFullMessage(sessionKey, providers.Message{Role: "tool", ToolCallID: "call-btw-long", Content: toolContent})

	if _, err := al.AskAboutSession(context.Background(), sessionKey, "what did it say?"); err != nil {
		t.Fatalf("AskAboutSession returned error: %v", err)
	}

	request := provider.request(0).userContent()
	truncatedAssistant := assistantPrefix + "…"
	if len(truncatedAssistant) >= len(assistantContent) {
		t.Fatalf("the truncated assistant text (%d chars) is not shorter than the original (%d chars)",
			len(truncatedAssistant), len(assistantContent))
	}
	if !strings.Contains(request, "ASSISTANT: "+truncatedAssistant) {
		t.Errorf("the assistant line in the transcript is not truncated to %d chars", btwAssistantChars)
	}
	for _, want := range []string{assistantPrefix, toolPrefix, userPrefix} {
		if !strings.Contains(request, want) {
			t.Errorf("the truncated transcript lost the leading fragment of a long message")
		}
	}
	for _, unwanted := range []string{"ASSISTANT_TAIL_MARKER", "TOOL_TAIL_MARKER", "USER_TAIL_MARKER"} {
		if strings.Contains(request, unwanted) {
			t.Errorf("the observer request still carries %q", unwanted)
		}
	}
	if !strings.Contains(request, "…") {
		t.Error("the truncated transcript carries no ellipsis marker")
	}
}

func TestAskAboutSession_KeepsOnlyTheLastTranscriptWindow(t *testing.T) {
	provider := newBtwRecordingProvider("observer answer")
	al, _ := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	const sessionKey = "session-btw-window"

	agent.Sessions.AddMessage(sessionKey, "user", "OLDEST_TRANSCRIPT_MARKER")
	for i := 0; i < btwTranscriptMessageLimit; i++ {
		agent.Sessions.AddMessage(sessionKey, "user", "filler message")
	}
	agent.Sessions.AddMessage(sessionKey, "assistant", "NEWEST_TRANSCRIPT_MARKER")

	if _, err := al.AskAboutSession(context.Background(), sessionKey, "what is the latest?"); err != nil {
		t.Fatalf("AskAboutSession returned error: %v", err)
	}

	request := provider.request(0).userContent()
	if strings.Contains(request, "OLDEST_TRANSCRIPT_MARKER") {
		t.Error("the transcript is not bounded to the last messages")
	}
	if !strings.Contains(request, "NEWEST_TRANSCRIPT_MARKER") {
		t.Error("the transcript lost the newest message")
	}
}

func TestAskAboutSession_PublishesBtwAnswerEvent(t *testing.T) {
	provider := newBtwRecordingProvider("the parser is broken on empty input")
	al, msgBus := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	const sessionKey = "session-btw-event"

	seedBtwSessionHistory(t, agent, sessionKey)

	if _, err := al.AskAboutSession(context.Background(), sessionKey, "  what broke?  "); err != nil {
		t.Fatalf("AskAboutSession returned error: %v", err)
	}

	ev := waitForOutboundEvent(t, msgBus, btwAnswerEvent, 5*time.Second)
	if ev.Channel != btwChannel {
		t.Errorf("event channel = %q, want %q", ev.Channel, btwChannel)
	}
	if ev.ChatID != sessionKey {
		t.Errorf("event chat id = %q, want %q", ev.ChatID, sessionKey)
	}
	if ev.Content != "the parser is broken on empty input" {
		t.Errorf("event content = %q, want the answer", ev.Content)
	}
	if got := ev.Metadata["session_key"]; got != sessionKey {
		t.Errorf("event metadata[session_key] = %q, want %q", got, sessionKey)
	}
	if got := ev.Metadata["question"]; got != "what broke?" {
		t.Errorf("event metadata[question] = %q, want %q", got, "what broke?")
	}
}

func TestAskAboutSession_ProviderErrorReturnsError(t *testing.T) {
	provider := newBtwRecordingProvider("")
	provider.err = errors.New("provider exploded")
	al, msgBus := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	const sessionKey = "session-btw-error"

	seedBtwSessionHistory(t, agent, sessionKey)

	answer, err := al.AskAboutSession(context.Background(), sessionKey, "what is happening?")
	if err == nil {
		t.Fatalf("AskAboutSession returned %q and no error", answer)
	}
	if answer != "" {
		t.Errorf("answer = %q, want it empty when the provider fails", answer)
	}
	if !errors.Is(err, provider.err) {
		t.Errorf("error = %v, want it to wrap the provider error", err)
	}
	assertNoOutbound(t, msgBus, 200*time.Millisecond)
}

func TestAskAboutSession_EmptyProviderResponseErrors(t *testing.T) {
	provider := newBtwRecordingProvider("")
	al, _ := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	const sessionKey = "session-btw-empty-answer"

	seedBtwSessionHistory(t, agent, sessionKey)

	answer, err := al.AskAboutSession(context.Background(), sessionKey, "what is happening?")
	if err == nil {
		t.Fatalf("AskAboutSession returned %q and no error", answer)
	}
	if !strings.Contains(err.Error(), "empty") {
		t.Errorf("error = %q, want it to report the empty answer", err.Error())
	}
}

func TestAskAboutSession_ReportsActiveSubagents(t *testing.T) {
	provider := newBtwRecordingProvider("observer answer")
	al, _ := newDurableInboundTestLoop(t, provider)
	agent := al.registry.GetDefaultAgent()
	const sessionKey = "session-btw-subagents"

	seedBtwSessionHistory(t, agent, sessionKey)
	addSubagentTaskWithStatusForTest(t, al, "subagent-42", sessionKey, tools.SubagentStatusRunning, nil)
	addSubagentTaskWithStatusForTest(t, al, "subagent-43", sessionKey, tools.SubagentStatusCompleted, nil)

	if _, err := al.AskAboutSession(context.Background(), sessionKey, "any subagents?"); err != nil {
		t.Fatalf("AskAboutSession returned error: %v", err)
	}

	request := provider.request(0).userContent()
	if !strings.Contains(request, "subagent-42 ["+tools.SubagentStatusRunning+"] label subagent-42") {
		t.Errorf("the live status does not report the running subagent:\n%s", request)
	}
	if strings.Contains(request, "subagent-43") {
		t.Errorf("the live status reports the completed subagent:\n%s", request)
	}
}

type btwAPIRequest struct {
	model    string
	tools    []json.RawMessage
	messages []providers.Message
}

func (r btwAPIRequest) text() string {
	var parts []string
	for _, msg := range r.messages {
		parts = append(parts, msg.Content)
	}
	return strings.Join(parts, "\n")
}

type btwAPIObserver struct {
	answer string

	mu       sync.Mutex
	requests []btwAPIRequest

	server *httptest.Server
}

func newBtwAPIObserver(t *testing.T, answer string) *btwAPIObserver {
	t.Helper()

	observer := &btwAPIObserver{answer: answer}
	observer.server = httptest.NewServer(http.HandlerFunc(observer.serve))
	t.Cleanup(observer.server.Close)
	return observer
}

func (o *btwAPIObserver) serve(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var payload struct {
		Model    string              `json:"model"`
		Stream   bool                `json:"stream"`
		Messages []providers.Message `json:"messages"`
		Tools    []json.RawMessage   `json:"tools"`
	}
	_ = json.Unmarshal(raw, &payload)

	o.mu.Lock()
	o.requests = append(o.requests, btwAPIRequest{model: payload.Model, tools: payload.Tools, messages: payload.Messages})
	o.mu.Unlock()

	if payload.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": o.answer},
				"finish_reason": "stop",
			}},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":     "chatcmpl-btw-observer",
		"object": "chat.completion",
		"choices": []map[string]any{{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": o.answer},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
	})
}

func (o *btwAPIObserver) requestCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.requests)
}

func (o *btwAPIObserver) request(i int) btwAPIRequest {
	o.mu.Lock()
	defer o.mu.Unlock()
	if i < 0 || i >= len(o.requests) {
		return btwAPIRequest{}
	}
	return o.requests[i]
}

func btwConfigureAPIDefaultProvider(al *AgentLoop, baseURL string) {
	cfg := al.cfg()
	registerNamedProvider(cfg, "openai", "openai", baseURL+"/v1")
	cfg.Agents.Defaults.Provider = "openai"
	cfg.Agents.Defaults.Model = "gpt-5-mini"
}

func btwInstallFakeCodex(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	marker := filepath.Join(dir, "codex-invoked")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> '" + marker + "'\nprintf '{\"type\":\"turn.completed\"}\\n'\n"
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatalf("writing the fake codex binary: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return marker
}

func btwAssertNoCodexSpawn(t *testing.T, marker string) {
	t.Helper()

	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the observer request spawned the codex CLI (%s exists)", marker)
	}
}

func btwAssertObserverUnavailable(t *testing.T, err error) {
	t.Helper()

	for _, want := range []string{"ask is not available", "API provider"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to mention %q", err.Error(), want)
		}
	}
}

func TestAskAboutSession_CodexCliSessionProviderFallsBackToAPIProvider(t *testing.T) {
	observerAPI := newBtwAPIObserver(t, "the api observer answer")
	codexMarker := btwInstallFakeCodex(t)

	sessionProvider := newBtwRecordingProvider("must never be called")
	al, _ := newDurableInboundTestLoop(t, sessionProvider)
	btwConfigureAPIDefaultProvider(al, observerAPI.server.URL)
	agent := al.registry.GetDefaultAgent()
	agent.Provider = providers.NewCodexCliProvider(al.cfg().WorkspacePath())
	const sessionKey = "session-btw-codex-fallback"

	seedBtwSessionHistory(t, agent, sessionKey)

	answer, err := al.AskAboutSession(context.Background(), sessionKey, "what is happening?")
	if err != nil {
		t.Fatalf("AskAboutSession returned error: %v", err)
	}
	if answer != "the api observer answer" {
		t.Fatalf("answer = %q, want the API provider content", answer)
	}

	btwAssertNoCodexSpawn(t, codexMarker)
	if sessionProvider.requestCount() != 0 {
		t.Errorf("the session provider received %d requests, want none", sessionProvider.requestCount())
	}
	if observerAPI.requestCount() != 1 {
		t.Fatalf("the API provider received %d requests, want 1", observerAPI.requestCount())
	}

	request := observerAPI.request(0)
	if request.model != "gpt-5-mini" {
		t.Errorf("model = %q, want the configured API default %q", request.model, "gpt-5-mini")
	}
	if len(request.tools) != 0 {
		t.Errorf("the observer request carries %d tool definitions, want none", len(request.tools))
	}
	if text := request.text(); !strings.Contains(text, "read-only observer") || !strings.Contains(text, "what is happening?") {
		t.Errorf("the API provider did not receive the observer request:\n%s", text)
	}
}

func TestAskAboutSession_CodexCliSessionProviderWithoutAPIProviderErrors(t *testing.T) {
	codexMarker := btwInstallFakeCodex(t)

	sessionProvider := newBtwRecordingProvider("must never be called")
	al, msgBus := newDurableInboundTestLoop(t, sessionProvider)
	agent := al.registry.GetDefaultAgent()
	agent.Provider = providers.NewCodexCliProvider(al.cfg().WorkspacePath())
	const sessionKey = "session-btw-codex-no-api"

	seedBtwSessionHistory(t, agent, sessionKey)

	answer, err := al.AskAboutSession(context.Background(), sessionKey, "what is happening?")
	if err == nil {
		t.Fatalf("AskAboutSession returned %q and no error", answer)
	}
	btwAssertObserverUnavailable(t, err)

	btwAssertNoCodexSpawn(t, codexMarker)
	if sessionProvider.requestCount() != 0 {
		t.Errorf("the session provider received %d requests, want none", sessionProvider.requestCount())
	}
	assertNoOutbound(t, msgBus, 200*time.Millisecond)
}

func TestAskAboutSession_CodexCliDefaultProviderRejectsObserver(t *testing.T) {
	codexMarker := btwInstallFakeCodex(t)

	sessionProvider := newBtwRecordingProvider("must never be called")
	al, _ := newDurableInboundTestLoop(t, sessionProvider)
	cfg := al.cfg()
	cfg.Agents.Defaults.Provider = "codex-cli"
	cfg.Agents.Defaults.Model = "codex-cli:gpt-5-codex"
	agent := al.registry.GetDefaultAgent()
	agent.Provider = providers.NewCodexCliProvider(cfg.WorkspacePath())
	const sessionKey = "session-btw-codex-default"

	seedBtwSessionHistory(t, agent, sessionKey)

	answer, err := al.AskAboutSession(context.Background(), sessionKey, "what is happening?")
	if err == nil {
		t.Fatalf("AskAboutSession returned %q and no error", answer)
	}
	btwAssertObserverUnavailable(t, err)

	btwAssertNoCodexSpawn(t, codexMarker)
	if sessionProvider.requestCount() != 0 {
		t.Errorf("the session provider received %d requests, want none", sessionProvider.requestCount())
	}
}

func TestAskAboutSession_CompactionModelCLIProviderFallsBackToAPIProvider(t *testing.T) {
	observerAPI := newBtwAPIObserver(t, "the api observer answer")
	codexMarker := btwInstallFakeCodex(t)

	sessionProvider := newBtwRecordingProvider("must never be called")
	al, _ := newDurableInboundTestLoop(t, sessionProvider)
	btwConfigureAPIDefaultProvider(al, observerAPI.server.URL)
	al.cfg().Session.CompactionModel = "codex-cli:gpt-5-codex"
	agent := al.registry.GetDefaultAgent()
	const sessionKey = "session-btw-compaction-codex"

	seedBtwSessionHistory(t, agent, sessionKey)

	answer, err := al.AskAboutSession(context.Background(), sessionKey, "what is happening?")
	if err != nil {
		t.Fatalf("AskAboutSession returned error: %v", err)
	}
	if answer != "the api observer answer" {
		t.Fatalf("answer = %q, want the API provider content", answer)
	}

	btwAssertNoCodexSpawn(t, codexMarker)
	if sessionProvider.requestCount() != 0 {
		t.Errorf("the session provider received %d requests, want none", sessionProvider.requestCount())
	}
	if observerAPI.requestCount() != 1 {
		t.Fatalf("the API provider received %d requests, want 1", observerAPI.requestCount())
	}
}

func TestAskAboutSession_UnknownProviderModelErrorsWithoutCallingSessionProvider(t *testing.T) {
	sessionProvider := newBtwRecordingProvider("must never be called")
	al, msgBus := newDurableInboundTestLoop(t, sessionProvider)
	al.cfg().Session.CompactionModel = "ghost:ghost-model"
	agent := al.registry.GetDefaultAgent()
	const sessionKey = "session-btw-unknown-provider"

	seedBtwSessionHistory(t, agent, sessionKey)

	answer, err := al.AskAboutSession(context.Background(), sessionKey, "what is happening?")
	if err == nil {
		t.Fatalf("AskAboutSession returned %q and no error", answer)
	}
	if !strings.Contains(err.Error(), "btw provider for model ghost:ghost-model") {
		t.Errorf("error = %q, want it to name the model whose provider could not be built", err.Error())
	}
	if sessionProvider.requestCount() != 0 {
		t.Errorf("the session provider received %d requests, want none", sessionProvider.requestCount())
	}
	assertNoOutbound(t, msgBus, 200*time.Millisecond)
}

func TestBtwRecordingProvider_ChatStopsOnContextCancel(t *testing.T) {
	provider := newBtwRecordingProvider("observer answer")
	provider.blockFirst = make(chan struct{})

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := provider.Chat(ctx, nil, nil, "model", nil)
		result <- err
	}()

	select {
	case <-provider.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the provider never entered Chat")
	}
	cancel()

	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Chat error = %v, want the context cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Chat kept blocking after its context was cancelled")
	}
}
