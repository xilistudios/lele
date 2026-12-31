package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/channels"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/providers"
	"github.com/xilistudios/lele/pkg/session"
	"github.com/xilistudios/lele/pkg/tools"
)

func instantRetryWait(time.Duration) <-chan time.Time {
	ch := make(chan time.Time)
	close(ch)
	return ch
}

type llmRunnerMockToolRegistry struct {
	tools          map[string]tools.Tool
	executeFunc    func(ctx context.Context, name string, args map[string]interface{}, channel, chatID string, asyncCallback tools.AsyncCallback) *tools.ToolResult
	providerDefs   []providers.ToolDefinition
	contextualTool tools.ContextualTool
}

func newLLMRunnerMockToolRegistry() *llmRunnerMockToolRegistry {
	return &llmRunnerMockToolRegistry{
		tools:        make(map[string]tools.Tool),
		providerDefs: make([]providers.ToolDefinition, 0),
	}
}

func (m *llmRunnerMockToolRegistry) Register(tool tools.Tool) {
	m.tools[tool.Name()] = tool
}

func (m *llmRunnerMockToolRegistry) Get(name string) (tools.Tool, bool) {
	tool, ok := m.tools[name]
	return tool, ok
}

func (m *llmRunnerMockToolRegistry) ExecuteWithContext(ctx context.Context, name string, args map[string]interface{}, channel, chatID string, asyncCallback tools.AsyncCallback) *tools.ToolResult {
	if m.executeFunc != nil {
		return m.executeFunc(ctx, name, args, channel, chatID, asyncCallback)
	}
	return tools.SilentResult("mock result")
}

func (m *llmRunnerMockToolRegistry) ToProviderDefs() []providers.ToolDefinition {
	if m.providerDefs != nil {
		return m.providerDefs
	}
	return []providers.ToolDefinition{}
}

func (m *llmRunnerMockToolRegistry) List() []string {
	names := make([]string, 0, len(m.tools))
	for name := range m.tools {
		names = append(names, name)
	}
	return names
}

type llmRunnerMockSessionStore struct {
	history      map[string][]providers.Message
	summary      map[string]string
	verboseLevel map[string]string
	mu           sync.RWMutex
}

func newLLMRunnerMockSessionStore() *llmRunnerMockSessionStore {
	return &llmRunnerMockSessionStore{
		history:      make(map[string][]providers.Message),
		summary:      make(map[string]string),
		verboseLevel: make(map[string]string),
	}
}

func (m *llmRunnerMockSessionStore) GetHistory(key string) []providers.Message {
	m.mu.RLock()
	defer m.mu.RUnlock()
	history, ok := m.history[key]
	if !ok {
		return []providers.Message{}
	}
	result := make([]providers.Message, len(history))
	copy(result, history)
	return result
}

func (m *llmRunnerMockSessionStore) SetHistory(key string, history []providers.Message) {
	m.mu.Lock()
	defer m.mu.Unlock()
	msgs := make([]providers.Message, len(history))
	copy(msgs, history)
	m.history[key] = msgs
}

func (m *llmRunnerMockSessionStore) AddMessage(key, role, content string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.history[key] = append(m.history[key], providers.Message{Role: role, Content: content})
}

func (m *llmRunnerMockSessionStore) AddFullMessage(key string, msg providers.Message) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.history[key] = append(m.history[key], msg)
}

func (m *llmRunnerMockSessionStore) GetSummary(key string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.summary[key]
}

func (m *llmRunnerMockSessionStore) SetSummary(key, summary string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.summary[key] = summary
}

func (m *llmRunnerMockSessionStore) TruncateHistory(key string, keepLast int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	history := m.history[key]
	if keepLast <= 0 {
		m.history[key] = []providers.Message{}
		return
	}
	if len(history) <= keepLast {
		return
	}
	m.history[key] = history[len(history)-keepLast:]
}

func (m *llmRunnerMockSessionStore) Save(key string) error {
	return nil
}

func (m *llmRunnerMockSessionStore) GetVerboseLevel(key string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	level, ok := m.verboseLevel[key]
	if !ok {
		return "off"
	}
	return level
}

func (m *llmRunnerMockSessionStore) SetVerboseLevel(key, level string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.verboseLevel[key] = level
	return nil
}

type llmRunnerMockContextBuilder struct {
	messages []providers.Message
}

func (m *llmRunnerMockContextBuilder) BuildMessages(history []providers.Message, summary, userMessage string, attachments []bus.FileAttachment, channel, chatID, sessionKey string, mode string) []providers.Message {
	if m.messages != nil {
		return m.messages
	}
	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
	}
	messages = append(messages, history...)
	if userMessage != "" {
		messages = append(messages, providers.Message{Role: "user", Content: userMessage})
	}
	return messages
}

func (m *llmRunnerMockContextBuilder) GetInitialContext() string {
	return "mock context"
}

func (m *llmRunnerMockContextBuilder) SetToolsRegistry(registry *tools.ToolRegistry) {}

func (m *llmRunnerMockContextBuilder) GetSkillsInfo() map[string]interface{} {
	return map[string]interface{}{}
}

func (m *llmRunnerMockContextBuilder) ResetMemoryContext() {}

type llmRunnerMockLLMProvider struct {
	response     *providers.LLMResponse
	err          error
	callCount    int
	callHistory  []providers.Message
	onChatCalled func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error)
}

func (m *llmRunnerMockLLMProvider) Chat(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
	m.callCount++
	if m.callHistory != nil {
		m.callHistory = append(m.callHistory, messages...)
	}
	if m.onChatCalled != nil {
		return m.onChatCalled(ctx, messages, tools, model, opts)
	}
	if m.err != nil {
		return nil, m.err
	}
	if m.response != nil {
		return m.response, nil
	}
	return &providers.LLMResponse{
		Content:   "Mock response",
		ToolCalls: []providers.ToolCall{},
	}, nil
}

func (m *llmRunnerMockLLMProvider) GetDefaultModel() string {
	return "mock-model"
}

type llmRunnerMockFallbackChain struct {
	executeFunc func(ctx context.Context, candidates []providers.FallbackCandidate, run func(ctx context.Context, provider, model string) (*providers.LLMResponse, error)) (*providers.FallbackResult, error)
}

func (m *llmRunnerMockFallbackChain) Execute(ctx context.Context, candidates []providers.FallbackCandidate, run func(ctx context.Context, provider, model string) (*providers.LLMResponse, error)) (*providers.FallbackResult, error) {
	if m.executeFunc != nil {
		return m.executeFunc(ctx, candidates, run)
	}
	return &providers.FallbackResult{
		Response: &providers.LLMResponse{Content: "Mock fallback response", ToolCalls: []providers.ToolCall{}},
		Provider: "mock",
		Model:    "mock-model",
	}, nil
}

type llmRunnerMockEventBus struct {
	publishedOutbound []bus.OutboundMessage
	publishedInbound  []bus.InboundMessage
	mu                sync.RWMutex
}

func newLLMRunnerMockEventBus() *llmRunnerMockEventBus {
	return &llmRunnerMockEventBus{
		publishedOutbound: make([]bus.OutboundMessage, 0),
		publishedInbound:  make([]bus.InboundMessage, 0),
	}
}

func (m *llmRunnerMockEventBus) PublishOutbound(msg bus.OutboundMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishedOutbound = append(m.publishedOutbound, msg)
}

func (m *llmRunnerMockEventBus) PublishInbound(msg bus.InboundMessage) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishedInbound = append(m.publishedInbound, msg)
	return true
}

func (m *llmRunnerMockEventBus) GetPublishedOutbound() []bus.OutboundMessage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]bus.OutboundMessage, len(m.publishedOutbound))
	copy(result, m.publishedOutbound)
	return result
}

func (m *llmRunnerMockEventBus) ClearPublished() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishedOutbound = m.publishedOutbound[:0]
	m.publishedInbound = m.publishedInbound[:0]
}

type llmRunnerMockToolCoordinator struct {
	updateToolContextsCalled bool
	lastAgent                *AgentInstance
	lastChannel              string
	lastChatID               string
}

func (m *llmRunnerMockToolCoordinator) updateToolContexts(agent *AgentInstance, channel, chatID, sessionKey string) {
	m.updateToolContextsCalled = true
	m.lastAgent = agent
	m.lastChannel = channel
	m.lastChatID = chatID
}

func (m *llmRunnerMockToolCoordinator) stopAllSubagents() int { return 0 }

func (m *llmRunnerMockToolCoordinator) stopSessionSubagents(sessionKey string) int { return 0 }
func (m *llmRunnerMockToolCoordinator) cancelSessionTree(sessionKey string) (int, int, int) {
	return 0, 0, 0
}

func (m *llmRunnerMockToolCoordinator) cancelRemovedSubagents(liveAgentIDs []string) int {
	return 0
}

func (m *llmRunnerMockToolCoordinator) syncMCPTools() {}

func (m *llmRunnerMockToolCoordinator) closeMCPManagers() error { return nil }

func (m *llmRunnerMockToolCoordinator) cancelSession(sessionKey string) int { return 0 }

func (m *llmRunnerMockToolCoordinator) listRunningSubagentTasks() []*tools.SubagentTask { return nil }
func (m *llmRunnerMockToolCoordinator) snapshotRunningSubagents(string) []*tools.SubagentTask {
	return nil
}

func (m *llmRunnerMockToolCoordinator) getSubagentTask(taskID string) (*tools.SubagentTask, bool) {
	return nil, false
}

func (m *llmRunnerMockToolCoordinator) subagentTaskInSession(sessionKey, taskID string) (*tools.SubagentTask, bool) {
	return nil, false
}

func (m *llmRunnerMockToolCoordinator) stopSubagentTask(taskID string) bool { return false }

func (m *llmRunnerMockToolCoordinator) stopSubagentTaskInSession(sessionKey, taskID string) bool {
	return false
}

func (m *llmRunnerMockToolCoordinator) queueSubagentFeedbackInSession(sessionKey, taskID, content string) (string, error) {
	return "", fmt.Errorf("subagent task not found: %s", taskID)
}

func (m *llmRunnerMockToolCoordinator) continueSubagentTask(ctx context.Context, sessionKey, taskID, guidance string) (string, error) {
	return "", nil
}

func (m *llmRunnerMockToolCoordinator) continueSubagentTaskInSession(ctx context.Context, sessionKey, taskID, guidance string) (string, error) {
	return "", nil
}

func (m *llmRunnerMockToolCoordinator) GetStartupInfo() map[string]interface{} {
	return map[string]interface{}{}
}

type llmRunnerMockSessionManager struct {
	summarizeCalled bool
	summarizeStats  *SummarizeStats
}

func (m *llmRunnerMockSessionManager) maybeSummarize(agent *AgentInstance, sessionKey, channel, chatID string) *SummarizeStats {
	return nil
}

func (m *llmRunnerMockSessionManager) summarizeSession(agent *AgentInstance, sessionKey string) *SummarizeStats {
	m.summarizeCalled = true
	return m.summarizeStats
}

type llmRunnerMockApprovalManager struct {
	approvalResult  bool
	approvalError   error
	createdApproval *channels.PendingApproval
}

func (m *llmRunnerMockApprovalManager) CreateApproval(sessionKey, command, reason string, chatID int64) *channels.PendingApproval {
	if m.createdApproval != nil {
		return m.createdApproval
	}
	return &channels.PendingApproval{
		ID:      "test-approval-id",
		Command: command,
		Reason:  reason,
		ChatID:  chatID,
	}
}

func (m *llmRunnerMockApprovalManager) BuildApprovalKeyboard(approvalID string) interface{} {
	return nil
}

func (m *llmRunnerMockApprovalManager) GetTimeout() time.Duration {
	return 5 * time.Minute
}

func (m *llmRunnerMockApprovalManager) HandleApproval(approvalID string, approved bool) (*channels.PendingApproval, error) {
	return nil, nil
}

func (m *llmRunnerMockApprovalManager) GetApproval(approvalID string) *channels.PendingApproval {
	return nil
}

func (m *llmRunnerMockApprovalManager) SetTimeout(timeout time.Duration) {}

type llmRunnerMockExecTool struct {
	approvalRequired bool
}

func (m *llmRunnerMockExecTool) Name() string { return "exec" }

func (m *llmRunnerMockExecTool) Description() string { return "Execute shell commands" }

func (m *llmRunnerMockExecTool) Parameters() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"command": map[string]interface{}{"type": "string"},
		},
	}
}

func (m *llmRunnerMockExecTool) Execute(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
	cmd, _ := args["command"].(string)
	if m.approvalRequired && !tools.BypassGuardFor(ctx, cmd) {
		return &tools.ToolResult{
			ForLLM:  "",
			IsError: false,
			ApprovalRequired: &tools.ApprovalInfo{
				Command: cmd,
				Reason:  "Potentially dangerous command",
			},
		}
	}
	return tools.SilentResult("Command executed")
}

type llmRunnerMockContextualTool struct {
	name             string
	channel          string
	chatID           string
	setContextCalled bool
}

func (m *llmRunnerMockContextualTool) Name() string { return m.name }

func (m *llmRunnerMockContextualTool) Description() string { return "Mock contextual tool" }

func (m *llmRunnerMockContextualTool) Parameters() map[string]interface{} {
	return map[string]interface{}{
		"type":       "object",
		"properties": map[string]interface{}{},
	}
}

func (m *llmRunnerMockContextualTool) Execute(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
	return tools.SilentResult("executed")
}

func (m *llmRunnerMockContextualTool) SetContext(channel, chatID string) {
	m.channel = channel
	m.chatID = chatID
	m.setContextCalled = true
}

type llmRunnerMockCustomTool struct {
	name        string
	executeFunc func(ctx context.Context, args map[string]interface{}) *tools.ToolResult
}

func (m *llmRunnerMockCustomTool) Name() string {
	return m.name
}

func (m *llmRunnerMockCustomTool) Description() string {
	return "Mock tool: " + m.name
}

func (m *llmRunnerMockCustomTool) Parameters() map[string]interface{} {
	return map[string]interface{}{
		"type":       "object",
		"properties": map[string]interface{}{},
	}
}

func (m *llmRunnerMockCustomTool) Execute(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
	if m.executeFunc != nil {
		return m.executeFunc(ctx, args)
	}
	return tools.SilentResult("mock result")
}

func createLLMRunnerTestAgentLoop(t *testing.T) (*AgentLoop, string) {
	tmpDir, err := os.MkdirTemp("", "llm-runner-test-*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	t.Setenv("LELE_CONFIG_DIR", tmpDir)

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Workspace:         tmpDir,
				Model:             "test-model",
				MaxTokens:         4096,
				MaxToolIterations: 10,
				Provider:          "test-provider",
			},
		},
		Groups: config.GroupsConfig{Enabled: true},
	}

	msgBus := bus.NewMessageBus()
	al := NewAgentLoop(cfg, msgBus)

	return al, tmpDir
}

func createLLMRunnerTestAgentInstance(t *testing.T, tmpDir string) *AgentInstance {
	sessionsDir := tmpDir + "/sessions"
	os.MkdirAll(sessionsDir, 0755)

	provider := &llmRunnerMockLLMProvider{}
	toolRegistry := tools.NewToolRegistry()

	contextBuilder := NewContextBuilder(tmpDir)
	contextBuilder.SetToolsRegistry(toolRegistry)

	return &AgentInstance{
		ID:             "test-agent",
		Name:           "Test Agent",
		Model:          "test-model",
		Workspace:      tmpDir,
		MaxIterations:  10,
		MaxTokens:      4096,
		Temperature:    0.7,
		ContextWindow:  128000,
		Provider:       provider,
		Sessions:       session.NewSessionManager(),
		ContextBuilder: contextBuilder,
		Tools:          toolRegistry,
		Candidates:     []providers.FallbackCandidate{},
	}
}

func TestNewLLMRunner(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)

	if runner == nil {
		t.Fatal("Expected runner to be non-nil")
	}

	if runner.al != al {
		t.Error("Expected runner.al to be the same AgentLoop")
	}
}

func TestRunAgentLoop_BasicExecution(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content:   "Hello, world!",
			ToolCalls: []providers.ToolCall{},
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi there",
		DefaultResponse: "Default response",
		EnableSummary:   false,
		SendResponse:    false,
		NoHistory:       false,
	}

	ctx := context.Background()
	response, err := runner.runAgentLoop(ctx, agent, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if response != "Hello, world!" {
		t.Errorf("Expected 'Hello, world!', got: %s", response)
	}

	history := agent.Sessions.GetHistory(opts.SessionKey)
	if len(history) < 2 {
		t.Errorf("Expected at least 2 messages in history, got: %d", len(history))
	}
}

func TestRunAgentLoop_EmptyResponse(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content:   "",
			ToolCalls: []providers.ToolCall{},
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi there",
		DefaultResponse: "Default fallback response",
		EnableSummary:   false,
		SendResponse:    false,
		NoHistory:       false,
	}

	ctx := context.Background()
	response, err := runner.runAgentLoop(ctx, agent, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if response != "Default fallback response" {
		t.Errorf("Expected default response, got: %s", response)
	}
}

func TestRunAgentLoop_NoHistory(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.Sessions.AddMessage("test-session", "user", "Previous message")
	agent.Sessions.AddMessage("test-session", "assistant", "Previous response")

	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content:   "Response without history",
			ToolCalls: []providers.ToolCall{},
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "New message",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
		NoHistory:       true,
	}

	ctx := context.Background()
	_, err := runner.runAgentLoop(ctx, agent, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	history := agent.Sessions.GetHistory(opts.SessionKey)
	foundNewMessage := false
	for _, msg := range history {
		if strings.Contains(msg.Content, "New message") {
			foundNewMessage = true
			break
		}
	}
	if !foundNewMessage {
		t.Error("Expected new message to be saved to session")
	}
}

func TestRunAgentLoop_PersistsExactUserMessageSentToLLM(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	var firstSentUser string
	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			if len(messages) == 0 {
				t.Fatal("expected messages to be sent to LLM")
			}

			lastMsg := messages[len(messages)-1]
			if lastMsg.Role != "user" {
				t.Fatalf("expected last message to be user, got %s", lastMsg.Role)
			}

			switch callCount {
			case 1:
				firstSentUser = lastMsg.Content
				if !strings.Contains(firstSentUser, "Primero") {
					t.Fatalf("expected first LLM request to contain current user message, got %q", firstSentUser)
				}
			case 2:
				found := false
				for _, msg := range messages[:len(messages)-1] {
					if msg.Role == "user" && msg.Content == firstSentUser {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("expected second LLM request history to contain the exact first user message sent previously: %q", firstSentUser)
				}
			}

			return &providers.LLMResponse{Content: fmt.Sprintf("response-%d", callCount)}, nil
		},
	}

	ctx := context.Background()
	_, err := runner.runAgentLoop(ctx, agent, processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Primero",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
	})
	if err != nil {
		t.Fatalf("first runAgentLoop error: %v", err)
	}

	history := agent.Sessions.GetHistory("test-session")
	if len(history) < 2 {
		t.Fatalf("expected history to contain first turn, got %d messages", len(history))
	}
	if history[0].Role != "user" {
		t.Fatalf("expected first history entry to be user, got %s", history[0].Role)
	}
	if history[0].Content != firstSentUser {
		t.Fatalf("expected stored first user message to match sent content\nwant: %q\ngot:  %q", firstSentUser, history[0].Content)
	}

	_, err = runner.runAgentLoop(ctx, agent, processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Segundo",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
	})
	if err != nil {
		t.Fatalf("second runAgentLoop error: %v", err)
	}

	if callCount != 2 {
		t.Fatalf("expected 2 LLM calls, got %d", callCount)
	}
}

func TestRunAgentLoop_MaterializesSummaryIntoHistoryOnce(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.Sessions.GetOrCreate("test-session")
	agent.Sessions.SetSummary("test-session", "Persisted summary")

	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			summaryCount := 0
			for _, msg := range messages {
				if msg.Role == "user" && msg.Content == summaryMessageHeader+"Persisted summary" {
					summaryCount++
				}
			}
			if summaryCount != 1 {
				t.Fatalf("expected exactly one summary message in LLM request, got %d", summaryCount)
			}
			return &providers.LLMResponse{Content: fmt.Sprintf("response-%d", callCount)}, nil
		},
	}

	ctx := context.Background()
	for _, userMessage := range []string{"Primero", "Segundo"} {
		_, err := runner.runAgentLoop(ctx, agent, processOptions{
			SessionKey:      "test-session",
			Channel:         "test-channel",
			ChatID:          "test-chat-id",
			UserMessage:     userMessage,
			DefaultResponse: "Default",
			EnableSummary:   false,
			SendResponse:    false,
		})
		if err != nil {
			t.Fatalf("runAgentLoop error: %v", err)
		}
	}

	history := agent.Sessions.GetHistory("test-session")
	summaryCount := 0
	for _, msg := range history {
		if msg.Role == "user" && msg.Content == summaryMessageHeader+"Persisted summary" {
			summaryCount++
		}
	}
	if summaryCount != 1 {
		t.Fatalf("expected persisted history to contain exactly one summary message, got %d", summaryCount)
	}
}

func TestRunAgentLoop_InternalChannel(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content:   "Internal response",
			ToolCalls: []providers.ToolCall{},
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "cli",
		ChatID:          "test-chat-id",
		UserMessage:     "Test message",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
		NoHistory:       false,
	}

	ctx := context.Background()
	_, err := runner.runAgentLoop(ctx, agent, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	lastChannel := al.state.GetLastChannel()
	if lastChannel == "cli:test-chat-id" {
		t.Error("Expected internal channel to not be recorded as last channel")
	}
}

func TestRunAgentLoop_ProviderError(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.Provider = &llmRunnerMockLLMProvider{
		err: errors.New("provider connection failed"),
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi there",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
		NoHistory:       false,
	}

	ctx := context.Background()
	_, err := runner.runAgentLoop(ctx, agent, opts)

	if err == nil {
		t.Fatal("Expected error from provider, got nil")
	}

	if !strings.Contains(err.Error(), "provider connection failed") {
		t.Errorf("Expected error to contain 'provider connection failed', got: %v", err)
	}
}

func TestRunLLMIteration_DirectResponse(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content:   "Direct answer",
			ToolCalls: []providers.ToolCall{},
		},
	}

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Hello"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	content, iterations, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if content != "Direct answer" {
		t.Errorf("Expected 'Direct answer', got: %s", content)
	}

	if iterations != 1 {
		t.Errorf("Expected 1 iteration, got: %d", iterations)
	}
}

func TestRunLLMIteration_WithToolCalls(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			if callCount == 1 {
				return &providers.LLMResponse{
					Content: "",
					ToolCalls: []providers.ToolCall{
						{
							ID:        "call_1",
							Type:      "function",
							Name:      "read_file",
							Arguments: map[string]interface{}{"path": "/test/file.txt"},
						},
					},
				}, nil
			}
			return &providers.LLMResponse{
				Content:   "File content retrieved",
				ToolCalls: []providers.ToolCall{},
			}, nil
		},
	}

	agent.Tools.Register(&llmRunnerMockCustomTool{
		name: "read_file",
		executeFunc: func(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
			return tools.SilentResult("File contents: test data")
		},
	})

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Read the file"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	content, iterations, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if content != "File content retrieved" {
		t.Errorf("Expected 'File content retrieved', got: %s", content)
	}

	if iterations != 2 {
		t.Errorf("Expected 2 iterations (tool call + response), got: %d", iterations)
	}
}

func TestRunLLMIteration_AppendsToolContextMessages(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	al.cfg().Providers = &config.ProvidersConfig{
		Named: map[string]config.NamedProviderConfig{
			"test-provider": {
				Models: map[string]config.ProviderModelConfig{
					"test-model": {Vision: true},
				},
			},
		},
	}

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			if callCount == 1 {
				return &providers.LLMResponse{
					Content: "",
					ToolCalls: []providers.ToolCall{{
						ID:   "call_1",
						Name: "read_image",
						Arguments: map[string]interface{}{
							"path": "tiny.png",
						},
					}},
				}, nil
			}

			foundImage := false
			for _, msg := range messages {
				if len(msg.ContentParts) == 2 && msg.ContentParts[1].ImageURL != nil {
					foundImage = true
					break
				}
			}
			if !foundImage {
				t.Fatal("expected image content parts in second LLM call")
			}

			return &providers.LLMResponse{Content: "done"}, nil
		},
	}

	agent.Tools.Register(&llmRunnerMockCustomTool{
		name: "read_image",
		executeFunc: func(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
			return &tools.ToolResult{
				ForLLM: "Image loaded into context",
				Silent: true,
				ContextMessages: []providers.Message{{
					Role: "user",
					ContentParts: []providers.ContentPart{
						{Type: "text", Text: "Analyze this image"},
						{Type: "image_url", ImageURL: &providers.ImageURL{URL: "data:image/png;base64,abcd", Detail: "auto"}},
					},
				}},
			}
		},
	})

	messages := []providers.Message{{Role: "system", Content: "System prompt"}, {Role: "user", Content: "Read image"}}
	content, iterations, err := runner.runLLMIteration(context.Background(), agent, messages, processOptions{SessionKey: "test-session"})
	if err != nil {
		t.Fatalf("runLLMIteration error: %v", err)
	}
	if content != "done" {
		t.Fatalf("content = %q, want done", content)
	}
	if iterations != 2 {
		t.Fatalf("iterations = %d, want 2", iterations)
	}

	history := agent.Sessions.GetHistory("test-session")
	foundImage := false
	for _, msg := range history {
		if len(msg.ContentParts) == 2 && msg.ContentParts[1].ImageURL != nil {
			foundImage = true
			break
		}
	}
	if !foundImage {
		t.Fatal("expected image context message to be saved in session history")
	}
}

func TestRunLLMIteration_StripsImageContentParts_WhenNoVision(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			for _, msg := range messages {
				for _, part := range msg.ContentParts {
					if part.Type == "image_url" {
						t.Fatal("expected image_url ContentParts to be stripped for non-vision model")
					}
				}
			}
			return &providers.LLMResponse{Content: "ok"}, nil
		},
	}

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Read image"},
		{Role: "user", ContentParts: []providers.ContentPart{
			{Type: "text", Text: "Analyze this image"},
			{Type: "image_url", ImageURL: &providers.ImageURL{URL: "data:image/png;base64,abcd", Detail: "auto"}},
		}},
	}
	content, iterations, err := runner.runLLMIteration(context.Background(), agent, messages, processOptions{SessionKey: "test-session"})
	if err != nil {
		t.Fatalf("runLLMIteration error: %v", err)
	}
	if content != "ok" {
		t.Fatalf("content = %q, want ok", content)
	}
	if iterations != 1 {
		t.Fatalf("iterations = %d, want 1", iterations)
	}
}

func TestRunLLMIteration_MaxIterations(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.MaxIterations = 3

	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content: "",
			ToolCalls: []providers.ToolCall{
				{
					ID:        "call_1",
					Type:      "function",
					Name:      "test_tool",
					Arguments: map[string]interface{}{},
				},
			},
		},
	}

	agent.Tools.Register(&llmRunnerMockCustomTool{
		name: "test_tool",
		executeFunc: func(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
			return tools.SilentResult("done")
		},
	})

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Test"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	content, iterations, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if iterations > agent.MaxIterations {
		t.Errorf("Expected iterations <= %d, got: %d", agent.MaxIterations, iterations)
	}

	_ = content
}

func TestRunLLMIteration_EmptyResponseRetry(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			if callCount == 1 {
				return &providers.LLMResponse{
					Content:   "   ",
					ToolCalls: []providers.ToolCall{},
				}, nil
			}
			return &providers.LLMResponse{
				Content:   "Actual response",
				ToolCalls: []providers.ToolCall{},
			}, nil
		},
	}

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Hello"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	content, iterations, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if content != "Actual response" {
		t.Errorf("Expected 'Actual response', got: %s", content)
	}

	if iterations != 2 {
		t.Errorf("Expected 2 iterations (empty retry), got: %d", iterations)
	}
}

func TestRunLLMIteration_ContextErrorRetry(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			if callCount == 1 {
				return nil, errors.New("InvalidParameter: Total tokens exceed max message tokens")
			}
			return &providers.LLMResponse{
				Content:   "Recovered response",
				ToolCalls: []providers.ToolCall{},
			}, nil
		},
	}

	for i := 0; i < 10; i++ {
		agent.Sessions.AddMessage("test-session", "user", fmt.Sprintf("Message %d", i))
		agent.Sessions.AddMessage("test-session", "assistant", fmt.Sprintf("Response %d", i))
	}

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Hello"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	content, _, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error after retry, got: %v", err)
	}

	if content != "Recovered response" {
		t.Errorf("Expected 'Recovered response', got: %s", content)
	}
}

func TestRunLLMIteration_NetworkTimeoutRetry(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			if callCount == 1 {
				return nil, errors.New("context deadline exceeded")
			}
			return &providers.LLMResponse{
				Content:   "Success after timeout",
				ToolCalls: []providers.ToolCall{},
			}, nil
		},
	}

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Hello"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	content, _, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error after retry, got: %v", err)
	}

	if content != "Success after timeout" {
		t.Errorf("Expected 'Success after timeout', got: %s", content)
	}
}

func TestRunLLMIteration_FallbackChain(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	al.fallback = providers.NewFallbackChain(providers.NewCooldownTracker())

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.Candidates = []providers.FallbackCandidate{
		{Provider: "test-provider", Model: "test-model"},
	}

	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			return &providers.LLMResponse{
				Content:   "Success response",
				ToolCalls: []providers.ToolCall{},
			}, nil
		},
	}

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Hello"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	content, _, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if content != "Success response" {
		t.Errorf("Expected 'Success response', got: %s", content)
	}

	if callCount != 1 {
		t.Errorf("Expected provider to be called once, got %d calls", callCount)
	}
}

func TestUpdateToolContexts(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	messageTool := &llmRunnerMockContextualTool{name: "send_file"}
	spawnTool := &llmRunnerMockContextualTool{name: "spawn"}
	subagentTool := &llmRunnerMockContextualTool{name: "subagent"}

	agent.Tools.Register(messageTool)
	agent.Tools.Register(spawnTool)
	agent.Tools.Register(subagentTool)

	al.toolCoordinator.updateToolContexts(agent, "test-channel", "test-chat-id", "test-session")

	if !messageTool.setContextCalled {
		t.Error("Expected send_file tool SetContext to be called")
	}
	if messageTool.channel != "test-channel" {
		t.Errorf("Expected send_file tool channel to be 'test-channel', got: %s", messageTool.channel)
	}
	if messageTool.chatID != "test-chat-id" {
		t.Errorf("Expected send_file tool chatID to be 'test-chat-id', got: %s", messageTool.chatID)
	}

	if !spawnTool.setContextCalled {
		t.Error("Expected spawn tool SetContext to be called")
	}
	if !subagentTool.setContextCalled {
		t.Error("Expected subagent tool SetContext to be called")
	}
}

func TestUpdateToolContexts_MissingTools(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	al.toolCoordinator.updateToolContexts(agent, "test-channel", "test-chat-id", "test-session")
}

func TestModelForSession_DefaultModel(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.Model = "default-model"

	model := al.sessionManager.ModelForSession(agent, "test-session")

	if model != "default-model" {
		t.Errorf("Expected 'default-model', got: %s", model)
	}
	_ = runner
}

func TestModelForSession_SessionOverride(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.Model = "default-model"

	al.sessionModels.Store("test-session", "session-specific-model")

	model := al.sessionManager.ModelForSession(agent, "test-session")

	if model != "session-specific-model" {
		t.Errorf("Expected 'session-specific-model', got: %s", model)
	}
	_ = runner
}

func TestModelForSession_EmptySessionKey(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.Model = "default-model"

	model := al.sessionManager.ModelForSession(agent, "")

	if model != "default-model" {
		t.Errorf("Expected 'default-model' for empty session, got: %s", model)
	}
	_ = runner
}

func TestModelForSession_InvalidStoredValue(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.Model = "default-model"

	al.sessionModels.Store("test-session", 12345)

	model := al.sessionManager.ModelForSession(agent, "test-session")

	if model != "default-model" {
		t.Errorf("Expected 'default-model' for invalid stored value, got: %s", model)
	}
	_ = runner
}

func TestLLMRunnerFormatProviderModel(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		model    string
		want     string
	}{
		{
			name:     "provider and model",
			provider: "openai",
			model:    "gpt-4",
			want:     "openai:gpt-4",
		},
		{
			name:     "already prefixed",
			provider: "openai",
			model:    "openai:gpt-4",
			want:     "openai:gpt-4",
		},
		{
			name:     "empty provider",
			provider: "",
			model:    "gpt-4",
			want:     "gpt-4",
		},
		{
			name:     "whitespace trimming",
			provider: "  openai  ",
			model:    "  gpt-4  ",
			want:     "openai:gpt-4",
		},
		{
			name:     "different provider",
			provider: "anthropic",
			model:    "claude-3",
			want:     "anthropic:claude-3",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := FormatProviderModel(tt.provider, tt.model)

			if got != tt.want {
				t.Errorf("FormatProviderModel(%q, %q) = %q, want %q", tt.provider, tt.model, got, tt.want)
			}
		})
	}
}

func TestRunLLMIteration_VerboseModeFull(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	al.verboseManager.SetLevel("test-session", session.VerboseFull)

	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content: "",
			ToolCalls: []providers.ToolCall{
				{
					ID:        "call_1",
					Type:      "function",
					Name:      "read_file",
					Arguments: map[string]interface{}{"path": "/test/file.txt"},
				},
			},
		},
	}

	agent.Tools.Register(&llmRunnerMockCustomTool{
		name: "read_file",
		executeFunc: func(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
			return tools.SilentResult("File contents")
		},
	})

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Read file"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	_, _, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

}

func TestRunLLMIteration_VerboseModeBasic(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	al.verboseManager.SetLevel("test-session", session.VerboseBasic)

	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content:   "Response",
			ToolCalls: []providers.ToolCall{},
		},
	}

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Hello"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	_, _, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

}

func TestRunLLMIteration_VerboseModeOff(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	al.verboseManager.SetLevel("test-session", session.VerboseOff)

	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content: "",
			ToolCalls: []providers.ToolCall{
				{
					ID:        "call_1",
					Type:      "function",
					Name:      "read_file",
					Arguments: map[string]interface{}{"path": "/test/file.txt"},
				},
			},
		},
	}

	agent.Tools.Register(&llmRunnerMockCustomTool{
		name: "read_file",
		executeFunc: func(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
			return tools.SilentResult("File contents")
		},
	})

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Read file"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	_, _, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

}

func TestRunLLMIteration_ToolExecutionError(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			if callCount == 1 {
				return &providers.LLMResponse{
					Content: "",
					ToolCalls: []providers.ToolCall{
						{
							ID:        "call_1",
							Type:      "function",
							Name:      "failing_tool",
							Arguments: map[string]interface{}{},
						},
					},
				}, nil
			}
			return &providers.LLMResponse{
				Content:   "Handled error",
				ToolCalls: []providers.ToolCall{},
			}, nil
		},
	}

	agent.Tools.Register(&llmRunnerMockCustomTool{
		name: "failing_tool",
		executeFunc: func(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
			return tools.ErrorResult("Tool execution failed: something went wrong")
		},
	})

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Use failing tool"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	content, _, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if content != "Handled error" {
		t.Errorf("Expected 'Handled error', got: %s", content)
	}
}

func TestRunLLMIteration_ToolNotFound(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			if callCount == 1 {
				return &providers.LLMResponse{
					Content: "",
					ToolCalls: []providers.ToolCall{
						{
							ID:        "call_1",
							Type:      "function",
							Name:      "nonexistent_tool",
							Arguments: map[string]interface{}{},
						},
					},
				}, nil
			}
			return &providers.LLMResponse{
				Content:   "Tool not found handled",
				ToolCalls: []providers.ToolCall{},
			}, nil
		},
	}

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Use nonexistent tool"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	content, _, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if content != "Tool not found handled" {
		t.Errorf("Expected 'Tool not found handled', got: %s", content)
	}
}

func TestRunAgentLoop_SendResponseEnabled(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content:   "Response to send",
			ToolCalls: []providers.ToolCall{},
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hello",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    true,
		NoHistory:       false,
	}

	ctx := context.Background()
	_, err := runner.runAgentLoop(ctx, agent, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

}

func TestRunAgentLoop_SendResponseDisabled(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content:   "Response not to send",
			ToolCalls: []providers.ToolCall{},
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hello",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
		NoHistory:       false,
	}

	ctx := context.Background()
	_, err := runner.runAgentLoop(ctx, agent, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

}

func TestRunAgentLoop_EnableSummary(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.Provider = &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{
			Content:   "Response",
			ToolCalls: []providers.ToolCall{},
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hello",
		DefaultResponse: "Default",
		EnableSummary:   true,
		SendResponse:    false,
		NoHistory:       false,
	}

	ctx := context.Background()
	_, err := runner.runAgentLoop(ctx, agent, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

}

func TestLLMRunner_FullConversationFlow(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			switch callCount {
			case 1:
				return &providers.LLMResponse{
					Content: "",
					ToolCalls: []providers.ToolCall{
						{
							ID:        "call_1",
							Type:      "function",
							Name:      "read_file",
							Arguments: map[string]interface{}{"path": "/test/file.txt"},
						},
					},
				}, nil
			case 2:
				return &providers.LLMResponse{
					Content:   "Based on the file content, here's my analysis...",
					ToolCalls: []providers.ToolCall{},
				}, nil
			default:
				return &providers.LLMResponse{
					Content:   "Final response",
					ToolCalls: []providers.ToolCall{},
				}, nil
			}
		},
	}

	agent.Tools.Register(&llmRunnerMockCustomTool{
		name: "read_file",
		executeFunc: func(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
			return tools.SilentResult("File contains: test data and more information")
		},
	})

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Analyze this file",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
		NoHistory:       false,
	}

	ctx := context.Background()
	response, err := runner.runAgentLoop(ctx, agent, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if response != "Based on the file content, here's my analysis..." {
		t.Errorf("Expected analysis response, got: %s", response)
	}

	history := agent.Sessions.GetHistory(opts.SessionKey)
	if len(history) < 4 {
		t.Errorf("Expected at least 4 messages in history, got: %d", len(history))
	}
}

func TestLLMRunner_MultipleToolCalls(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	callCount := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			callCount++
			if callCount == 1 {
				return &providers.LLMResponse{
					Content: "",
					ToolCalls: []providers.ToolCall{
						{
							ID:        "call_1",
							Type:      "function",
							Name:      "read_file",
							Arguments: map[string]interface{}{"path": "/test/file1.txt"},
						},
						{
							ID:        "call_2",
							Type:      "function",
							Name:      "read_file",
							Arguments: map[string]interface{}{"path": "/test/file2.txt"},
						},
					},
				}, nil
			}
			return &providers.LLMResponse{
				Content:   "Analyzed both files",
				ToolCalls: []providers.ToolCall{},
			}, nil
		},
	}

	agent.Tools.Register(&llmRunnerMockCustomTool{
		name: "read_file",
		executeFunc: func(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
			path := args["path"].(string)
			return tools.SilentResult(fmt.Sprintf("Contents of %s", path))
		},
	})

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Read both files"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx := context.Background()
	content, iterations, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if content != "Analyzed both files" {
		t.Errorf("Expected 'Analyzed both files', got: %s", content)
	}

	if iterations != 2 {
		t.Errorf("Expected 2 iterations, got: %d", iterations)
	}
}

func TestLLMRunner_ContextCancellation(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(100 * time.Millisecond):
				return &providers.LLMResponse{
					Content:   "Response",
					ToolCalls: []providers.ToolCall{},
				}, nil
			}
		},
	}

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Hello"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "test-channel",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, _, err := runner.runLLMIteration(ctx, agent, messages, opts)

	if err == nil {
		t.Error("Expected timeout error, got nil")
	}
}

func TestRunAgentLoop_StopAgentCancelsSessionAndCleansUp(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	started := make(chan struct{})
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			select {
			case <-started:
			default:
				close(started)
			}

			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	opts := processOptions{
		SessionKey:      "telegram:stop-test",
		Channel:         "telegram",
		ChatID:          "123",
		UserMessage:     "Stop this run",
		DefaultResponse: "Default response",
		SendResponse:    false,
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := runner.runAgentLoop(context.Background(), agent, opts)
		errCh <- err
	}()

	select {
	case <-started:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("provider was not called")
	}

	if !al.providable.IsSessionProcessing(opts.SessionKey) {
		t.Fatal("expected session cancel to be registered")
	}

	response := al.providable.StopAgent(opts.SessionKey)
	if !strings.Contains(response, "Agente detenido") {
		t.Fatalf("unexpected stop response: %s", response)
	}

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context cancellation, got %v", err)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("runAgentLoop did not stop after cancellation")
	}

	if al.providable.IsSessionProcessing(opts.SessionKey) {
		t.Fatal("expected session cancel registry to be cleaned up")
	}
}

func TestLLMRunner_SessionModelPersistence(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	_ = newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.Model = "default-model"

	al.sessionModels.Store("user-session-1", "custom-model-v1")

	model := al.sessionManager.ModelForSession(agent, "user-session-1")
	if model != "custom-model-v1" {
		t.Errorf("Expected 'custom-model-v1', got: %s", model)
	}

	model = al.sessionManager.ModelForSession(agent, "user-session-2")
	if model != "default-model" {
		t.Errorf("Expected 'default-model' for different session, got: %s", model)
	}
}

func TestRunLLMIteration_IntraLoopCompaction(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	largeContent := strings.Repeat("X", 100000)

	summaryCallDetected := false
	summaryCalls := 0
	regularCalls := 0
	regularCallsAtFirstSummary := 0
	var peakMsgCount int

	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			if len(messages) == 1 && messages[0].Role == "user" &&
				strings.Contains(messages[0].Content, "summarizing the conversation history of an AI agent") {
				summaryCalls++
				summaryCallDetected = true
				if summaryCalls == 1 {
					regularCallsAtFirstSummary = regularCalls
				}
				return &providers.LLMResponse{
					Content:   "Summary of prior tool interactions",
					ToolCalls: []providers.ToolCall{},
				}, nil
			}

			regularCalls++
			if len(messages) > peakMsgCount {
				peakMsgCount = len(messages)
			}

			if regularCalls <= 5 {
				return &providers.LLMResponse{
					Content: "",
					ToolCalls: []providers.ToolCall{
						{
							ID:        fmt.Sprintf("call_%d", regularCalls),
							Type:      "function",
							Name:      "large_tool",
							Arguments: map[string]interface{}{},
						},
					},
				}, nil
			}
			return &providers.LLMResponse{
				Content:   "Final response",
				ToolCalls: []providers.ToolCall{},
			}, nil
		},
	}

	agent.Tools.Register(&llmRunnerMockCustomTool{
		name: "large_tool",
		executeFunc: func(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
			return tools.SilentResult(largeContent)
		},
	})

	messages := []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "Do work"},
	}

	opts := processOptions{
		SessionKey:   "test-session",
		Channel:      "native",
		ChatID:       "test-chat-id",
		SendResponse: false,
	}

	content, iterations, err := runner.runLLMIteration(context.Background(), agent, messages, opts)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	if !summaryCallDetected {
		t.Fatal("Expected intra-loop compaction to fire (summary call detected), but it never did")
	}

	if content != "Final response" {
		t.Errorf("Expected 'Final response', got: %q", content)
	}
	if regularCallsAtFirstSummary < 1 {
		t.Errorf("Expected compaction to fire after at least 1 regular iteration (mid-loop), got regularCallsAtFirstSummary=%d", regularCallsAtFirstSummary)
	}
	if regularCalls <= regularCallsAtFirstSummary {
		t.Errorf("Expected the loop to keep running after the first compaction (regularCalls=%d should exceed regularCallsAtFirstSummary=%d)", regularCalls, regularCallsAtFirstSummary)
	}
	if regularCalls < regularCallsAtFirstSummary+2 {
		t.Errorf("Expected at least 2 regular iterations after the first compaction, got regularCalls=%d regularCallsAtFirstSummary=%d", regularCalls, regularCallsAtFirstSummary)
	}

	if peakMsgCount > 9 {
		t.Errorf("Expected compaction to keep message count bounded (<=9), got peak=%d", peakMsgCount)
	}
	if peakMsgCount < 6 {
		t.Errorf("Expected a multi-iteration loop (peak message count >=6), got peak=%d", peakMsgCount)
	}

	if iterations < 4 {
		t.Errorf("Expected at least 4 iterations (multiple tool-call turns + final), got: %d", iterations)
	}

	compactExecuting := false
	compactResult := false
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer drainCancel()
	for {
		msg, ok := al.bus.SubscribeOutbound(drainCtx)
		if !ok {
			break
		}
		if msg.Metadata["tool"] == "compact" && msg.Event == "tool.executing" {
			compactExecuting = true
		}
		if msg.Metadata["tool"] == "compact" && msg.Event == "tool.result" {
			compactResult = true
		}
	}
	if !compactExecuting {
		t.Error("Expected tool.executing event for compact, not found")
	}
	if !compactResult {
		t.Error("Expected tool.result event for compact, not found")
	}
}

func TestRunAgentLoop_EmptyResponseRetriedUntilRealResponse(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.MaxIterations = 0

	const emptiesBeforeReal = 5
	emptyCalls := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			if emptyCalls < emptiesBeforeReal {
				emptyCalls++
				return &providers.LLMResponse{Content: "", ToolCalls: []providers.ToolCall{}}, nil
			}
			return &providers.LLMResponse{Content: "Finally a real response", ToolCalls: []providers.ToolCall{}}, nil
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
	}

	response, err := runner.runAgentLoop(context.Background(), agent, opts)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}
	if response != "Finally a real response" {
		t.Errorf("Expected the real response after empty retries, got: %q", response)
	}
	if emptyCalls != emptiesBeforeReal {
		t.Errorf("Expected %d empty responses before the real response, got %d", emptiesBeforeReal, emptyCalls)
	}
}

func TestRunAgentLoop_AlwaysEmpty_BoundedByMaxIterations(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.MaxIterations = 5

	provider := &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{Content: "", ToolCalls: []providers.ToolCall{}},
	}
	agent.Provider = provider

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi",
		DefaultResponse: "Default fallback",
		EnableSummary:   false,
		SendResponse:    false,
	}

	response, err := runner.runAgentLoop(context.Background(), agent, opts)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}
	if response != "Default fallback" {
		t.Errorf("Expected default fallback response, got: %q", response)
	}
	if provider.callCount != agent.MaxIterations {
		t.Errorf("Expected provider.Chat to be called %d times (once per iteration), got %d", agent.MaxIterations, provider.callCount)
	}
}

func TestRunAgentLoop_EmptyBlipResetsCounter(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.MaxIterations = 0

	calls := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			calls++
			switch calls {
			case 1:
				return &providers.LLMResponse{Content: "", ToolCalls: []providers.ToolCall{}}, nil
			case 2:
				return &providers.LLMResponse{Content: "real", ToolCalls: []providers.ToolCall{}}, nil
			default:
				return &providers.LLMResponse{Content: "", ToolCalls: []providers.ToolCall{}}, nil
			}
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
	}

	response, err := runner.runAgentLoop(context.Background(), agent, opts)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}
	if response != "real" {
		t.Errorf("Expected 'real' response, got: %q", response)
	}
}

func TestRunAgentLoop_ToolCallThenEmpty(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.MaxIterations = 5

	agent.Tools.Register(&llmRunnerMockCustomTool{
		name: "my_tool",
		executeFunc: func(ctx context.Context, args map[string]interface{}) *tools.ToolResult {
			return tools.NewToolResult("tool done")
		},
	})

	calls := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			calls++
			if calls == 1 {
				return &providers.LLMResponse{
					Content: "",
					ToolCalls: []providers.ToolCall{
						{ID: "call_1", Type: "function", Name: "my_tool", Arguments: map[string]interface{}{}},
					},
				}, nil
			}
			return &providers.LLMResponse{Content: "", ToolCalls: []providers.ToolCall{}}, nil
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
	}

	response, err := runner.runAgentLoop(context.Background(), agent, opts)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}
	if response != "Default" {
		t.Errorf("Expected default fallback after tool call + MaxIterations exhausted, got: %q", response)
	}
	if calls != agent.MaxIterations {
		t.Errorf("Expected %d provider calls (bounded by MaxIterations), got %d", agent.MaxIterations, calls)
	}
}

func TestRunAgentLoop_TinyTimeout(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.loopTimeoutUnit = 200 * time.Millisecond
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.LLMLoopTimeoutMinutes = 1

	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
	}

	start := time.Now()
	_, err := runner.runAgentLoop(context.Background(), agent, opts)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("Expected a timeout error, got nil")
	}
	if !strings.Contains(err.Error(), "LLM loop exceeded 1 minute timeout") {
		t.Errorf("Expected timeout error message, got: %v", err)
	}
	if elapsed < 150*time.Millisecond {
		t.Errorf("Expected the loop to wait for the timeout, completed in %v", elapsed)
	}
	if elapsed > 5*time.Second {
		t.Errorf("Loop took %v; timeout did not bound the run", elapsed)
	}
}

func TestRunAgentLoop_TimeoutContextDerived(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.LLMLoopTimeoutMinutes = 5

	deadlineSeen := make(chan time.Time, 1)
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			if dl, ok := ctx.Deadline(); ok {
				deadlineSeen <- dl
			}
			return &providers.LLMResponse{Content: "ok", ToolCalls: []providers.ToolCall{}}, nil
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
	}

	_, err := runner.runAgentLoop(context.Background(), agent, opts)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	select {
	case dl := <-deadlineSeen:
		start := time.Now()
		if dl.Sub(start) < 4*time.Minute || dl.Sub(start) > 6*time.Minute {
			t.Errorf("Expected deadline ~5 minutes in the future, got %v out", dl.Sub(start))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Provider never saw a deadline on the ctx — loop timeout context not derived")
	}
}

func TestRunAgentLoop_NoTimeoutWhenDisabled(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.LLMLoopTimeoutMinutes = 0

	deadlineSeen := make(chan bool, 1)
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			_, ok := ctx.Deadline()
			deadlineSeen <- ok
			return &providers.LLMResponse{Content: "ok", ToolCalls: []providers.ToolCall{}}, nil
		},
	}

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi",
		DefaultResponse: "Default",
		EnableSummary:   false,
		SendResponse:    false,
	}

	_, err := runner.runAgentLoop(context.Background(), agent, opts)
	if err != nil {
		t.Fatalf("Expected no error, got: %v", err)
	}

	select {
	case hasDeadline := <-deadlineSeen:
		if hasDeadline {
			t.Error("Expected no deadline on ctx when LLMLoopTimeoutMinutes == 0")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Provider never saw the ctx")
	}
}

func TestRunAgentLoop_AlwaysEmpty_BoundedByEmptyLimit(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.MaxIterations = 0

	provider := &llmRunnerMockLLMProvider{
		response: &providers.LLMResponse{Content: "", ToolCalls: []providers.ToolCall{}},
	}
	agent.Provider = provider

	opts := processOptions{
		SessionKey:      "test-session",
		Channel:         "test-channel",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi",
		DefaultResponse: "Default fallback",
		EnableSummary:   false,
		SendResponse:    false,
	}

	done := make(chan string, 1)
	go func() {
		response, err := runner.runAgentLoop(context.Background(), agent, opts)
		if err != nil {
			t.Errorf("Expected no error, got: %v", err)
		}
		done <- response
	}()

	select {
	case response := <-done:
		if response != "Default fallback" {
			t.Errorf("Expected default fallback, got: %q", response)
		}
		want := maxConsecutiveEmptyResponses + 1
		if provider.callCount != want {
			t.Errorf("Expected %d provider calls (bounded by empty limit), got %d", want, provider.callCount)
		}
		for _, m := range agent.Sessions.GetHistory("test-session") {
			if m.Role == "assistant" && strings.TrimSpace(m.Content) == "" && len(m.ToolCalls) == 0 {
				t.Errorf("blank assistant message persisted: %+v", m)
			}
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runAgentLoop did not terminate — empty-response loop is unbounded")
	}
}

func stripTestMessages() []providers.Message {
	return []providers.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", ContentParts: []providers.ContentPart{
			{Type: "text", Text: "Analyze this"},
			{Type: "image_url", ImageURL: &providers.ImageURL{URL: "data:image/png;base64,abcd", Detail: "auto"}},
			{Type: "video_url", VideoURL: &providers.VideoURL{URL: "https://example.com/clip.mp4", FPS: 1}},
		}},
		{Role: "assistant", Content: "done"},
	}
}

func partTypes(messages []providers.Message) []string {
	var out []string
	for _, msg := range messages {
		for _, part := range msg.ContentParts {
			out = append(out, part.Type)
		}
	}
	return out
}

func TestStripContentParts_DropsVideoOnly(t *testing.T) {
	got := providers.StripContentParts(stripTestMessages(), false, true)
	types := partTypes(got)
	want := []string{"text", "image_url"}
	if !reflect.DeepEqual(types, want) {
		t.Errorf("part types = %v, want %v", types, want)
	}
	if got[0].Content != "System prompt" || got[2].Content != "done" {
		t.Errorf("plain messages altered: %q / %q", got[0].Content, got[2].Content)
	}
}

func TestStripContentParts_DropsImageOnly(t *testing.T) {
	got := providers.StripContentParts(stripTestMessages(), true, false)
	types := partTypes(got)
	want := []string{"text", "video_url"}
	if !reflect.DeepEqual(types, want) {
		t.Errorf("part types = %v, want %v", types, want)
	}
}

func TestStripContentParts_DropsBoth(t *testing.T) {
	got := providers.StripContentParts(stripTestMessages(), true, true)
	types := partTypes(got)
	want := []string{"text"}
	if !reflect.DeepEqual(types, want) {
		t.Errorf("part types = %v, want %v", types, want)
	}
}

func TestStripContentParts_NeitherFlagIsIdentity(t *testing.T) {
	msgs := stripTestMessages()
	got := providers.StripContentParts(msgs, false, false)
	if &got[0] != &msgs[0] {
		t.Error("expected input returned unchanged (same backing array) when no flags are set")
	}
	if !reflect.DeepEqual(got, msgs) {
		t.Errorf("messages altered with no flags: %v", partTypes(got))
	}
}

func TestStripContentParts_PreservesNonMediaParts(t *testing.T) {
	msgs := []providers.Message{
		{Role: "user", ContentParts: []providers.ContentPart{
			{Type: "text", Text: "keep me"},
			{Type: "input_audio", Text: "audio placeholder"},
			{Type: "image_url", ImageURL: &providers.ImageURL{URL: "data:image/png;base64,abcd"}},
			{Type: "video_url", VideoURL: &providers.VideoURL{URL: "https://example.com/clip.mp4"}},
		}},
	}
	got := providers.StripContentParts(msgs, true, true)
	types := partTypes(got)
	want := []string{"text", "input_audio"}
	if !reflect.DeepEqual(types, want) {
		t.Errorf("part types = %v, want %v", types, want)
	}
}

func TestMaybeCompactLoopContext_NoContextWindowStillBudgetsImages(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	summaryCalls := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, toolDefs []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			summaryCalls++
			return &providers.LLMResponse{Content: "Summary of prior tool interactions"}, nil
		},
	}

	in := []providers.Message{{Role: "system", Content: "System prompt"}}
	payload := strings.Repeat("A", 2_000_000)
	for i := 0; i < 6; i++ {
		in = append(in, providers.Message{
			Role: "user",
			ContentParts: []providers.ContentPart{
				{Type: "image_url", ImageURL: &providers.ImageURL{URL: "data:image/jpeg;base64," + payload}},
			},
		})
	}

	opts := processOptions{SessionKey: "no-context-window-session", Channel: "test", ChatID: "test-chat"}
	out := runner.maybeCompactLoopContext(context.Background(), agent, in, "test-model", opts, 1)

	if est := providers.EstimateRequestBytes(out); est > config.DefaultMaxRequestBytes {
		t.Fatalf("request estimate %d exceeds budget %d", est, config.DefaultMaxRequestBytes)
	}
	if summaryCalls != 0 {
		t.Fatalf("summarizer called %d times, want 0 (eviction alone must not charge an LLM call)", summaryCalls)
	}
}

func TestMaybeCompactLoopContext_ByteThresholdTriggersCompaction(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	cfg := al.cfg()
	if cfg.Providers == nil {
		cfg.Providers = &config.ProvidersConfig{}
	}
	if cfg.Providers.Named == nil {
		cfg.Providers.Named = map[string]config.NamedProviderConfig{}
	}
	prov := cfg.Providers.Named["test-provider"]
	prov.Models = map[string]config.ProviderModelConfig{
		"test-model": {ContextWindow: 10_000_000},
	}
	cfg.Providers.Named["test-provider"] = prov

	if w := al.getSessionContextWindow("byte-threshold-session"); w < 8_000_000 {
		t.Fatalf("test setup: effective context window = %d, the byte trigger cannot be isolated", w)
	}

	runner := newLLMRunner(al)
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)

	summaryCalls := 0
	agent.Provider = &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, messages []providers.Message, toolDefs []providers.ToolDefinition, model string, opts map[string]interface{}) (*providers.LLMResponse, error) {
			if len(messages) == 1 && messages[0].Role == "user" &&
				strings.Contains(messages[0].Content, "summarizing the conversation history of an AI agent") {
				summaryCalls++
				return &providers.LLMResponse{Content: "Summary of prior tool interactions"}, nil
			}
			t.Fatalf("unexpected LLM call in compaction-only test (messages=%d)", len(messages))
			return nil, nil
		},
	}

	in := []providers.Message{{Role: "system", Content: "System prompt"}}
	for i := 0; i < 6; i++ {
		in = append(in, providers.Message{Role: "user", Content: fmt.Sprintf("filler %d", i)})
	}
	in = append(in, providers.Message{
		Role: "user",
		ContentParts: []providers.ContentPart{
			{Type: "image_url", ImageURL: &providers.ImageURL{URL: "data:image/jpeg;base64," + strings.Repeat("A", 100_000)}},
		},
	})
	in = append(in, providers.Message{Role: "user", Content: strings.Repeat("X", 9<<20)})

	opts := processOptions{SessionKey: "byte-threshold-session", Channel: "test", ChatID: "test-chat"}
	out := runner.maybeCompactLoopContext(context.Background(), agent, in, "test-model", opts, 1)

	if summaryCalls != 1 {
		t.Fatalf("summarizer called %d times, want exactly 1", summaryCalls)
	}
	if &out[0] == &in[0] {
		t.Fatal("expected the compacted slice, got the input back (identity)")
	}
	if len(out) < 3 || !strings.HasPrefix(out[1].Content, "[Context compacted") {
		t.Fatalf("returned slice is not the compacted one (len=%d)", len(out))
	}
}
