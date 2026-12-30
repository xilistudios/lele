package channels

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/security"
)

func serveNativeWS(t *testing.T, channel *NativeChannel) string {
	t.Helper()

	mux := http.NewServeMux()
	channel.RegisterRoutes(mux)
	server := httptest.NewServer(security.Middleware()(mux))
	t.Cleanup(server.Close)

	return "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/ws"
}

func dialNativeWS(t *testing.T, wsURL, sessionKey, token string) *websocket.Conn {
	t.Helper()

	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL+"?session_key="+url.QueryEscape(sessionKey), header)
	if err != nil {
		t.Fatalf("dialing the native WebSocket for session %s: %v", sessionKey, err)
	}
	t.Cleanup(func() { conn.Close() })

	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("setting the welcome read deadline: %v", err)
	}
	_, payload, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("reading the welcome frame: %v", err)
	}
	var welcome wsEnvelope
	if err := json.Unmarshal(payload, &welcome); err != nil {
		t.Fatalf("decoding the welcome frame: %v", err)
	}
	if welcome.Event != "welcome" {
		t.Fatalf("first frame event = %q, want welcome", welcome.Event)
	}
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		t.Fatalf("clearing the welcome read deadline: %v", err)
	}

	return conn
}

func assertWSCloses(t *testing.T, conn *websocket.Conn, within time.Duration) {
	t.Helper()

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	select {
	case <-closed:
	case <-time.After(within):
		t.Fatalf("the live WebSocket stayed connected %v after the client lost its credential", within)
	}
}

func assertWSStaysOpen(t *testing.T, conn *websocket.Conn, within time.Duration) {
	t.Helper()

	if err := conn.SetReadDeadline(time.Now().Add(within)); err != nil {
		t.Fatalf("setting the read deadline: %v", err)
	}
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				return
			}
			t.Fatalf("the live WebSocket closed although the client must keep its connection: %v", err)
		}
	}
}

type liveAuthChannel struct {
	channel *NativeChannel
	gateway *AuthManager
	cfg     *config.NativeConfig
	dir     string
	wsURL   string
}

func newLiveAuthChannel(t *testing.T) *liveAuthChannel {
	t.Helper()
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())

	cfg := defaultTestCfg()
	dir := t.TempDir()

	channel := newLoopLifecycleChannel(t)
	gateway := openJSONBackendAuth(t, cfg, dir)
	channel.auth = gateway

	return &liveAuthChannel{
		channel: channel,
		gateway: gateway,
		cfg:     cfg,
		dir:     dir,
		wsURL:   serveNativeWS(t, channel),
	}
}

func (f *liveAuthChannel) start(t *testing.T, reconcileEvery time.Duration) {
	t.Helper()

	f.channel.authReconcileEvery = reconcileEvery
	ctx, cancel := context.WithCancel(context.Background())
	if err := f.channel.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = f.channel.Stop(context.Background())
	})
}

func TestPairWithPIN_JSONDropsCLIConnectionOfClientVanishedFromStore(t *testing.T) {
	f := newLiveAuthChannel(t)

	token, err := f.gateway.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
	}
	conn := dialNativeWS(t, f.wsURL, LocalCLIClientID, token)

	pending, err := f.gateway.GeneratePIN("cli-phone")
	if err != nil {
		t.Fatalf("GeneratePIN: %v", err)
	}

	peer := openJSONBackendAuth(t, f.cfg, f.dir)
	if err := peer.RemoveClient(LocalCLIClientID); err != nil {
		t.Fatalf("peer RemoveClient: %v", err)
	}
	if _, ok := f.gateway.GetClient(LocalCLIClientID); !ok {
		t.Fatal("precondition: the gateway must still hold the CLI client the peer removed from the store")
	}

	if _, _, _, err := f.gateway.PairWithPIN(pending.PIN, "cli-phone"); err != nil {
		t.Fatalf("PairWithPIN: %v", err)
	}
	if _, ok := f.gateway.GetClient(LocalCLIClientID); ok {
		t.Fatal("precondition: pairing reloads the store, so the removed CLI client must be gone from the gateway")
	}

	f.start(t, 20*time.Millisecond)

	assertWSCloses(t, conn, 5*time.Second)
}

func TestReload_SQLiteKeepsConnectionOfClientBehindMalformedRow(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "lele.db")

	channel := newLoopLifecycleChannel(t)
	gateway, gatewayStore := openServerAuthManager(t, tmpDir, dbPath)
	channel.auth = gateway
	wsURL := serveNativeWS(t, channel)

	cliToken, err := gateway.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
	}
	revoked, revokedToken, _ := pairClientOn(t, gateway, "revoked-phone")

	cliConn := dialNativeWS(t, wsURL, LocalCLIClientID, cliToken)
	revokedConn := dialNativeWS(t, wsURL, revoked.ClientID, revokedToken)

	if err := gatewayStore.NativeClients().SetClient(LocalCLIClientID, "{not-json"); err != nil {
		t.Fatalf("corrupting the local CLI row: %v", err)
	}
	if _, _, _, err := gateway.RefreshToken("no-such-refresh-token"); err == nil {
		t.Fatal("precondition: an unknown refresh token must be refused while reloading the store")
	}

	peer, peerStore := openCLIAuthManager(t, tmpDir, dbPath)
	defer peerStore.Close()
	if err := peer.RemoveClient(revoked.ClientID); err != nil {
		t.Fatalf("peer RemoveClient: %v", err)
	}

	channel.authReconcileEvery = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	if err := channel.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = channel.Stop(context.Background())
	})

	assertWSCloses(t, revokedConn, 5*time.Second)
	assertWSStaysOpen(t, cliConn, 300*time.Millisecond)
}
