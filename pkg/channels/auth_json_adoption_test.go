package channels

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRotationSupersedes_CreationOrderDecidesAdoption(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		memory    *ClientInfo
		persisted *ClientInfo
		want      bool
	}{
		{
			name:      "newer persisted registration wins over a later in-memory rotation",
			memory:    &ClientInfo{Created: base, RotatedAt: base.Add(time.Hour)},
			persisted: &ClientInfo{Created: base.Add(time.Minute)},
			want:      true,
		},
		{
			name:      "older persisted registration loses even with a later rotation",
			memory:    &ClientInfo{Created: base.Add(time.Minute)},
			persisted: &ClientInfo{Created: base, RotatedAt: base.Add(2 * time.Hour)},
			want:      false,
		},
		{
			name:      "same registration rotated later on disk wins",
			memory:    &ClientInfo{Created: base, RotatedAt: base.Add(time.Minute)},
			persisted: &ClientInfo{Created: base, RotatedAt: base.Add(time.Hour)},
			want:      true,
		},
		{
			name:      "same registration with an older persisted rotation loses",
			memory:    &ClientInfo{Created: base, RotatedAt: base.Add(time.Hour)},
			persisted: &ClientInfo{Created: base, RotatedAt: base.Add(time.Minute)},
			want:      false,
		},
		{
			name:      "same registration with no persisted rotation loses",
			memory:    &ClientInfo{Created: base},
			persisted: &ClientInfo{Created: base},
			want:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rotationSupersedes(tt.memory, tt.persisted); got != tt.want {
				t.Errorf("rotationSupersedes = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRegisterDesktopClient_SurvivesStoreAdoptionAfterRefresh(t *testing.T) {
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())
	cfg := defaultTestCfg()
	dir := t.TempDir()

	gateway := openJSONBackendAuth(t, cfg, dir)
	if err := gateway.RegisterDesktopClient("desktop-token-a", "desktop-refresh-a"); err != nil {
		t.Fatalf("first RegisterDesktopClient: %v", err)
	}
	_, refreshedToken, _, err := gateway.RefreshToken("desktop-refresh-a")
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}

	persisted := openJSONBackendAuth(t, cfg, dir)
	rotated, ok := persisted.GetClient(DesktopClientID)
	if !ok {
		t.Fatal("precondition: the desktop client must be persisted before the second registration")
	}
	if rotated.RotatedAt.IsZero() {
		t.Fatal("precondition: the refresh must leave a rotation in the persisted record, " +
			"otherwise this test does not exercise the stale-rotation adoption path")
	}

	if err := gateway.RegisterDesktopClient("desktop-token-b", "desktop-refresh-b"); err != nil {
		t.Fatalf("second RegisterDesktopClient: %v", err)
	}

	if _, ok := gateway.ValidateToken("desktop-token-b"); !ok {
		t.Error("the freshly registered desktop token is rejected: the save adopted the older " +
			"persisted registration over the credentials RegisterDesktopClient just handed out")
	}
	if _, ok := gateway.ValidateToken(refreshedToken); ok {
		t.Error("the desktop token rotated before the fresh registration still authenticates")
	}

	restarted := openJSONBackendAuth(t, cfg, dir)
	if _, ok := restarted.ValidateToken("desktop-token-b"); !ok {
		t.Error("a restarted gateway rejects the fresh desktop registration: the rotated-out " +
			"record was written over it in the store file")
	}
	if _, ok := restarted.ValidateToken(refreshedToken); ok {
		t.Error("a restarted gateway still authenticates the pre-registration desktop token")
	}
}

func rotateCLIClientForTest(t *testing.T, am *AuthManager) string {
	t.Helper()

	am.mu.Lock()
	defer am.mu.Unlock()

	client, ok := am.store.Clients[LocalCLIClientID]
	if !ok {
		t.Fatal("the local CLI client is not in memory")
	}
	_, token, _, err := am.rotateClientLocked(LocalCLIClientID, client)
	if err != nil {
		t.Fatalf("rotateClientLocked: %v", err)
	}
	return token
}

func TestRegisterLocalCLIClient_SurvivesStoreAdoptionAfterRotation(t *testing.T) {
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())
	cfg := defaultTestCfg()
	dir := t.TempDir()

	gateway := openJSONBackendAuth(t, cfg, dir)
	tokenA, err := gateway.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("first RegisterLocalCLIClient: %v", err)
	}
	rotatedToken := rotateCLIClientForTest(t, gateway)

	persisted := openJSONBackendAuth(t, cfg, dir)
	rotated, ok := persisted.GetClient(LocalCLIClientID)
	if !ok {
		t.Fatal("precondition: the local CLI client must be persisted")
	}
	if rotated.RotatedAt.IsZero() {
		t.Fatal("precondition: the rotation must reach the persisted record, otherwise this test " +
			"does not exercise the stale-rotation adoption path")
	}

	tokenB, err := gateway.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("second RegisterLocalCLIClient: %v", err)
	}

	if _, ok := gateway.ValidateToken(tokenB); !ok {
		t.Error("the freshly registered local CLI token is rejected: the save adopted the older " +
			"persisted registration over the credentials RegisterLocalCLIClient just handed out")
	}
	if _, ok := gateway.ValidateToken(rotatedToken); ok {
		t.Error("the CLI token rotated before the fresh registration still authenticates")
	}
	if _, ok := gateway.ValidateToken(tokenA); ok {
		t.Error("the CLI token replaced by the rotation still authenticates")
	}

	restarted := openJSONBackendAuth(t, cfg, dir)
	if _, ok := restarted.ValidateToken(tokenB); !ok {
		t.Error("a restarted gateway rejects the fresh local CLI registration")
	}
	if _, ok := restarted.ValidateToken(rotatedToken); ok {
		t.Error("a restarted gateway still authenticates the rotated-out CLI token")
	}
}

func TestPairWithPIN_JSONQueuesRevocationOfCLITokenRotatedOnDisk(t *testing.T) {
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

	pending, err := gateway.GeneratePIN("cli-phone")
	if err != nil {
		t.Fatalf("GeneratePIN: %v", err)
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

	if _, _, _, err := gateway.PairWithPIN(pending.PIN, "cli-phone"); err != nil {
		t.Fatalf("PairWithPIN: %v", err)
	}
	if clientTokenHash(t, gateway, LocalCLIClientID) != hashToken(tokenB) {
		t.Fatal("precondition: the pairing reloads the store, so the gateway must hold the " +
			"credential the peer persisted")
	}

	revoked, err := gateway.reconcileClientsWithStore()
	if err != nil {
		t.Fatalf("reconcileClientsWithStore: %v", err)
	}
	if !containsClientID(revoked, LocalCLIClientID) {
		t.Errorf("reconcile reported %v, want it to include %s: the reload that pairing performs "+
			"consumed the CLI rotation without queueing a revocation, so the connection "+
			"authenticated with the rotated-out token stays up", revoked, LocalCLIClientID)
	}

	channel.dropClientsForAuth(revoked)

	channel.mu.RLock()
	_, stillConnected := channel.wsClients[conn.ID]
	channel.mu.RUnlock()
	if stillConnected {
		t.Error("the connection authenticated with the rotated-out CLI credential survived the reconcile")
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
		t.Errorf("reconcile reported %v again, want nothing", settled)
	}
}

func TestPairWithPIN_JSONFailsWhenTheStoreCannotBeSaved(t *testing.T) {
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())
	cfg := defaultTestCfg()
	dir := t.TempDir()

	gateway := openJSONBackendAuth(t, cfg, dir)
	pending, err := gateway.GeneratePIN("blocked-phone")
	if err != nil {
		t.Fatalf("GeneratePIN: %v", err)
	}
	before := len(gateway.ListClients())

	lockPath := gateway.storePath + ".lock"
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatalf("taking the store lock: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(lockPath) })

	client, token, refreshToken, err := gateway.PairWithPIN(pending.PIN, "blocked-phone")
	if err == nil {
		t.Fatal("PairWithPIN succeeded although the store could not be saved: the device gets " +
			"credentials that vanish on the next reload")
	}
	if client != nil || token != "" || refreshToken != "" {
		t.Errorf("PairWithPIN returned client=%v token=%q refresh=%q together with the save "+
			"error", client, token, refreshToken)
	}
	if got := len(gateway.ListClients()); got != before {
		t.Errorf("the failed pairing left %d clients in memory, want %d", got, before)
	}

	if err := os.Remove(lockPath); err != nil && !os.IsNotExist(err) {
		t.Fatalf("releasing the store lock: %v", err)
	}

	client, token, _, err = gateway.PairWithPIN(pending.PIN, "blocked-phone")
	if err != nil {
		t.Fatalf("the PIN must still be redeemable after the failed save: %v", err)
	}
	if _, ok := gateway.ValidateToken(token); !ok {
		t.Errorf("the client %s paired after the failed save does not authenticate", client.ClientID)
	}
}

func TestJSONSave_MovesAnUnparsableStoreAside(t *testing.T) {
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())
	cfg := defaultTestCfg()
	dir := t.TempDir()

	storePath := filepath.Join(dir, "native_clients.json")
	if err := os.WriteFile(storePath, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("corrupting the JSON store: %v", err)
	}

	gateway := openJSONBackendAuth(t, cfg, dir)
	token, err := gateway.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("RegisterLocalCLIClient over a corrupt store: %v", err)
	}
	if _, ok := gateway.ValidateToken(token); !ok {
		t.Error("the client registered after the corrupt store was moved aside does not authenticate")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	quarantined := make([]string, 0, 1)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), filepath.Base(storePath)+".corrupt-") {
			quarantined = append(quarantined, entry.Name())
		}
	}
	if len(quarantined) != 1 {
		t.Errorf("found %v alongside the store, want exactly one %s.corrupt-* file holding the "+
			"unparsable store", quarantined, filepath.Base(storePath))
	}

	data, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatalf("reading the rewritten store: %v", err)
	}
	var parsed ClientStore
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("the rewritten store is not valid JSON: %v", err)
	}
	if _, ok := parsed.Clients[LocalCLIClientID]; !ok {
		t.Error("the rewritten store does not contain the registered local CLI client")
	}

	restarted := openJSONBackendAuth(t, cfg, dir)
	if _, ok := restarted.ValidateToken(token); !ok {
		t.Error("a restarted gateway rejects the client registered after the recovery")
	}
}

func TestJSONSave_AdoptionKeepsSessionKeysTrackedInMemory(t *testing.T) {
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())
	cfg := defaultTestCfg()
	dir := t.TempDir()

	gateway := openJSONBackendAuth(t, cfg, dir)
	shared, _, primaryRefresh := pairClientOn(t, gateway, "shared-phone")

	rotator := openJSONBackendAuth(t, cfg, dir)
	_, rotatedToken, _, err := rotator.RefreshToken(primaryRefresh)
	if err != nil {
		t.Fatalf("rotator RefreshToken: %v", err)
	}

	persisted := openJSONBackendAuth(t, cfg, dir)
	rotated, ok := persisted.GetClient(shared.ClientID)
	if !ok {
		t.Fatalf("precondition: the client %s must be persisted", shared.ClientID)
	}
	if rotated.RotatedAt.IsZero() {
		t.Fatal("precondition: the peer refresh must reach the persisted record, otherwise this " +
			"test does not exercise the adoption path")
	}

	gateway.TrackSessionKey(shared.ClientID, "native:tracked-locally")

	adopted, ok := gateway.GetClient(shared.ClientID)
	if !ok {
		t.Fatalf("the save dropped the client %s", shared.ClientID)
	}
	if adopted.TokenHash != rotated.TokenHash {
		t.Error("the save did not adopt the credential the peer rotated on disk")
	}
	if !containsSessionKey(adopted.SessionKeys, "native:tracked-locally") {
		t.Errorf("adopting the rotated credential dropped the session key tracked in memory: %v",
			adopted.SessionKeys)
	}
	if _, ok := gateway.ValidateToken(rotatedToken); !ok {
		t.Error("the rotated credential does not authenticate on the saving gateway")
	}

	restarted := openJSONBackendAuth(t, cfg, dir)
	stored, ok := restarted.GetClient(shared.ClientID)
	if !ok {
		t.Fatalf("the persisted store lost the client %s", shared.ClientID)
	}
	if stored.TokenHash != rotated.TokenHash {
		t.Errorf("the persisted record holds %q, want the rotated credential %q",
			stored.TokenHash, rotated.TokenHash)
	}
	if !containsSessionKey(stored.SessionKeys, "native:tracked-locally") {
		t.Errorf("the persisted record dropped the session key tracked in memory: %v",
			stored.SessionKeys)
	}
	if len(stored.SessionKeys) != len(adopted.SessionKeys) {
		t.Errorf("persisted session keys = %v, want the same set as the adopted record %v",
			stored.SessionKeys, adopted.SessionKeys)
	}
}
