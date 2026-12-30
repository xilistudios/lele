package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/xilistudios/lele/pkg/channels"
	"github.com/xilistudios/lele/pkg/config"
)

const (
	gatewayDefaultTimeout = 10 * time.Second
	gatewayAskTimeout     = 120 * time.Second
	gatewayReloadGrace    = 300 * time.Millisecond
	cliTokenFileName      = "cli-token.json"
)

type gatewayClient struct {
	baseURL    string
	token      string
	httpClient *http.Client
	cfg        *config.Config
	leleDir    string
	tokenPath  string
	retryWait  func(time.Duration) <-chan time.Time
}

type cliTokenCache struct {
	Token string `json:"token"`
}

type gatewayAPIError struct {
	Status  int
	Code    string
	Message string
}

func (e *gatewayAPIError) Error() string {
	if e.Code == "" {
		return e.Message
	}
	return fmt.Sprintf("%s (code %s)", e.Message, e.Code)
}

func newGatewayClient(cfg *config.Config) (*gatewayClient, error) {
	host, err := gatewayDialHost(cfg.EffectiveServerHost())
	if err != nil {
		return nil, err
	}
	leleDir := config.GetLeleDir()
	client := &gatewayClient{
		baseURL:    "http://" + net.JoinHostPort(host, strconv.Itoa(cfg.EffectiveServerPort())),
		httpClient: &http.Client{},
		cfg:        cfg,
		leleDir:    leleDir,
		tokenPath:  filepath.Join(leleDir, cliTokenFileName),
		retryWait:  time.After,
	}

	client.token = loadCLIToken(client.tokenPath)
	if client.token != "" {
		return client, nil
	}
	if err := client.mintToken(); err != nil {
		return nil, err
	}
	return client, nil
}

func gatewayDialHost(configured string) (string, error) {
	host := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(configured), "["), "]")
	if host == "" || host == "*" {
		return config.DefaultGatewayHost, nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() {
			return config.DefaultGatewayHost, nil
		}
		if ip.IsLoopback() {
			return host, nil
		}
		return "", gatewayLoopbackHostError(configured)
	}
	if strings.EqualFold(host, "localhost") {
		return "localhost", nil
	}
	return "", gatewayLoopbackHostError(configured)
}

func gatewayLoopbackHostError(host string) error {
	return fmt.Errorf("the local CLI control client only connects to a loopback gateway (configured host %q); run 'lele gateway' on this machine", host)
}

func loadCLIToken(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var cached cliTokenCache
	if err := json.Unmarshal(data, &cached); err != nil {
		return ""
	}
	return strings.TrimSpace(cached.Token)
}

func writeCLIToken(path, token string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(cliTokenCache{Token: token})
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func (c *gatewayClient) mintToken() error {
	authMgr, cleanup, err := newClientAuthManager(c.cfg, c.leleDir)
	if err != nil {
		return fmt.Errorf("opening the local client store: %w", err)
	}
	defer cleanup()

	token, err := authMgr.RegisterLocalCLIClient()
	if err != nil {
		return fmt.Errorf("minting the local CLI token: %w", err)
	}
	if err := writeCLIToken(c.tokenPath, token); err != nil {
		return fmt.Errorf("saving the local CLI token: %w", err)
	}
	c.token = token
	return nil
}

func (c *gatewayClient) do(method, path string, body any, out any, timeout time.Duration) error {
	var payload []byte
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encoding the gateway request: %w", err)
		}
		payload = data
	}

	status, data, err := c.send(method, path, payload, timeout)
	if err != nil {
		return err
	}

	if status == http.StatusUnauthorized {
		if mintErr := c.mintToken(); mintErr != nil {
			return fmt.Errorf("refreshing the local CLI token: %w", mintErr)
		}
		c.waitReloadGrace()
		status, data, err = c.send(method, path, payload, timeout)
		if err != nil {
			return err
		}
		if status == http.StatusUnauthorized {
			return fmt.Errorf("gateway rejected the refreshed local CLI token: %w", gatewayErrorFromBody(status, data))
		}
	}

	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return gatewayErrorFromBody(status, data)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decoding the gateway response: %w", err)
	}
	return nil
}

func (c *gatewayClient) waitReloadGrace() {
	wait := c.retryWait
	if wait == nil {
		wait = time.After
	}
	<-wait(gatewayReloadGrace)
}

func (c *gatewayClient) send(method, path string, payload []byte, timeout time.Duration) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return 0, nil, fmt.Errorf("building the gateway request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("lele gateway is not reachable at %s — start it with 'lele gateway': %w", c.baseURL, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, fmt.Errorf("reading the gateway response: %w", err)
	}
	return resp.StatusCode, data, nil
}

func gatewayErrorFromBody(status int, data []byte) error {
	var payload struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(data, &payload); err == nil && payload.Error != "" {
		return &gatewayAPIError{Status: status, Code: payload.Code, Message: payload.Error}
	}
	return &gatewayAPIError{Status: status, Message: fmt.Sprintf("gateway returned %d %s", status, http.StatusText(status))}
}

func (c *gatewayClient) listActive() (channels.ChatActiveResponse, error) {
	var out channels.ChatActiveResponse
	err := c.do(http.MethodGet, "/api/v1/chat/active", nil, &out, gatewayDefaultTimeout)
	return out, err
}

func (c *gatewayClient) stopSession(sessionKey, scope string) (channels.SessionStopResponse, error) {
	var out channels.SessionStopResponse
	path := sessionPath(sessionKey) + "/stop"
	err := c.do(http.MethodPost, path, channels.SessionStopRequest{Scope: scope}, &out, gatewayDefaultTimeout)
	return out, err
}

func (c *gatewayClient) sessionFeedback(sessionKey, content string) (channels.FeedbackResponse, error) {
	var out channels.FeedbackResponse
	path := sessionPath(sessionKey) + "/feedback"
	err := c.do(http.MethodPost, path, channels.SessionFeedbackRequest{Content: content}, &out, gatewayDefaultTimeout)
	return out, err
}

func (c *gatewayClient) askSession(sessionKey, question string) (channels.SessionAskResponse, error) {
	var out channels.SessionAskResponse
	path := sessionPath(sessionKey) + "/ask"
	err := c.do(http.MethodPost, path, channels.SessionAskRequest{Question: question}, &out, gatewayAskTimeout)
	return out, err
}

func (c *gatewayClient) stopSubagent(sessionKey, taskID string) (channels.SubagentStopResponse, error) {
	var out channels.SubagentStopResponse
	path := subagentPath(sessionKey, taskID) + "/stop"
	err := c.do(http.MethodPost, path, nil, &out, gatewayDefaultTimeout)
	return out, err
}

func (c *gatewayClient) subagentFeedback(sessionKey, taskID, content string) (channels.FeedbackResponse, error) {
	var out channels.FeedbackResponse
	path := subagentPath(sessionKey, taskID) + "/feedback"
	err := c.do(http.MethodPost, path, channels.SessionFeedbackRequest{Content: content}, &out, gatewayDefaultTimeout)
	return out, err
}

func sessionPath(sessionKey string) string {
	return "/api/v1/chat/sessions/" + url.PathEscape(sessionKey)
}

func subagentPath(sessionKey, taskID string) string {
	return sessionPath(sessionKey) + "/subagents/" + url.PathEscape(taskID)
}
