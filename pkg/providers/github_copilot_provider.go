package providers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	json "encoding/json"

	copilot "github.com/github/copilot-sdk/go"
	"github.com/xilistudios/lele/pkg/providers/common"
)

const (
	githubCopilotConnectModeStdio = "stdio"
	githubCopilotConnectModeGRPC  = "grpc"

	githubCopilotDefaultModel = "gpt-4.1"
)

var errGitHubCopilotProviderClosed = errors.New("github copilot provider closed")

type copilotSession interface {
	SendAndWait(ctx context.Context, options copilot.MessageOptions) (*copilot.SessionEvent, error)
}

type copilotClient interface {
	Start(ctx context.Context) error
	Stop() error
	CreateSession(ctx context.Context, config *copilot.SessionConfig) (copilotSession, error)
}

type copilotClientFactory func(connectMode, uri string) (copilotClient, error)

type copilotSDKClient struct {
	client *copilot.Client
}

func (c copilotSDKClient) Start(ctx context.Context) error {
	return c.client.Start(ctx)
}

// Stop tolerates the copilot SDK panicking when the CLI process never started:
// its Client.Stop dereferences the nil exec.Cmd.Process left behind by a failed
// spawn, so the panic is converted into an error instead of crashing the agent.
func (c copilotSDKClient) Stop() (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("stopping the github copilot CLI client: %v", recovered)
		}
	}()
	return c.client.Stop()
}

func (c copilotSDKClient) CreateSession(ctx context.Context, config *copilot.SessionConfig) (copilotSession, error) {
	session, err := c.client.CreateSession(ctx, config)
	if err != nil {
		return nil, err
	}
	return session, nil
}

func normalizeGitHubCopilotConnectMode(connectMode string) (string, error) {
	switch mode := strings.ToLower(strings.TrimSpace(connectMode)); mode {
	case "":
		return githubCopilotConnectModeGRPC, nil
	case githubCopilotConnectModeGRPC:
		return githubCopilotConnectModeGRPC, nil
	case githubCopilotConnectModeStdio:
		return githubCopilotConnectModeStdio, nil
	default:
		return "", fmt.Errorf("copilot connect_mode %q is not supported: use %q to attach to a running CLI server or %q to spawn one over stdio",
			connectMode, githubCopilotConnectModeGRPC, githubCopilotConnectModeStdio)
	}
}

func newGitHubCopilotClient(connectMode, uri string) (copilotClient, error) {
	switch connectMode {
	case githubCopilotConnectModeStdio:
		return copilotSDKClient{client: copilot.NewClient(nil)}, nil
	case githubCopilotConnectModeGRPC:
		if strings.TrimSpace(uri) == "" {
			return nil, fmt.Errorf("copilot %s connect_mode needs an api_base with the host:port of a running CLI server", githubCopilotConnectModeGRPC)
		}
		return copilotSDKClient{client: copilot.NewClient(&copilot.ClientOptions{CLIUrl: uri})}, nil
	default:
		return nil, fmt.Errorf("copilot connect_mode %q is not supported", connectMode)
	}
}

type GitHubCopilotProvider struct {
	uri              string
	connectMode      string
	model            string
	newCopilotClient copilotClientFactory

	mu      sync.Mutex
	client  copilotClient
	session copilotSession
	closed  bool
}

func NewGitHubCopilotProvider(uri string, connectMode string, model string) (*GitHubCopilotProvider, error) {
	mode, err := normalizeGitHubCopilotConnectMode(connectMode)
	if err != nil {
		return nil, err
	}

	return &GitHubCopilotProvider{
		uri:              uri,
		connectMode:      mode,
		model:            model,
		newCopilotClient: newGitHubCopilotClient,
	}, nil
}

func (p *GitHubCopilotProvider) ensureSession(ctx context.Context) (copilotSession, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return nil, errGitHubCopilotProviderClosed
	}
	if p.session != nil {
		return p.session, nil
	}

	client, err := p.newCopilotClient(p.connectMode, p.uri)
	if err != nil {
		return nil, err
	}
	if err := client.Start(ctx); err != nil {
		_ = client.Stop()
		return nil, fmt.Errorf("connecting to the github copilot CLI server (%s): %w", p.connectMode, err)
	}
	session, err := client.CreateSession(ctx, &copilot.SessionConfig{
		Model: p.model,
		Hooks: &copilot.SessionHooks{},
	})
	if err != nil {
		_ = client.Stop()
		return nil, fmt.Errorf("copilot create session: %w", err)
	}

	p.client = client
	p.session = session
	return session, nil
}

func (p *GitHubCopilotProvider) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return
	}
	p.closed = true
	p.session = nil
	client := p.client
	p.client = nil
	if client != nil {
		_ = client.Stop()
	}
}

func (p *GitHubCopilotProvider) Chat(ctx context.Context, messages []Message, tools []ToolDefinition, model string, options map[string]interface{}) (*LLMResponse, error) {
	session, err := p.ensureSession(ctx)
	if err != nil {
		return nil, err
	}

	type tempMessage struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	out := make([]tempMessage, 0, len(messages))

	for _, msg := range messages {
		out = append(out, tempMessage{
			Role:    msg.Role,
			Content: msg.Content,
		})
	}

	fullcontent, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("marshal messages: %w", err)
	}

	replyCtx, cancel := context.WithTimeout(ctx, common.MaxRequestLifetime)
	defer cancel()

	reply, err := session.SendAndWait(replyCtx, copilot.MessageOptions{
		Prompt: string(fullcontent),
	})
	if err != nil {
		return nil, fmt.Errorf("copilot send: %w", err)
	}
	if reply == nil || reply.Data.Content == nil {
		return nil, errors.New("copilot send: the session went idle without an assistant message")
	}

	return &LLMResponse{
		FinishReason: "stop",
		Content:      *reply.Data.Content,
	}, nil
}

func (p *GitHubCopilotProvider) GetDefaultModel() string {
	return githubCopilotDefaultModel
}
