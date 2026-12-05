package channels

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/cron"
	"github.com/xilistudios/lele/pkg/keyring"
	"github.com/xilistudios/lele/pkg/security"
	"github.com/xilistudios/lele/pkg/update"
)

// Audit R4-01: the HTTP mux binds its handlers once, at startup, while
// Manager.ReloadConfig replaces every channel instance. Handlers must resolve
// the native channel that is current at request time, otherwise a reload leaves
// the mux registering WS/SSE clients on a stopped instance while the dispatcher
// fans out on the replacement and no client receives anything until a restart.

type nativeReloadFixture struct {
	manager  *Manager
	first    *NativeChannel
	server   *httptest.Server
	token    string
	clientID string
	leleDir  string
}

func nativeReloadTestConfig(leleDir string) *config.Config {
	cfg := config.DefaultConfig()
	cfg.Channels.Native.Enabled = true
	cfg.Channels.Native.LeleDir = leleDir
	return cfg
}

func nativeFromManager(t *testing.T, m *Manager) *NativeChannel {
	t.Helper()

	ch, ok := m.GetChannel(ChannelName)
	if !ok {
		t.Fatalf("GetChannel(%q): native channel missing", ChannelName)
	}
	nc, ok := ch.(*NativeChannel)
	if !ok {
		t.Fatalf("GetChannel(%q) = %T, want *NativeChannel", ChannelName, ch)
	}
	return nc
}

func newNativeReloadFixture(t *testing.T) *nativeReloadFixture {
	t.Helper()

	leleDir := t.TempDir()
	cfg := nativeReloadTestConfig(leleDir)
	m, err := NewManager(cfg, bus.NewMessageBus(), newNativeTestAgentLoop(cfg), NewApprovalManager())
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}

	first := nativeFromManager(t, m)

	mux := http.NewServeMux()
	first.RegisterRoutes(mux)
	server := httptest.NewServer(security.Middleware()(mux))
	t.Cleanup(server.Close)

	pending, err := first.auth.GeneratePIN("Reload Test")
	if err != nil {
		t.Fatalf("GeneratePIN() error = %v", err)
	}
	client, token, _, err := first.auth.PairWithPIN(pending.PIN, "Reload Test")
	if err != nil {
		t.Fatalf("PairWithPIN() error = %v", err)
	}

	return &nativeReloadFixture{
		manager:  m,
		first:    first,
		server:   server,
		token:    token,
		clientID: client.ClientID,
		leleDir:  leleDir,
	}
}

func (f *nativeReloadFixture) reload(t *testing.T) *NativeChannel {
	t.Helper()

	if err := f.manager.ReloadConfig(nativeReloadTestConfig(f.leleDir)); err != nil {
		t.Fatalf("ReloadConfig() error = %v", err)
	}

	current := nativeFromManager(t, f.manager)
	if current == f.first {
		t.Fatal("reload reused the startup native instance; the fixture expects the mux bindings to outlive it")
	}
	return current
}

func readNativeWSEvent(t *testing.T, conn *websocket.Conn, want string) map[string]interface{} {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for {
		if err := conn.SetReadDeadline(deadline); err != nil {
			t.Fatalf("SetReadDeadline() error = %v", err)
		}
		_, frame, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("waiting for WebSocket event %q: %v (the mux did not follow the reloaded native channel)", want, err)
		}
		var envelope struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(frame, &envelope); err != nil {
			t.Fatalf("Unmarshal(%s) error = %v", frame, err)
		}
		if envelope.Event != want {
			continue
		}
		payload := make(map[string]interface{})
		decodeWSData(t, envelope.Data, &payload)
		return payload
	}
}

type nativeSSEFrame struct {
	event string
	data  string
}

func nativeSSEFrames(body io.Reader) <-chan nativeSSEFrame {
	frames := make(chan nativeSSEFrame, 32)
	go func() {
		defer close(frames)
		reader := bufio.NewReader(body)
		event, data := "", ""
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			switch {
			case strings.HasPrefix(line, "event: "):
				event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = strings.TrimPrefix(line, "data: ")
			case line == "":
				if event != "" {
					frames <- nativeSSEFrame{event: event, data: data}
				}
				event, data = "", ""
			}
		}
	}()
	return frames
}

func waitNativeSSEEvent(t *testing.T, frames <-chan nativeSSEFrame, want string) nativeSSEFrame {
	t.Helper()

	deadline := time.After(10 * time.Second)
	for {
		select {
		case frame, ok := <-frames:
			if !ok {
				t.Fatalf("SSE stream ended before %q (the mux did not follow the reloaded native channel)", want)
			}
			if frame.event == want {
				return frame
			}
		case <-deadline:
			t.Fatalf("timed out after the reload waiting for SSE event %q", want)
		}
	}
}

func dialNativeFixtureWS(t *testing.T, f *nativeReloadFixture) *websocket.Conn {
	t.Helper()

	wsURL := "ws" + strings.TrimPrefix(f.server.URL, "http") + "/api/v1/ws?token=" + url.QueryEscape(f.token)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func openNativeChatStream(t *testing.T, f *nativeReloadFixture) (io.Closer, <-chan nativeSSEFrame, ChatSendResponse) {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, f.server.URL+"/api/v1/chat/send/stream", strings.NewReader(`{"content":"after reload"}`))
	if err != nil {
		t.Fatalf("NewRequest() error = %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("chat stream status = %d, want %d (body %s)", resp.StatusCode, http.StatusOK, body)
	}

	frames := nativeSSEFrames(resp.Body)
	ack := waitNativeSSEEvent(t, frames, "message.ack")
	var ackPayload ChatSendResponse
	if err := json.Unmarshal([]byte(ack.data), &ackPayload); err != nil {
		resp.Body.Close()
		t.Fatalf("Unmarshal(message.ack) error = %v", err)
	}
	return resp.Body, frames, ackPayload
}

func TestNativeRoutesFollowReloadedChannelWS(t *testing.T) {
	f := newNativeReloadFixture(t)
	current := f.reload(t)

	conn := dialNativeFixtureWS(t, f)
	readNativeWSEvent(t, conn, "welcome")

	out := bus.OutboundMessage{Channel: ChannelName, ChatID: f.clientID, Content: "after reload"}
	if outcome := f.manager.SendNow(context.Background(), current, out); outcome.Err != nil {
		t.Fatalf("SendNow() outcome = %+v", outcome)
	}

	payload := readNativeWSEvent(t, conn, "message.complete")
	if got, _ := payload["content"].(string); got != "after reload" {
		t.Fatalf("message.complete content = %q, want %q", got, "after reload")
	}
}

func TestNativeRoutesFollowReloadedChannelSSE(t *testing.T) {
	f := newNativeReloadFixture(t)
	current := f.reload(t)

	body, frames, ackPayload := openNativeChatStream(t, f)
	defer body.Close()

	out := bus.OutboundMessage{
		Channel:   ChannelName,
		ChatID:    f.clientID,
		Content:   "after reload",
		MessageID: ackPayload.MessageID,
	}
	if outcome := f.manager.SendNow(context.Background(), current, out); outcome.Err != nil {
		t.Fatalf("SendNow() outcome = %+v", outcome)
	}

	complete := waitNativeSSEEvent(t, frames, "message.complete")
	var completePayload struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(complete.data), &completePayload); err != nil {
		t.Fatalf("Unmarshal(message.complete) error = %v", err)
	}
	if completePayload.Content != "after reload" {
		t.Fatalf("message.complete content = %q, want %q", completePayload.Content, "after reload")
	}
}

func TestNativeReloadKeepsRuntimeWiring(t *testing.T) {
	f := newNativeReloadFixture(t)

	cronService := cron.NewCronService(filepath.Join(t.TempDir(), "cron.json"), nil)
	keyringService := keyring.NewService(keyring.ServiceConfig{
		Enabled:      true,
		VaultPath:    filepath.Join(t.TempDir(), "keyring.enc"),
		Backend:      keyring.BackendFile,
		AuditLogSize: 100,
		LeleDir:      t.TempDir(),
	})
	updateService := update.NewUpdater("", t.TempDir(), "0.1.0")
	flusher := &recordingFlusher{}
	reloadCalls, mcpCalls := 0, 0

	f.first.SetCronService(cronService)
	f.first.SetKeyringService(keyringService)
	f.first.SetUpdateService(updateService)
	f.first.SetReloadConfig(func() error {
		reloadCalls++
		return nil
	})
	f.first.SetReloadMCP(func() { mcpCalls++ })
	f.first.SetOutboundFlusher(flusher)

	current := f.reload(t)

	if current.cronService != CronProvidable(cronService) {
		t.Fatal("reload dropped the cron service injected by the gateway; the cron endpoints would answer 503 until a restart")
	}
	if current.keyringService != keyringService {
		t.Fatal("reload dropped the keyring service injected by the gateway; the secrets endpoints would answer 503 until a restart")
	}
	if current.updateService != updateService {
		t.Fatal("reload dropped the update service injected by the gateway; the updates endpoints would answer 503 until a restart")
	}
	if current.reloadMCP == nil {
		t.Fatal("reload dropped the MCP reload callback; MCP servers would stop reloading after a config save")
	}
	if current.outboundFlusher != flusher {
		t.Fatal("reload dropped the outbound flusher; durable outbound would stop returning ErrPeerNotReady after a reload")
	}
	if current.reloadConfig == nil {
		t.Fatal("reload dropped the config reload callback; saving the config would stop applying at runtime")
	}
	if err := current.reloadConfig(); err != nil {
		t.Fatalf("reloadConfig() error = %v", err)
	}
	if reloadCalls != 1 {
		t.Fatalf("reloadConfig() calls = %d, want 1", reloadCalls)
	}
	current.reloadMCP()
	if mcpCalls != 1 {
		t.Fatalf("reloadMCP() calls = %d, want 1", mcpCalls)
	}
}
