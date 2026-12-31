package channels

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
)

// Audit R4-02 review MAJOR-1: the per-event pre-check that stops a revoked
// client from driving its socket validated the socket's stale session instead
// of the client. Deleting the session a socket was subscribed to is a routine
// WebUI action: the app then subscribes to the next session without ever
// sending unsubscribe, so a session-shaped pre-check refused that subscribe and
// closed the socket.

func newWSStaleSessionFixture(t *testing.T) (*NativeChannel, *ClientInfo) {
	t.Helper()

	cfg := config.DefaultConfig()
	cfg.Channels.Native.Enabled = true
	cfg.Channels.Native.LeleDir = t.TempDir()

	nc, err := NewNativeChannel(cfg, bus.NewMessageBus(), newNativeTestAgentLoop(cfg), NewApprovalManager())
	if err != nil {
		t.Fatalf("NewNativeChannel() error = %v", err)
	}

	pending, err := nc.auth.GeneratePIN("stale session")
	if err != nil {
		t.Fatalf("GeneratePIN() error = %v", err)
	}
	clientInfo, _, _, err := nc.auth.PairWithPIN(pending.PIN, "stale session")
	if err != nil {
		t.Fatalf("PairWithPIN() error = %v", err)
	}
	return nc, clientInfo
}

func drainWSFrames(client *WSClient) []string {
	var frames []string
	for {
		select {
		case frame := <-client.SendChan:
			frames = append(frames, string(frame))
		default:
			return frames
		}
	}
}

func readyWSClient(t *testing.T, nc *NativeChannel, clientInfo *ClientInfo, sessionKey string) *WSClient {
	t.Helper()

	client := newWSClient("stale-session-socket", nil, clientInfo, sessionKey)
	if !nc.addWSClient(client) {
		t.Fatal("addWSClient() refused a native channel that was never stopped")
	}
	return client
}

func TestSubscribeAfterDeletingCurrentSession(t *testing.T) {
	nc, clientInfo := newWSStaleSessionFixture(t)

	sessionA := "native:" + clientInfo.ClientID + ":aaa"
	sessionB := "native:" + clientInfo.ClientID + ":bbb"
	nc.auth.TrackSessionKey(clientInfo.ClientID, sessionA)
	nc.auth.TrackSessionKey(clientInfo.ClientID, sessionB)

	client := readyWSClient(t, nc, clientInfo, sessionA)

	if err := nc.auth.RemoveSessionKey(clientInfo.ClientID, sessionA); err != nil {
		t.Fatalf("RemoveSessionKey() error = %v", err)
	}

	payload, err := json.Marshal(WSSubscribePayload{SessionKey: sessionB})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	nc.handleWSMessage(client, WSMessage{Version: WSProtocolVersion, Event: "subscribe", Data: payload, ID: "sub-1"})

	frames := strings.Join(drainWSFrames(client), "\n")
	if strings.Contains(frames, `"forbidden"`) {
		t.Fatalf("subscribing to the next session after deleting the current one answered forbidden (frames: %s)", frames)
	}
	if !strings.Contains(frames, `"subscribe.ack"`) {
		t.Fatalf("subscribe(B) did not answer subscribe.ack (frames: %s)", frames)
	}

	nc.mu.RLock()
	_, connected := nc.wsClients[client.ID]
	nc.mu.RUnlock()
	if !connected {
		t.Fatal("subscribing to the next session closed the socket; the web client reconnects with the deleted key and gets 403 until a page reload")
	}
}

func TestSubscribeToAnotherClientsSessionAllowed(t *testing.T) {
	nc, clientInfo := newWSStaleSessionFixture(t)

	sessionA := "native:" + clientInfo.ClientID + ":aaa"
	nc.auth.TrackSessionKey(clientInfo.ClientID, sessionA)
	client := readyWSClient(t, nc, clientInfo, sessionA)

	otherSession := "native:someone-else:bbb"
	payload, err := json.Marshal(WSSubscribePayload{SessionKey: otherSession})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	nc.handleWSMessage(client, WSMessage{Version: WSProtocolVersion, Event: "subscribe", Data: payload, ID: "sub-1"})

	frames := strings.Join(drainWSFrames(client), "\n")
	if strings.Contains(frames, `"forbidden"`) {
		t.Fatalf("subscribe to another client's session answered forbidden: %s", frames)
	}
	if !strings.Contains(frames, `"subscribe.ack"`) {
		t.Fatalf("subscribe answered = %s, want subscribe.ack", frames)
	}

	client.mu.Lock()
	sessionKey := client.SessionKey
	client.mu.Unlock()
	if sessionKey != otherSession {
		t.Fatalf("client session key after the subscribe = %q, want %q", sessionKey, otherSession)
	}
}

func TestRemovedClientWebSocketCannotCancel(t *testing.T) {
	nc, clientInfo := newWSStaleSessionFixture(t)
	client := readyWSClient(t, nc, clientInfo, clientInfo.ClientID)

	if err := nc.auth.RemoveClient(clientInfo.ClientID); err != nil {
		t.Fatalf("RemoveClient() error = %v", err)
	}

	payload, err := json.Marshal(WSCancelPayload{Scope: CancelScopeSession})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	nc.handleWSMessage(client, WSMessage{Version: WSProtocolVersion, Event: "cancel", Data: payload})

	select {
	case frame := <-client.SendChan:
		if !strings.Contains(string(frame), `"forbidden"`) {
			t.Fatalf("frame sent to the revoked socket = %s, want a forbidden error", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a revoked client's cancel was not refused; it received no forbidden error")
	}

	nc.mu.RLock()
	_, connected := nc.wsClients[client.ID]
	nc.mu.RUnlock()
	if connected {
		t.Fatal("revoked socket stayed registered after a refused cancel")
	}
}
