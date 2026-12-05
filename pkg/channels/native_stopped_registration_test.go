package channels

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Audit R4-01 review MINOR-2: a handshake that resolves the native channel just
// before a reload registers its socket on the instance ReloadConfig is stopping.
// Stop closed the map before that registration, so the socket sits in a stopped
// channel: the dispatcher fans out on the replacement, nothing ever closes this
// socket, and its own write loop keeps answering pings, which the WebUI reads as
// a healthy connection that receives nothing. The same window hangs a
// chat/send/stream until the five-minute deadline.

func stoppedNativeFixture(t *testing.T) *nativeReloadFixture {
	t.Helper()

	f := newNativeReloadFixture(t)
	if err := f.first.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	return f
}

func TestStoppedNativeChannelRefusesWebSocketRegistration(t *testing.T) {
	f := stoppedNativeFixture(t)

	late := newWSClient("late-socket", nil, &ClientInfo{ClientID: f.clientID}, f.clientID)
	if f.first.addWSClient(late) {
		t.Fatal("a stopped native channel registered a WebSocket client; nothing would deliver to it or close it until the client reconnected on its own")
	}

	f.first.mu.RLock()
	registered := len(f.first.wsClients)
	f.first.mu.RUnlock()
	if registered != 0 {
		t.Fatalf("wsClients on a stopped channel = %d, want 0", registered)
	}

	wsURL := "ws" + strings.TrimPrefix(f.server.URL, "http") + "/api/v1/ws?token=" + url.QueryEscape(f.token)
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, resp, err := dialer.Dial(wsURL, nil)
	if conn != nil {
		conn.Close()
	}
	if err == nil {
		t.Fatal("a handshake that lands on a stopped native channel was accepted")
	}
	if resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("handshake against a stopped native channel = %d, want %d so the client reconnects to the live instance", status, http.StatusServiceUnavailable)
	}
}

func TestStoppedNativeChannelRefusesRESTStreamSubscriber(t *testing.T) {
	f := stoppedNativeFixture(t)

	if sub := f.first.registerRESTStreamSubscriber(f.clientID, f.clientID, "late-message"); sub != nil {
		f.first.unregisterRESTStreamSubscriber(sub.id)
		t.Fatal("a stopped native channel accepted an SSE subscriber; the stream would hang until its five-minute deadline")
	}

	req, err := http.NewRequest(http.MethodPost, f.server.URL+"/api/v1/chat/send/stream", strings.NewReader(`{"content":"during reload"}`))
	if err != nil {
		t.Fatalf("NewRequest() error = %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("chat stream status against a stopped native channel = %d, want %d", resp.StatusCode, http.StatusServiceUnavailable)
	}

	var apiErr APIError
	if err := json.NewDecoder(resp.Body).Decode(&apiErr); err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if apiErr.Code != "channel_unavailable" {
		t.Fatalf("error code = %q, want %q", apiErr.Code, "channel_unavailable")
	}
}
