package channels

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"github.com/xilistudios/lele/pkg/providers"
)

func pairNativeTestClient(t *testing.T, ts *nativeTestServer, deviceName string) (clientID, token string) {
	t.Helper()

	pending, err := ts.channel.auth.GeneratePIN(deviceName)
	if err != nil {
		t.Fatalf("GeneratePIN() error = %v", err)
	}

	client, token, _, err := ts.channel.auth.PairWithPIN(pending.PIN, deviceName)
	if err != nil {
		t.Fatalf("PairWithPIN() error = %v", err)
	}

	return client.ClientID, token
}

func nativeAuthedRequest(t *testing.T, method, requestURL, token string, body []byte) *http.Response {
	t.Helper()

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}

	req, err := http.NewRequest(method, requestURL, reader)
	if err != nil {
		t.Fatalf("NewRequest() error = %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	return resp
}

func clientSessionKeys(t *testing.T, ts *nativeTestServer, clientID string) []string {
	t.Helper()

	client, ok := ts.channel.auth.GetClient(clientID)
	if !ok {
		t.Fatalf("client %q not found", clientID)
	}
	return client.SessionKeys
}

func containsKey(keys []string, key string) bool {
	for _, candidate := range keys {
		if candidate == key {
			return true
		}
	}
	return false
}

func TestValidateSessionOwnership_AllowsAnyKnownClient(t *testing.T) {
	ts := newNativeTestServer(t)
	clientB, _ := pairNativeTestClient(t, ts, "Second Device")

	ownedKey := "native:" + ts.clientID + ":owned"
	ts.channel.auth.TrackSessionKey(ts.clientID, ownedKey)

	cases := []struct {
		name       string
		clientID   string
		sessionKey string
		want       bool
	}{
		{"owner_reaches_tracked_key", ts.clientID, ownedKey, true},
		{"foreign_client_reaches_tracked_key", clientB, ownedKey, true},
		{"owner_reaches_default_key", ts.clientID, ts.clientID, true},
		{"foreign_client_reaches_default_key", clientB, ts.clientID, true},
		{"untracked_key_reached_by_owner", ts.clientID, "untracked-session", true},
		{"untracked_key_reached_by_foreign_client", clientB, "untracked-session", true},
		{"system_key_reached_by_foreign_client", clientB, "heartbeat", true},
		{"subagent_key_reached_by_foreign_client", clientB, ownedKey + ":subagent-1", true},
		{"unknown_client_rejected", "not-a-paired-client", ownedKey, false},
		{"empty_client_rejected", "", ownedKey, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ts.channel.validateSessionOwnership(tc.clientID, tc.sessionKey); got != tc.want {
				t.Fatalf("validateSessionOwnership(%q, %q) = %v, want %v", tc.clientID, tc.sessionKey, got, tc.want)
			}
		})
	}

	t.Run("revoked_client_rejected", func(t *testing.T) {
		if err := ts.channel.auth.RemoveClient(clientB); err != nil {
			t.Fatalf("RemoveClient() error = %v", err)
		}
		if ts.channel.validateSessionOwnership(clientB, ownedKey) {
			t.Fatal("revoked client still passed the session gate")
		}
	})

	t.Run("missing_auth_rejected", func(t *testing.T) {
		channel := &NativeChannel{}
		if channel.validateSessionOwnership(ts.clientID, ownedKey) {
			t.Fatal("channel without an AuthManager admitted a client")
		}
	})
}

func TestNativeChannelRejectsUnauthenticatedAndRevokedCallers(t *testing.T) {
	ts := newNativeTestServer(t)
	clientB, tokenB := pairNativeTestClient(t, ts, "Second Device")

	ownedKey := "native:" + ts.clientID + ":a-only"
	ts.channel.auth.TrackSessionKey(ts.clientID, ownedKey)
	ts.loop.histories[ownedKey] = []providers.Message{{Role: "user", Content: "hi"}}

	historyURL := ts.server.URL + "/api/v1/chat/sessions/" + url.PathEscape(ownedKey) + "/history"

	unknown := nativeAuthedRequest(t, http.MethodGet, historyURL, "not-a-real-token", nil)
	defer unknown.Body.Close()
	if unknown.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unknown token status = %d, want %d", unknown.StatusCode, http.StatusUnauthorized)
	}

	paired := nativeAuthedRequest(t, http.MethodGet, historyURL, tokenB, nil)
	defer paired.Body.Close()
	if paired.StatusCode != http.StatusOK {
		t.Fatalf("paired client status = %d, want %d", paired.StatusCode, http.StatusOK)
	}

	if err := ts.channel.auth.RemoveClient(clientB); err != nil {
		t.Fatalf("RemoveClient() error = %v", err)
	}

	revoked := nativeAuthedRequest(t, http.MethodGet, historyURL, tokenB, nil)
	defer revoked.Body.Close()
	if revoked.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked client status = %d, want %d", revoked.StatusCode, http.StatusUnauthorized)
	}
}

func TestNativeChannelChatSessionsCoverEverySession(t *testing.T) {
	ts := newNativeTestServer(t)
	clientB, _ := pairNativeTestClient(t, ts, "Second Device")

	ownedKey := "native:" + ts.clientID + ":a-only"
	foreignKey := "native:" + clientB + ":b-only"
	ts.channel.auth.TrackSessionKey(ts.clientID, ownedKey)
	ts.channel.auth.TrackSessionKey(clientB, foreignKey)

	for _, key := range []string{ownedKey, foreignKey, "heartbeat", "cron-1"} {
		ts.loop.histories[key] = []providers.Message{{Role: "user", Content: "hi"}}
	}

	listKeys := func(t *testing.T, query string) map[string]bool {
		t.Helper()
		resp := nativeAuthedRequest(t, http.MethodGet, ts.server.URL+"/api/v1/chat/sessions"+query, ts.token, nil)
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
		}

		var payload ChatSessionsResponse
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			t.Fatalf("Decode() error = %v", err)
		}

		keys := make(map[string]bool, len(payload.Sessions))
		for _, session := range payload.Sessions {
			keys[session.Key] = true
		}
		return keys
	}

	t.Run("default_listing_shows_the_caller_subscriptions", func(t *testing.T) {
		keys := listKeys(t, "")
		if !keys[ownedKey] {
			t.Fatalf("caller's own session %q missing from %v", ownedKey, keys)
		}
		if keys["heartbeat"] || keys["cron-1"] {
			t.Fatalf("system sessions leaked into the default listing: %v", keys)
		}
	})

	t.Run("include_system_lists_every_session", func(t *testing.T) {
		keys := listKeys(t, "?include_system=true")
		for _, key := range []string{ownedKey, foreignKey, "heartbeat", "cron-1"} {
			if !keys[key] {
				t.Fatalf("session %q missing from the system listing: %v", key, keys)
			}
		}
	})
}

func TestNativeChannelChatSendReachesForeignSession(t *testing.T) {
	ts := newNativeTestServer(t)
	clientB, tokenB := pairNativeTestClient(t, ts, "Second Device")

	foreignKey := "native:" + ts.clientID + ":a-only"
	ts.channel.auth.TrackSessionKey(ts.clientID, foreignKey)

	body, _ := json.Marshal(ChatSendRequest{SessionKey: foreignKey, Content: "hello from another device"})
	resp := nativeAuthedRequest(t, http.MethodPost, ts.server.URL+"/api/v1/chat/send", tokenB, body)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusCreated)
	}

	if keys := clientSessionKeys(t, ts, clientB); !containsKey(keys, foreignKey) {
		t.Fatalf("send to %q did not subscribe the caller: %v", foreignKey, keys)
	}
}

func TestNativeChannelWSSubscribeReachesForeignSession(t *testing.T) {
	ts := newNativeTestServer(t)
	clientB, tokenB := pairNativeTestClient(t, ts, "Second Device")

	foreignKey := "native:" + ts.clientID + ":a-only"
	ts.channel.auth.TrackSessionKey(ts.clientID, foreignKey)

	wsURL := "ws" + strings.TrimPrefix(ts.server.URL, "http") + "/api/v1/ws?token=" + url.QueryEscape(tokenB)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer conn.Close()

	if welcome := readWSMessage(t, conn); welcome.Event != "welcome" {
		t.Fatalf("first event = %q, want welcome", welcome.Event)
	}

	if err := conn.WriteJSON(map[string]interface{}{
		"event": "subscribe",
		"data":  map[string]interface{}{"session_key": foreignKey},
	}); err != nil {
		t.Fatalf("WriteJSON() error = %v", err)
	}

	event := readWSMessage(t, conn)
	if event.Event != "subscribe.ack" {
		t.Fatalf("event = %q, want subscribe.ack", event.Event)
	}

	if keys := clientSessionKeys(t, ts, clientB); !containsKey(keys, foreignKey) {
		t.Fatalf("subscribe to %q did not subscribe the caller: %v", foreignKey, keys)
	}
}

func TestNativeChannelSubagentHistoryOpenToAnyClient(t *testing.T) {
	ts := newNativeTestServer(t)
	_, tokenB := pairNativeTestClient(t, ts, "Second Device")

	parentKey := "native:" + ts.clientID + ":uuid-test-session"
	ts.channel.auth.TrackSessionKey(ts.clientID, parentKey)

	subagentKey := parentKey + ":subagent-1"
	ts.loop.histories[subagentKey] = []providers.Message{
		{Role: "user", Content: "Subagent task"},
	}
	ts.loop.subagentParents[subagentKey] = parentKey

	historyURL := ts.server.URL + "/api/v1/chat/sessions/" + url.PathEscape(parentKey) + "/history/subagent-1"

	for name, token := range map[string]string{"other_device": tokenB, "owner": ts.token} {
		resp := nativeAuthedRequest(t, http.MethodGet, historyURL, token, nil)
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			t.Fatalf("%s status = %d, want %d", name, resp.StatusCode, http.StatusOK)
		}
		resp.Body.Close()
	}
}

func TestNativeChannelDeleteUntracksOnlyCaller(t *testing.T) {
	ts := newNativeTestServer(t)
	clientB, _ := pairNativeTestClient(t, ts, "Second Device")

	sharedKey := "shared-session"
	ts.channel.auth.TrackSessionKey(ts.clientID, sharedKey)
	ts.channel.auth.TrackSessionKey(clientB, sharedKey)

	resp := nativeAuthedRequest(t, http.MethodDelete, ts.server.URL+"/api/v1/chat/sessions/"+url.PathEscape(sharedKey)+"/", ts.token, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	if keys := clientSessionKeys(t, ts, ts.clientID); containsKey(keys, sharedKey) {
		t.Fatalf("delete did not untrack %q from the caller: %v", sharedKey, keys)
	}
	if keys := clientSessionKeys(t, ts, clientB); !containsKey(keys, sharedKey) {
		t.Fatalf("delete untracked %q from another client: %v", sharedKey, keys)
	}
}

func TestNativeChannelSystemSessionsVisibleToAllClients(t *testing.T) {
	ts := newNativeTestServer(t)
	_, tokenB := pairNativeTestClient(t, ts, "Second Device")

	for _, key := range []string{"heartbeat", "cron-1", "cron-spawn-1"} {
		t.Run(key, func(t *testing.T) {
			ts.loop.histories[key] = []providers.Message{{Role: "user", Content: "automation"}}

			resp := nativeAuthedRequest(t, http.MethodGet, ts.server.URL+"/api/v1/chat/sessions/"+url.PathEscape(key)+"/history", tokenB, nil)
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want %d for system session %q", resp.StatusCode, http.StatusOK, key)
			}
		})
	}
}

func TestNativeChannelSessionListingsExposeEverySession(t *testing.T) {
	ts := newNativeTestServer(t)
	clientB, _ := pairNativeTestClient(t, ts, "Second Device")

	ownedKey := "native:" + ts.clientID + ":a-only"
	foreignKey := "native:" + clientB + ":b-only"
	ts.channel.auth.TrackSessionKey(ts.clientID, ownedKey)
	ts.channel.auth.TrackSessionKey(clientB, foreignKey)

	ts.loop.histories[ownedKey] = []providers.Message{{Role: "user", Content: "hi"}}
	ts.loop.histories[foreignKey] = []providers.Message{{Role: "user", Content: "hi"}}
	ts.loop.histories["heartbeat"] = []providers.Message{{Role: "user", Content: "hi"}}

	for _, tc := range []struct {
		query    string
		want     []string
		unwanted []string
	}{
		{"", []string{ownedKey}, []string{"heartbeat"}},
		{"?include_system=true", []string{ownedKey, foreignKey, "heartbeat"}, nil},
		{"?kind=chat", []string{ownedKey, foreignKey}, nil},
	} {
		t.Run(tc.query, func(t *testing.T) {
			resp := nativeAuthedRequest(t, http.MethodGet, ts.server.URL+"/api/v1/chat/sessions/meta"+tc.query, ts.token, nil)
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
			}

			var payload ChatSessionsResponse
			if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
				t.Fatalf("Decode() error = %v", err)
			}

			keys := make(map[string]bool, len(payload.Sessions))
			for _, session := range payload.Sessions {
				keys[session.Key] = true
			}

			for _, key := range tc.want {
				if !keys[key] {
					t.Fatalf("session %q missing from meta listing %v", key, keys)
				}
			}
			for _, key := range tc.unwanted {
				if keys[key] {
					t.Fatalf("meta listing = %v, must not contain %q", keys, key)
				}
			}
		})
	}
}
