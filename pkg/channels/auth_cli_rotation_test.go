package channels

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/store"
)

func containsClientID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func clientTokenHash(t *testing.T, am *AuthManager, clientID string) string {
	t.Helper()

	client, ok := am.GetClient(clientID)
	if !ok {
		t.Fatalf("client %s not in memory", clientID)
	}
	return client.TokenHash
}

func TestReconcileClientsWithStore_AdoptsRotatedCLICredentials(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "lele.db")

	gateway, gatewayStore := openServerAuthManager(t, tmpDir, dbPath)
	defer gatewayStore.Close()

	tokenA, err := gateway.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
	}
	unrelated, unrelatedToken, _ := pairClientOn(t, gateway, "unrelated-phone")
	if _, ok := gateway.ValidateToken(tokenA); !ok {
		t.Fatal("precondition: the gateway must serve the CLI token it registered")
	}

	cli, cliStore := openCLIAuthManager(t, tmpDir, dbPath)
	defer cliStore.Close()

	tokenB, err := cli.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("cli RegisterLocalCLIClient: %v", err)
	}
	if clientTokenHash(t, gateway, LocalCLIClientID) != hashToken(tokenA) {
		t.Fatal("precondition: the gateway map must still hold the rotated-out credential, " +
			"otherwise this test does not exercise the stale-snapshot path")
	}

	changed, err := gateway.reconcileClientsWithStore()
	if err != nil {
		t.Fatalf("reconcileClientsWithStore: %v", err)
	}
	if !containsClientID(changed, LocalCLIClientID) {
		t.Errorf("reconcile reported %v, want it to include %s: the gateway keeps serving the "+
			"rotated-out CLI credential and never drops its live connections", changed, LocalCLIClientID)
	}

	if clientTokenHash(t, gateway, LocalCLIClientID) != hashToken(tokenB) {
		t.Error("reconcile kept the stale CLI credential instead of adopting the rotated one")
	}
	if _, ok := gateway.ValidateToken(tokenA); ok {
		t.Error("the rotated-out CLI token still authenticates after a reconcile")
	}
	if client, ok := gateway.ValidateToken(tokenB); !ok {
		t.Error("the rotated CLI token is rejected by the gateway after a reconcile")
	} else if client.ClientID != LocalCLIClientID {
		t.Errorf("client_id = %q, want %q", client.ClientID, LocalCLIClientID)
	}

	if _, ok := gateway.ValidateToken(unrelatedToken); !ok {
		t.Errorf("reconcile broke the unrelated client %s", unrelated.ClientID)
	}
	if _, ok := gateway.GetClient(unrelated.ClientID); !ok {
		t.Errorf("reconcile dropped the unrelated client %s", unrelated.ClientID)
	}
}

func TestReconcileClientsWithStore_PreservesStateWhenNothingRotated(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "lele.db")

	gateway, gatewayStore := openServerAuthManager(t, tmpDir, dbPath)
	defer gatewayStore.Close()

	token, err := gateway.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
	}
	unrelated, unrelatedToken, _ := pairClientOn(t, gateway, "unrelated-phone")

	gateway.UpdateLastSeen(LocalCLIClientID)
	before, ok := gateway.GetClient(LocalCLIClientID)
	if !ok {
		t.Fatal("local CLI client missing from the gateway")
	}

	changed, err := gateway.reconcileClientsWithStore()
	if err != nil {
		t.Fatalf("reconcileClientsWithStore: %v", err)
	}
	if len(changed) != 0 {
		t.Errorf("reconcile reported %v on an unchanged store, want nothing", changed)
	}

	after, ok := gateway.GetClient(LocalCLIClientID)
	if !ok {
		t.Fatal("reconcile dropped the local CLI client whose row is still in the table")
	}
	if after.LastSeen.Before(before.LastSeen) {
		t.Errorf("reconcile rolled LastSeen back from %v to %v", before.LastSeen, after.LastSeen)
	}
	if after.TokenHash != before.TokenHash {
		t.Error("reconcile rewrote a client whose credentials did not change")
	}
	if _, ok := gateway.ValidateToken(token); !ok {
		t.Error("the unchanged CLI token stopped authenticating after a reconcile")
	}
	if _, ok := gateway.ValidateToken(unrelatedToken); !ok {
		t.Errorf("reconcile broke the unrelated client %s", unrelated.ClientID)
	}
}

func TestValidateToken_RejectsRotatedCLITokenBeforeReconcile(t *testing.T) {
	backends := []struct {
		name  string
		build func(t *testing.T, dir string) *AuthManager
	}{
		{
			name: "sqlite",
			build: func(t *testing.T, dir string) *AuthManager {
				am, _ := openServerAuthManager(t, dir, filepath.Join(dir, "lele.db"))
				return am
			},
		},
		{
			name:  "json",
			build: func(t *testing.T, dir string) *AuthManager { return openJSONBackendAuth(t, defaultTestCfg(), dir) },
		},
	}

	for _, backend := range backends {
		t.Run(backend.name, func(t *testing.T) {
			t.Setenv("LELE_CONFIG_DIR", t.TempDir())
			dir := t.TempDir()

			gateway := backend.build(t, dir)
			tokenA, err := gateway.RegisterLocalCLIClient()
			if err != nil {
				t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
			}
			if _, ok := gateway.ValidateToken(tokenA); !ok {
				t.Fatal("precondition: the gateway must serve the CLI token it registered")
			}

			rotator := backend.build(t, dir)
			tokenB, err := rotator.RegisterLocalCLIClient()
			if err != nil {
				t.Fatalf("rotator RegisterLocalCLIClient: %v", err)
			}

			if _, ok := gateway.ValidateToken(tokenA); ok {
				t.Error("the running gateway still authenticates the rotated-out CLI token: " +
					"a cache hit for the local CLI client is served without noticing the rotation")
			}
			if client, ok := gateway.ValidateToken(tokenB); !ok {
				t.Error("the running gateway rejects the rotated CLI token")
			} else if client.ClientID != LocalCLIClientID {
				t.Errorf("client_id = %q, want %q", client.ClientID, LocalCLIClientID)
			}
		})
	}
}

func TestNativeReconcileLoop_DropsConnectionOfRotatedCLIClient(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "lele.db")

	channel := newLoopLifecycleChannel(t)
	gateway, gatewayStore := openServerAuthManager(t, tmpDir, dbPath)
	defer gatewayStore.Close()
	channel.auth = gateway
	channel.authReconcileEvery = 5 * time.Millisecond

	tokenA, err := gateway.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
	}
	infoA, ok := gateway.ValidateToken(tokenA)
	if !ok {
		t.Fatal("precondition: the gateway must serve the CLI token it registered")
	}

	if err := channel.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { channel.Stop(context.Background()) })

	conn := newWSClient("conn-cli", nil, infoA, "native:sess-cli")
	if !channel.addWSClient(conn) {
		t.Fatal("test fixture: the channel refused the CLI connection")
	}

	cli, cliStore := openCLIAuthManager(t, tmpDir, dbPath)
	defer cliStore.Close()
	if _, err := cli.RegisterLocalCLIClient(); err != nil {
		t.Fatalf("cli RegisterLocalCLIClient: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		channel.mu.RLock()
		_, stillConnected := channel.wsClients[conn.ID]
		channel.mu.RUnlock()
		if !stillConnected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the CLI connection survived the rotation: a gateway that keeps a rotated-out " +
				"client connected never revokes it, which is the CWE-613 finding")
		}
		time.Sleep(2 * time.Millisecond)
	}

	if !conn.doneClosed() {
		t.Error("the rotated client's WebSocket was unregistered without closing done: " +
			"its write loop would linger")
	}
}

func TestValidateToken_RejectsLocalCLITokenWhenFreshnessCannotBeConfirmed(t *testing.T) {
	brokenStores := []struct {
		name   string
		damage func(t *testing.T, s *store.Store)
	}{
		{
			name: "corrupt persisted row",
			damage: func(t *testing.T, s *store.Store) {
				if err := s.NativeClients().SetClient(LocalCLIClientID, "{not-json"); err != nil {
					t.Fatalf("corrupting the local CLI row: %v", err)
				}
			},
		},
		{
			name: "unreadable store",
			damage: func(t *testing.T, s *store.Store) {
				if err := s.Close(); err != nil {
					t.Fatalf("closing the store: %v", err)
				}
			},
		},
	}

	for _, broken := range brokenStores {
		t.Run(broken.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			dbPath := filepath.Join(tmpDir, "lele.db")

			gateway, gatewayStore := openServerAuthManager(t, tmpDir, dbPath)
			tokenA, err := gateway.RegisterLocalCLIClient()
			if err != nil {
				t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
			}

			broken.damage(t, gatewayStore)

			if client, ok := gateway.ValidateToken(tokenA); ok {
				t.Errorf("ValidateToken accepted %+v while the persisted local CLI row could not be "+
					"confirmed: an unreadable credential must never be trusted", client)
			}
		})
	}
}

func TestValidateToken_StaleRefreshPreservesUnrelatedClientState(t *testing.T) {
	backends := []struct {
		name  string
		build func(t *testing.T, dir, dbPath string) (gateway, rotator *AuthManager)
	}{
		{
			name: "sqlite",
			build: func(t *testing.T, dir, dbPath string) (*AuthManager, *AuthManager) {
				gateway, gatewayStore := openServerAuthManager(t, dir, dbPath)
				t.Cleanup(func() { gatewayStore.Close() })
				rotator, rotatorStore := openCLIAuthManager(t, dir, dbPath)
				t.Cleanup(func() { rotatorStore.Close() })
				return gateway, rotator
			},
		},
		{
			name: "json",
			build: func(t *testing.T, dir, dbPath string) (*AuthManager, *AuthManager) {
				return openJSONBackendAuth(t, defaultTestCfg(), dir),
					openJSONBackendAuth(t, defaultTestCfg(), dir)
			},
		},
	}

	for _, backend := range backends {
		t.Run(backend.name, func(t *testing.T) {
			t.Setenv("LELE_CONFIG_DIR", t.TempDir())
			tmpDir := t.TempDir()
			dbPath := filepath.Join(tmpDir, "lele.db")

			gateway, rotator := backend.build(t, tmpDir, dbPath)

			tokenA, err := gateway.RegisterLocalCLIClient()
			if err != nil {
				t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
			}
			unrelated, unrelatedToken, _ := pairClientOn(t, gateway, "unrelated-phone")

			const memoryOnlyID = "memory-only-client"
			gateway.putForTest(t, memoryOnlyID, &ClientInfo{
				TokenHash:   hashToken("memory-only-token"),
				RefreshHash: hashToken("memory-only-refresh"),
				DeviceName:  "Memory Only",
				Created:     time.Now(),
				Expires:     time.Now().Add(time.Hour),
				LastSeen:    time.Now(),
			})

			gateway.UpdateLastSeen(unrelated.ClientID)
			before, ok := gateway.GetClient(unrelated.ClientID)
			if !ok {
				t.Fatalf("unrelated client %s missing from the gateway", unrelated.ClientID)
			}

			if clientTokenHash(t, gateway, LocalCLIClientID) != hashToken(tokenA) {
				t.Fatal("precondition: the gateway must still hold the credential it registered, " +
					"otherwise this test does not exercise the stale-credential path")
			}

			tokenB, err := rotator.RegisterLocalCLIClient()
			if err != nil {
				t.Fatalf("rotator RegisterLocalCLIClient: %v", err)
			}

			client, ok := gateway.ValidateToken(tokenB)
			if !ok {
				t.Fatal("the gateway rejected the rotated local CLI credential")
			}
			if client.ClientID != LocalCLIClientID {
				t.Errorf("client_id = %q, want %q", client.ClientID, LocalCLIClientID)
			}

			if _, ok := gateway.GetClient(memoryOnlyID); !ok {
				t.Error("the stale-credential refresh rebuilt the whole store and dropped a client " +
					"that exists only in this process")
			}
			after, ok := gateway.GetClient(unrelated.ClientID)
			if !ok {
				t.Fatalf("the stale-credential refresh dropped the unrelated client %s", unrelated.ClientID)
			}
			if after.LastSeen.Before(before.LastSeen) {
				t.Errorf("the stale-credential refresh rolled LastSeen back from %v to %v",
					before.LastSeen, after.LastSeen)
			}
			if _, ok := gateway.ValidateToken(unrelatedToken); !ok {
				t.Errorf("the stale-credential refresh broke the unrelated client %s", unrelated.ClientID)
			}
		})
	}
}

func TestReconcileClientsWithStore_DropsConnectionRotatedBeforeReconcile(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "lele.db")

	channel := newLoopLifecycleChannel(t)
	gateway, gatewayStore := openServerAuthManager(t, tmpDir, dbPath)
	defer gatewayStore.Close()
	channel.auth = gateway

	tokenA, err := gateway.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
	}
	if clientTokenHash(t, gateway, LocalCLIClientID) != hashToken(tokenA) {
		t.Fatal("precondition: the gateway must serve the CLI credential it registered")
	}
	infoA, ok := gateway.GetClient(LocalCLIClientID)
	if !ok {
		t.Fatal("the registered local CLI client is missing from the gateway")
	}

	conn := newWSClient("conn-cli", nil, infoA, "native:sess-cli")
	if !channel.addWSClient(conn) {
		t.Fatal("test fixture: the channel refused the CLI connection")
	}

	cli, cliStore := openCLIAuthManager(t, tmpDir, dbPath)
	defer cliStore.Close()
	tokenB, err := cli.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("cli RegisterLocalCLIClient: %v", err)
	}

	if _, ok := gateway.ValidateToken(tokenB); !ok {
		t.Fatal("the gateway rejected the rotated local CLI credential")
	}
	if clientTokenHash(t, gateway, LocalCLIClientID) != hashToken(tokenB) {
		t.Fatal("precondition: validation must already have adopted the rotated credential, " +
			"otherwise this test does not exercise the pending revocation path")
	}

	revoked, err := gateway.reconcileClientsWithStore()
	if err != nil {
		t.Fatalf("reconcileClientsWithStore: %v", err)
	}
	if !containsClientID(revoked, LocalCLIClientID) {
		t.Fatalf("reconcile reported %v after validation had adopted the rotation, want it to "+
			"include %s: the connection authenticated with the rotated-out credential stays "+
			"connected", revoked, LocalCLIClientID)
	}

	channel.dropClientsForAuth(revoked)

	channel.mu.RLock()
	_, stillConnected := channel.wsClients[conn.ID]
	channel.mu.RUnlock()
	if stillConnected {
		t.Error("the connection authenticated with the rotated-out credential survived the reconcile")
	}
	if !conn.doneClosed() {
		t.Error("the rotated client's WebSocket was unregistered without closing done: " +
			"its write loop would linger")
	}

	settled, err := gateway.reconcileClientsWithStore()
	if err != nil {
		t.Fatalf("second reconcileClientsWithStore: %v", err)
	}
	if len(settled) != 0 {
		t.Errorf("reconcile reported %v again, want nothing: a reported revocation must not be "+
			"reported forever", settled)
	}
}
