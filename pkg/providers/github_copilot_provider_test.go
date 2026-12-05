package providers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	copilot "github.com/github/copilot-sdk/go"
)

type fakeCopilotSession struct {
	sends      int
	prompt     string
	answer     string
	err        error
	blockOnCtx bool
}

func (s *fakeCopilotSession) SendAndWait(ctx context.Context, options copilot.MessageOptions) (*copilot.SessionEvent, error) {
	s.sends++
	s.prompt = options.Prompt
	if s.blockOnCtx {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if s.err != nil {
		return nil, s.err
	}
	if s.answer == "" {
		return nil, nil
	}
	content := s.answer
	return &copilot.SessionEvent{Type: copilot.AssistantMessage, Data: copilot.Data{Content: &content}}, nil
}

type fakeCopilotClient struct {
	connectMode string
	uri         string
	startErr    error
	createErr   error
	session     *fakeCopilotSession
	startHook   func(ctx context.Context) error

	starts  int
	stops   int
	creates int
	model   string
}

func (c *fakeCopilotClient) Start(ctx context.Context) error {
	c.starts++
	if c.startHook != nil {
		return c.startHook(ctx)
	}
	return c.startErr
}

func (c *fakeCopilotClient) Stop() error {
	c.stops++
	return nil
}

func (c *fakeCopilotClient) CreateSession(ctx context.Context, config *copilot.SessionConfig) (copilotSession, error) {
	c.creates++
	c.model = config.Model
	if c.createErr != nil {
		return nil, c.createErr
	}
	if c.session == nil {
		c.session = &fakeCopilotSession{answer: "copilot answer"}
	}
	return c.session, nil
}

type fakeCopilotFactory struct {
	created   []*fakeCopilotClient
	calls     int
	err       error
	startErr  error
	createErr error
	startHook func(ctx context.Context) error
	session   *fakeCopilotSession
}

func (f *fakeCopilotFactory) newClient(connectMode, uri string) (copilotClient, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	client := &fakeCopilotClient{
		connectMode: connectMode,
		uri:         uri,
		startErr:    f.startErr,
		createErr:   f.createErr,
		startHook:   f.startHook,
		session:     f.session,
	}
	f.created = append(f.created, client)
	return client, nil
}

func newTestGitHubCopilotProvider(t *testing.T, connectMode, uri, model string) (*GitHubCopilotProvider, *fakeCopilotFactory) {
	t.Helper()
	provider, err := NewGitHubCopilotProvider(uri, connectMode, model)
	if err != nil {
		t.Fatalf("NewGitHubCopilotProvider() error = %v", err)
	}
	t.Cleanup(provider.Close)
	factory := &fakeCopilotFactory{}
	provider.newCopilotClient = factory.newClient
	return provider, factory
}

func copilotCallMessages() []Message {
	return []Message{{Role: "user", Content: "hi"}}
}

func TestGitHubCopilotProviderDefersConnectionToFirstChat(t *testing.T) {
	provider, factory := newTestGitHubCopilotProvider(t, "grpc", "localhost:4321", "gpt-4.1")

	if factory.calls != 0 {
		t.Fatalf("client factories created at construction = %d, want 0 (nothing may dial before the first request)", factory.calls)
	}

	if _, err := provider.Chat(t.Context(), copilotCallMessages(), nil, "gpt-4.1", nil); err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if factory.calls != 1 {
		t.Fatalf("client factories after one Chat = %d, want 1", factory.calls)
	}
	client := factory.created[0]
	if client.starts != 1 || client.creates != 1 {
		t.Fatalf("starts = %d, creates = %d, want 1 and 1", client.starts, client.creates)
	}
	if client.model != "gpt-4.1" {
		t.Errorf("session model = %q, want %q", client.model, "gpt-4.1")
	}
	if client.connectMode != "grpc" || client.uri != "localhost:4321" {
		t.Errorf("client = (%q, %q), want (grpc, localhost:4321)", client.connectMode, client.uri)
	}
}

func TestGitHubCopilotProviderReusesOneClientAndSession(t *testing.T) {
	provider, factory := newTestGitHubCopilotProvider(t, "grpc", "localhost:4321", "gpt-4.1")

	for i := 0; i < 3; i++ {
		if _, err := provider.Chat(t.Context(), copilotCallMessages(), nil, "gpt-4.1", nil); err != nil {
			t.Fatalf("Chat() #%d error = %v", i+1, err)
		}
	}

	if factory.calls != 1 {
		t.Fatalf("clients created = %d, want 1 for three requests", factory.calls)
	}
	client := factory.created[0]
	if client.starts != 1 {
		t.Errorf("client Start() calls = %d, want 1", client.starts)
	}
	if client.creates != 1 {
		t.Errorf("CreateSession() calls = %d, want 1", client.creates)
	}
	if client.session.sends != 3 {
		t.Errorf("session Send() calls = %d, want 3", client.session.sends)
	}
}

func TestGitHubCopilotProviderCloseStopsClientOnce(t *testing.T) {
	provider, factory := newTestGitHubCopilotProvider(t, "grpc", "localhost:4321", "gpt-4.1")

	if _, err := provider.Chat(t.Context(), copilotCallMessages(), nil, "gpt-4.1", nil); err != nil {
		t.Fatalf("Chat() error = %v", err)
	}

	provider.Close()
	provider.Close()

	if factory.created[0].stops != 1 {
		t.Fatalf("client Stop() calls = %d, want exactly 1", factory.created[0].stops)
	}
	if _, err := provider.Chat(t.Context(), copilotCallMessages(), nil, "gpt-4.1", nil); !errors.Is(err, errGitHubCopilotProviderClosed) {
		t.Fatalf("Chat() after Close error = %v, want %v", err, errGitHubCopilotProviderClosed)
	}
	if factory.calls != 1 {
		t.Errorf("clients created after a closed provider was reused = %d, want 1", factory.calls)
	}
}

func TestGitHubCopilotProviderRetriesConnectionAfterStartFailure(t *testing.T) {
	provider, factory := newTestGitHubCopilotProvider(t, "grpc", "localhost:4321", "gpt-4.1")
	factory.startErr = errors.New("connection refused")

	if _, err := provider.Chat(t.Context(), copilotCallMessages(), nil, "gpt-4.1", nil); err == nil {
		t.Fatal("Chat() error = nil, want the connection failure")
	}
	if factory.created[0].stops != 1 {
		t.Errorf("client Stop() calls after a failed start = %d, want 1 (a half-started client must not leak)", factory.created[0].stops)
	}

	factory.startErr = nil
	if _, err := provider.Chat(t.Context(), copilotCallMessages(), nil, "gpt-4.1", nil); err != nil {
		t.Fatalf("Chat() after the connection recovered error = %v", err)
	}
	if len(factory.created) != 2 {
		t.Fatalf("clients created = %d, want a second attempt after the failure", len(factory.created))
	}
}

func TestGitHubCopilotProviderFailedSessionCreationIsNotCached(t *testing.T) {
	provider, factory := newTestGitHubCopilotProvider(t, "grpc", "localhost:4321", "gpt-4.1")
	factory.createErr = context.Canceled

	_, err := provider.Chat(t.Context(), copilotCallMessages(), nil, "gpt-4.1", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Chat() error = %v, want the wrapped context.Canceled", err)
	}
	if factory.created[0].stops != 1 {
		t.Errorf("client Stop() calls = %d, want 1 after a failed session creation", factory.created[0].stops)
	}
}

func TestGitHubCopilotProviderCanceledConnectDoesNotCacheSession(t *testing.T) {
	provider, factory := newTestGitHubCopilotProvider(t, "grpc", "localhost:4321", "gpt-4.1")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	factory.startHook = func(ctx context.Context) error {
		cancel()
		return ctx.Err()
	}

	_, err := provider.Chat(ctx, copilotCallMessages(), nil, "gpt-4.1", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Chat() error = %v, want the cancellation that aborted the connect", err)
	}
	if factory.created[0].stops != 1 {
		t.Errorf("client Stop() calls = %d, want 1 after a canceled connect", factory.created[0].stops)
	}

	factory.startHook = nil
	if _, err := provider.Chat(t.Context(), copilotCallMessages(), nil, "gpt-4.1", nil); err != nil {
		t.Fatalf("Chat() after the canceled connect error = %v", err)
	}
	if len(factory.created) != 2 {
		t.Fatalf("clients created = %d, want a fresh connect after the cancellation", len(factory.created))
	}
}

func TestGitHubCopilotProviderReturnsTheAssistantReply(t *testing.T) {
	provider, factory := newTestGitHubCopilotProvider(t, "grpc", "localhost:4321", "gpt-4.1")
	factory.session = &fakeCopilotSession{answer: "the answer, not the message id"}

	resp, err := provider.Chat(t.Context(), []Message{{Role: "user", Content: "hi"}}, nil, "gpt-4.1", nil)
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if resp.Content != "the answer, not the message id" {
		t.Errorf("Content = %q, want the assistant reply", resp.Content)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want %q", resp.FinishReason, "stop")
	}
	if !strings.Contains(factory.session.prompt, "hi") {
		t.Errorf("prompt = %q, want the serialized conversation", factory.session.prompt)
	}
}

func TestGitHubCopilotProviderErrorsWhenTheSessionGoesIdleWithoutAReply(t *testing.T) {
	provider, factory := newTestGitHubCopilotProvider(t, "grpc", "localhost:4321", "gpt-4.1")
	factory.session = &fakeCopilotSession{}

	resp, err := provider.Chat(t.Context(), copilotCallMessages(), nil, "gpt-4.1", nil)
	if err == nil {
		t.Fatalf("Chat() error = nil, want an error when no assistant message arrived (content=%q)", resp.Content)
	}
	if !strings.Contains(err.Error(), "assistant message") {
		t.Errorf("error = %q, want it to name the missing assistant message", err.Error())
	}
}

func TestGitHubCopilotProviderSurfacesSendErrors(t *testing.T) {
	provider, factory := newTestGitHubCopilotProvider(t, "grpc", "localhost:4321", "gpt-4.1")
	factory.session = &fakeCopilotSession{err: errors.New("session destroyed")}

	_, err := provider.Chat(t.Context(), copilotCallMessages(), nil, "gpt-4.1", nil)
	if err == nil || !strings.Contains(err.Error(), "session destroyed") {
		t.Fatalf("Chat() error = %v, want the send failure surfaced", err)
	}
}

func TestGitHubCopilotProviderReplyWaitIsBoundedByTheRequestContext(t *testing.T) {
	provider, factory := newTestGitHubCopilotProvider(t, "grpc", "localhost:4321", "gpt-4.1")
	factory.session = &fakeCopilotSession{blockOnCtx: true}

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := provider.Chat(ctx, copilotCallMessages(), nil, "gpt-4.1", nil)
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Chat() error = %v, want the request deadline to bound the reply wait", err)
	}
	if elapsed > 5*time.Second {
		t.Errorf("Chat() took %v, want it to return as soon as the request context expired", elapsed)
	}
}

func TestGitHubCopilotProviderStdioModeSpawnsCLI(t *testing.T) {
	provider, factory := newTestGitHubCopilotProvider(t, "stdio", "localhost:4321", "gpt-4.1")

	if _, err := provider.Chat(t.Context(), copilotCallMessages(), nil, "gpt-4.1", nil); err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if got := factory.created[0].connectMode; got != githubCopilotConnectModeStdio {
		t.Fatalf("connect mode = %q, want %q", got, githubCopilotConnectModeStdio)
	}
}

func TestNewGitHubCopilotProviderRejectsUnknownConnectMode(t *testing.T) {
	_, err := NewGitHubCopilotProvider("localhost:4321", "http", "gpt-4.1")
	if err == nil {
		t.Fatal("NewGitHubCopilotProvider() error = nil, want a rejection of an unknown connect_mode")
	}
	for _, want := range []string{"http", "stdio", "grpc"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to mention %q", err.Error(), want)
		}
	}
}

func TestNewGitHubCopilotProviderDefaultsToGRPC(t *testing.T) {
	provider, err := NewGitHubCopilotProvider("localhost:4321", "", "gpt-4.1")
	if err != nil {
		t.Fatalf("NewGitHubCopilotProvider() error = %v", err)
	}
	if provider.connectMode != githubCopilotConnectModeGRPC {
		t.Fatalf("connect mode = %q, want %q", provider.connectMode, githubCopilotConnectModeGRPC)
	}
}

func TestNewGitHubCopilotClientBuildsSDKClients(t *testing.T) {
	for _, mode := range []string{githubCopilotConnectModeStdio, githubCopilotConnectModeGRPC} {
		t.Run(mode, func(t *testing.T) {
			client, err := newGitHubCopilotClient(mode, "localhost:4321")
			if err != nil {
				t.Fatalf("newGitHubCopilotClient(%q) error = %v", mode, err)
			}
			if _, ok := client.(copilotSDKClient); !ok {
				t.Fatalf("client = %T, want the SDK client", client)
			}
		})
	}
}

func TestNewGitHubCopilotClientRequiresURIForGRPC(t *testing.T) {
	if _, err := newGitHubCopilotClient(githubCopilotConnectModeGRPC, " "); err == nil {
		t.Fatal("newGitHubCopilotClient(grpc, \"\") error = nil, want a missing api_base error")
	}
}

type countingCloserProvider struct {
	closed int
}

func (p *countingCloserProvider) Chat(ctx context.Context, messages []Message, tools []ToolDefinition, model string, options map[string]interface{}) (*LLMResponse, error) {
	return &LLMResponse{FinishReason: "stop"}, nil
}

func (p *countingCloserProvider) GetDefaultModel() string { return "counting" }

func (p *countingCloserProvider) Close() { p.closed++ }

type countingErrorCloserProvider struct {
	countingCloserProvider
	errClosed int
}

func (p *countingErrorCloserProvider) Close() error {
	p.errClosed++
	return errors.New("close failed")
}

type plainProvider struct{}

func TestCloseProviderHandlesBothCloseSignatures(t *testing.T) {
	plain := &countingCloserProvider{}
	CloseProvider(plain)
	if plain.closed != 1 {
		t.Errorf("Close() calls = %d, want 1", plain.closed)
	}

	withErr := &countingErrorCloserProvider{}
	CloseProvider(withErr)
	if withErr.errClosed != 1 {
		t.Errorf("Close() error calls = %d, want 1", withErr.errClosed)
	}
}

func (p *plainProvider) Chat(ctx context.Context, messages []Message, tools []ToolDefinition, model string, options map[string]interface{}) (*LLMResponse, error) {
	return &LLMResponse{FinishReason: "stop"}, nil
}

func (p *plainProvider) GetDefaultModel() string { return "plain" }

func TestCloseProviderIgnoresProvidersWithoutClose(t *testing.T) {
	CloseProvider(nil)
	CloseProvider(&plainProvider{})
}

func TestCloseProviderClosesGitHubCopilotProvider(t *testing.T) {
	provider, factory := newTestGitHubCopilotProvider(t, "grpc", "localhost:4321", "gpt-4.1")
	if _, err := provider.Chat(t.Context(), copilotCallMessages(), nil, "gpt-4.1", nil); err != nil {
		t.Fatalf("Chat() error = %v", err)
	}

	CloseProvider(provider)

	if factory.created[0].stops != 1 {
		t.Fatalf("client Stop() calls = %d, want 1", factory.created[0].stops)
	}
}
