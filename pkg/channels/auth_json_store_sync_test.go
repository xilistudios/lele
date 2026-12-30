package channels

import (
	"fmt"
	"os"
	"sync"
	"testing"
)

func TestJSONSave_DoesNotRestoreRotatedCLIToken(t *testing.T) {
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())
	cfg := defaultTestCfg()
	dir := t.TempDir()

	gateway := openJSONBackendAuth(t, cfg, dir)
	tokenA, err := gateway.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
	}
	unrelated, unrelatedToken, _ := pairClientOn(t, gateway, "gateway-phone")

	cli := openJSONBackendAuth(t, cfg, dir)
	tokenB, err := cli.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("cli RegisterLocalCLIClient: %v", err)
	}
	peer, peerToken, _ := pairClientOn(t, cli, "cli-phone")

	if clientTokenHash(t, gateway, LocalCLIClientID) != hashToken(tokenA) {
		t.Fatal("precondition: the gateway must still hold the rotated-out CLI credential")
	}

	gateway.TrackSessionKey(unrelated.ClientID, "native:chat-after-rotation")

	reader := openJSONBackendAuth(t, cfg, dir)
	if got := clientTokenHash(t, reader, LocalCLIClientID); got != hashToken(tokenB) {
		t.Errorf("persisted local CLI credential = %q, want the rotated-in one: the gateway save "+
			"wrote the rotated-out credential back over the one another process persisted", got)
	}
	if got := clientTokenHash(t, gateway, LocalCLIClientID); got != hashToken(tokenB) {
		t.Errorf("the saving gateway holds %q, want the rotated-in CLI credential: the save must "+
			"adopt a credential superseded by the persisted record", got)
	}
	if _, ok := gateway.ValidateToken(tokenA); ok {
		t.Error("the rotated-out CLI token still authenticates on the saving gateway")
	}
	if _, ok := gateway.ValidateToken(tokenB); !ok {
		t.Error("the rotated-in CLI token is rejected by the saving gateway")
	}
	if _, ok := gateway.ValidateToken(unrelatedToken); !ok {
		t.Errorf("the save broke the gateway's own client %s", unrelated.ClientID)
	}
	if _, ok := gateway.GetClient(peer.ClientID); !ok {
		t.Errorf("the save dropped the client %s that another process persisted", peer.ClientID)
	}
	if _, ok := reader.ValidateToken(peerToken); !ok {
		t.Errorf("the client %s persisted by another process is missing from the store", peer.ClientID)
	}
	kept, ok := reader.GetClient(unrelated.ClientID)
	if !ok {
		t.Fatalf("the store lost the unrelated client %s", unrelated.ClientID)
	}
	if !containsSessionKey(kept.SessionKeys, "native:chat-after-rotation") {
		t.Errorf("the tracked session key is missing from the persisted client %s: %v",
			unrelated.ClientID, kept.SessionKeys)
	}
}

func containsSessionKey(keys []string, want string) bool {
	for _, key := range keys {
		if key == want {
			return true
		}
	}
	return false
}

func TestJSONSave_ConcurrentManagersKeepStoreConsistent(t *testing.T) {
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())
	cfg := defaultTestCfg()
	dir := t.TempDir()

	first := openJSONBackendAuth(t, cfg, dir)
	tokenA, err := first.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("first RegisterLocalCLIClient: %v", err)
	}
	shared, _, _ := pairClientOn(t, first, "shared-phone")

	second := openJSONBackendAuth(t, cfg, dir)
	tokenB, err := second.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("second RegisterLocalCLIClient: %v", err)
	}

	managers := []*AuthManager{first, second}
	var wg sync.WaitGroup
	for round := 0; round < 4; round++ {
		for index, manager := range managers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for attempt := 0; attempt < 3; attempt++ {
					manager.TrackSessionKey(shared.ClientID, fmt.Sprintf("native:contended-%d-%d-%d", index, round, attempt))
				}
			}()
		}
	}
	wg.Wait()

	reader := openJSONBackendAuth(t, cfg, dir)
	if got := clientTokenHash(t, reader, LocalCLIClientID); got != hashToken(tokenB) {
		t.Errorf("persisted local CLI credential = %q, want the rotated-in one after concurrent saves", got)
	}
	if _, ok := reader.ValidateToken(tokenA); ok {
		t.Error("the rotated-out CLI token came back after concurrent saves")
	}
	if _, ok := reader.ValidateToken(tokenB); !ok {
		t.Error("the rotated-in CLI token was lost by concurrent saves")
	}
	if _, ok := reader.GetClient(shared.ClientID); !ok {
		t.Errorf("the shared client %s disappeared from the store", shared.ClientID)
	}
}

func TestReconcileClientsWithStore_JSONDropsConnectionRotatedByAnotherProcess(t *testing.T) {
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())
	cfg := defaultTestCfg()
	dir := t.TempDir()

	channel := newLoopLifecycleChannel(t)
	gateway := openJSONBackendAuth(t, cfg, dir)
	channel.auth = gateway

	tokenA, err := gateway.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
	}
	infoA, ok := gateway.GetClient(LocalCLIClientID)
	if !ok {
		t.Fatal("the registered local CLI client is missing from the gateway")
	}

	conn := newWSClient("conn-cli", nil, infoA, "native:sess-cli")
	if !channel.addWSClient(conn) {
		t.Fatal("test fixture: the channel refused the CLI connection")
	}

	cli := openJSONBackendAuth(t, cfg, dir)
	tokenB, err := cli.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("cli RegisterLocalCLIClient: %v", err)
	}

	if clientTokenHash(t, gateway, LocalCLIClientID) != hashToken(tokenA) {
		t.Fatal("precondition: the gateway must still hold the rotated-out credential, otherwise " +
			"this test does not exercise the stale-snapshot path")
	}

	revoked, err := gateway.reconcileClientsWithStore()
	if err != nil {
		t.Fatalf("reconcileClientsWithStore: %v", err)
	}
	if !containsClientID(revoked, LocalCLIClientID) {
		t.Errorf("reconcile reported %v, want it to include %s: the gateway keeps serving the "+
			"rotated-out CLI credential and never drops its live connections", revoked, LocalCLIClientID)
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
	if got := clientTokenHash(t, gateway, LocalCLIClientID); got != hashToken(tokenB) {
		t.Errorf("reconcile holds %q, want the rotated-in CLI credential", got)
	}
	if _, ok := gateway.ValidateToken(tokenA); ok {
		t.Error("the rotated-out CLI token still authenticates after a reconcile")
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

func TestReconcileClientsWithStore_JSONCorruptStoreStillDrainsPendingRevocations(t *testing.T) {
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())
	cfg := defaultTestCfg()
	dir := t.TempDir()

	gateway := openJSONBackendAuth(t, cfg, dir)
	if _, err := gateway.RegisterLocalCLIClient(); err != nil {
		t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
	}
	unrelated, _, _ := pairClientOn(t, gateway, "unrelated-phone")

	cli := openJSONBackendAuth(t, cfg, dir)
	if _, err := cli.RegisterLocalCLIClient(); err != nil {
		t.Fatalf("cli RegisterLocalCLIClient: %v", err)
	}

	gateway.TrackSessionKey(unrelated.ClientID, "native:chat-1")

	gateway.mu.RLock()
	_, queued := gateway.pendingRevocations[LocalCLIClientID]
	gateway.mu.RUnlock()
	if !queued {
		t.Fatal("precondition: adopting the rotated credential must queue a revocation")
	}

	if err := os.WriteFile(gateway.storePath, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("corrupting the JSON store: %v", err)
	}

	drained, err := gateway.reconcileClientsWithStore()
	if err != nil {
		t.Fatalf("reconcileClientsWithStore: %v", err)
	}
	if !containsClientID(drained, LocalCLIClientID) {
		t.Errorf("reconcile reported %v, want the queued %s: an unreadable store must not block "+
			"the revocation drain", drained, LocalCLIClientID)
	}

	settled, err := gateway.reconcileClientsWithStore()
	if err != nil {
		t.Fatalf("second reconcileClientsWithStore: %v", err)
	}
	if len(settled) != 0 {
		t.Errorf("reconcile reported %v again, want nothing", settled)
	}
}

func TestReconcileClientsWithStore_JSONDropsLocalCLIClientRemovedByAnotherProcess(t *testing.T) {
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())
	cfg := defaultTestCfg()
	dir := t.TempDir()

	gateway := openJSONBackendAuth(t, cfg, dir)
	tokenA, err := gateway.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("gateway RegisterLocalCLIClient: %v", err)
	}

	cli := openJSONBackendAuth(t, cfg, dir)
	if err := cli.RemoveClient(LocalCLIClientID); err != nil {
		t.Fatalf("cli RemoveClient: %v", err)
	}
	reader := openJSONBackendAuth(t, cfg, dir)
	if _, persisted := reader.GetClient(LocalCLIClientID); persisted {
		t.Fatal("precondition: the removal did not reach the persisted store")
	}
	if _, ok := gateway.GetClient(LocalCLIClientID); !ok {
		t.Fatal("precondition: the gateway must still hold the removed CLI client")
	}

	dropped, err := gateway.reconcileClientsWithStore()
	if err != nil {
		t.Fatalf("reconcileClientsWithStore: %v", err)
	}
	if !containsClientID(dropped, LocalCLIClientID) {
		t.Errorf("reconcile reported %v, want it to include %s: the gateway keeps serving a "+
			"credential another process removed", dropped, LocalCLIClientID)
	}
	if _, ok := gateway.GetClient(LocalCLIClientID); ok {
		t.Error("reconcile kept the removed CLI client in memory")
	}
	if _, ok := gateway.ValidateToken(tokenA); ok {
		t.Error("the token of the removed CLI client still authenticates after a reconcile")
	}
}
