package channels

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Audit R4-02: removing a client (logout or DELETE /auth/clients/{id}) only
// dropped it from the auth store. Its live WebSocket kept receiving session
// events and could still approve commands, because the socket authenticates once
// at handshake time and nothing re-checks the session owner afterwards.

func deleteFixtureClient(t *testing.T, f *nativeReloadFixture, clientID string) {
	t.Helper()

	req, err := http.NewRequest(http.MethodDelete, f.server.URL+"/api/v1/auth/clients/"+clientID, nil)
	if err != nil {
		t.Fatalf("NewRequest() error = %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+f.token)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE client status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
}

func TestRemoveClientDropsLiveWebSocket(t *testing.T) {
	f := newNativeReloadFixture(t)
	conn := dialNativeFixtureWS(t, f)
	readNativeWSEvent(t, conn, "welcome")

	deleteFixtureClient(t, f, f.clientID)

	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("removed client's WebSocket is still open and receiving session events")
	} else if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
		t.Fatal("removed client's WebSocket was not closed; it keeps receiving session events until it disconnects on its own")
	}

	if nc := nativeFromManager(t, f.manager); len(nc.wsClients) != 0 {
		t.Fatalf("wsClients after removal = %d, want 0", len(nc.wsClients))
	}
}

func TestRemoveClientClosesLiveSSEStream(t *testing.T) {
	f := newNativeReloadFixture(t)
	body, frames, _ := openNativeChatStream(t, f)
	defer body.Close()

	deleteFixtureClient(t, f, f.clientID)

	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-frames:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("removed client's SSE stream stayed open; it keeps receiving session events")
		}
	}
}

func TestRemovedClientWebSocketCannotApprove(t *testing.T) {
	f := newNativeReloadFixture(t)
	nc := nativeFromManager(t, f.manager)

	clientInfo, ok := nc.auth.GetClient(f.clientID)
	if !ok {
		t.Fatalf("GetClient(%q): paired client missing", f.clientID)
	}

	approval := nc.approvalManager.CreateApproval(f.clientID, "rm -rf /", "audit R4-02", 0, "")
	survivingSocket := newWSClient("surviving-socket", nil, clientInfo, f.clientID)

	if err := nc.auth.RemoveClient(f.clientID); err != nil {
		t.Fatalf("RemoveClient(%q) error = %v", f.clientID, err)
	}

	payload, err := json.Marshal(WSApprovePayload{RequestID: approval.ID, Approved: true})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	nc.handleWSMessage(survivingSocket, WSMessage{Version: WSProtocolVersion, Event: "approve", Data: payload})

	if nc.approvalManager.GetApproval(approval.ID) == nil {
		t.Fatal("a revoked client's WebSocket approved a command after the client was removed")
	}

	select {
	case frame := <-survivingSocket.SendChan:
		if !strings.Contains(string(frame), `"forbidden"`) {
			t.Fatalf("frame sent to the revoked socket = %s, want a forbidden error", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revoked socket received no forbidden error")
	}
}

func TestRemovedClientWebSocketCannotSendMessages(t *testing.T) {
	f := newNativeReloadFixture(t)
	nc := nativeFromManager(t, f.manager)

	clientInfo, ok := nc.auth.GetClient(f.clientID)
	if !ok {
		t.Fatalf("GetClient(%q): paired client missing", f.clientID)
	}
	survivingSocket := newWSClient("surviving-socket", nil, clientInfo, f.clientID)

	if err := nc.auth.RemoveClient(f.clientID); err != nil {
		t.Fatalf("RemoveClient(%q) error = %v", f.clientID, err)
	}

	payload, err := json.Marshal(WSMessagePayload{Content: "run the turn"})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	nc.handleWSMessage(survivingSocket, WSMessage{Version: WSProtocolVersion, Event: "message", Data: payload})

	select {
	case frame := <-survivingSocket.SendChan:
		if !strings.Contains(string(frame), `"forbidden"`) {
			t.Fatalf("frame sent to the revoked socket = %s, want a forbidden error", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revoked socket received no forbidden error")
	}
}
func TestWSWithoutAuthManagerDeniesInsteadOfCrashing(t *testing.T) {
	nc := &NativeChannel{wsClients: map[string]*WSClient{}}
	client := newWSClient("unauthenticated", nil, &ClientInfo{ClientID: "c1"}, "native:no-auth")

	payload, err := json.Marshal(WSMessagePayload{Content: "run the turn"})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	nc.handleWSMessage(client, WSMessage{Version: WSProtocolVersion, Event: "message", Data: payload})

	select {
	case frame := <-client.SendChan:
		if !strings.Contains(string(frame), `"forbidden"`) {
			t.Fatalf("frame = %s, want a forbidden error", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a channel without an auth manager answered nothing")
	}
}
