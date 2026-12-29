package channels

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/store"
)

func openLocalCLIAuth(t *testing.T, tmpDir, dbPath string) (*AuthManager, *store.Store) {
	t.Helper()
	auth, s := openCLIAuthManager(t, tmpDir, dbPath)
	t.Cleanup(func() { s.Close() })
	return auth, s
}

func TestRegisterLocalCLIClient_TokenValidatesFromSecondManager(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "lele.db")

	auth, cliStore := openLocalCLIAuth(t, tmpDir, dbPath)

	token, err := auth.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("RegisterLocalCLIClient() error = %v", err)
	}
	if token == "" {
		t.Fatal("expected non-empty token")
	}
	cliStore.Close()

	serverAuth, _ := openServerAuthManager(t, tmpDir, dbPath)

	client, valid := serverAuth.ValidateToken(token)
	if !valid {
		t.Fatal("expected local CLI token to be valid in a second process")
	}
	if client.ClientID != LocalCLIClientID {
		t.Errorf("client_id = %q, want %q", client.ClientID, LocalCLIClientID)
	}
	if client.DeviceName != "Lele CLI" {
		t.Errorf("device_name = %q, want %q", client.DeviceName, "Lele CLI")
	}
	if len(client.SessionKeys) != 1 || client.SessionKeys[0] != LocalCLIClientID {
		t.Errorf("session_keys = %v, want [%q]", client.SessionKeys, LocalCLIClientID)
	}
	if !client.Expires.After(time.Now().AddDate(9, 0, 0)) {
		t.Errorf("expires = %v, want about 10 years from now", client.Expires)
	}
}

func TestRegisterLocalCLIClient_ReregistrationRotatesToken(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "lele.db")

	auth, _ := openLocalCLIAuth(t, tmpDir, dbPath)

	first, err := auth.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("first RegisterLocalCLIClient() error = %v", err)
	}
	second, err := auth.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("second RegisterLocalCLIClient() error = %v", err)
	}
	if first == second {
		t.Fatal("expected re-registration to mint a different token")
	}

	if _, valid := auth.ValidateToken(first); valid {
		t.Error("expected the previous token to be rejected after re-registration")
	}
	if _, valid := auth.ValidateToken(second); !valid {
		t.Error("expected the new token to be valid after re-registration")
	}

	clients := auth.ListClients()
	if len(clients) != 1 {
		t.Fatalf("expected exactly 1 local CLI client, got %d", len(clients))
	}
	if clients[0].ClientID != LocalCLIClientID {
		t.Errorf("client_id = %q, want %q", clients[0].ClientID, LocalCLIClientID)
	}
}

func TestRegisterLocalCLIClient_RotationPersistsAcrossProcesses(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "lele.db")

	auth, cliStore := openLocalCLIAuth(t, tmpDir, dbPath)

	first, err := auth.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("first RegisterLocalCLIClient() error = %v", err)
	}
	second, err := auth.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("second RegisterLocalCLIClient() error = %v", err)
	}
	cliStore.Close()

	serverAuth, _ := openServerAuthManager(t, tmpDir, dbPath)

	if _, valid := serverAuth.ValidateToken(first); valid {
		t.Error("expected the rotated-out token to be rejected by a second process")
	}
	if _, valid := serverAuth.ValidateToken(second); !valid {
		t.Error("expected the rotated token to be valid in a second process")
	}
}

func TestRegisterLocalCLIClient_RequiresStore(t *testing.T) {
	am := &AuthManager{cfg: defaultTestCfg()}

	token, err := am.RegisterLocalCLIClient()
	if err == nil {
		t.Fatal("expected an error when the client store is not initialized")
	}
	if err.Error() != "client store not initialized" {
		t.Errorf("error = %q, want %q", err.Error(), "client store not initialized")
	}
	if token != "" {
		t.Errorf("token = %q, want empty", token)
	}
}

func TestRegisterLocalCLIClient_JSONStoreFallback(t *testing.T) {
	tmpDir := t.TempDir()

	auth, err := NewAuthManager(defaultTestCfg(), tmpDir)
	if err != nil {
		t.Fatalf("NewAuthManager() error = %v", err)
	}

	token, err := auth.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("RegisterLocalCLIClient() error = %v", err)
	}

	client, valid := auth.ValidateToken(token)
	if !valid {
		t.Fatal("expected token to be valid without a SQLite store")
	}
	if client.ClientID != LocalCLIClientID {
		t.Errorf("client_id = %q, want %q", client.ClientID, LocalCLIClientID)
	}
}
