package channels

import (
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/config"
)

func openJSONBackendAuth(t *testing.T, cfg *config.NativeConfig, dir string) *AuthManager {
	t.Helper()

	am, err := NewAuthManager(cfg, dir)
	if err != nil {
		t.Fatalf("NewAuthManager: %v", err)
	}
	if backend := am.StorageBackend(); backend != "json" {
		t.Fatalf("storage backend = %q, want %q so the JSON fallback path is exercised", backend, "json")
	}
	return am
}

func mintLocalCLITokenInAnotherProcess(t *testing.T, cfg *config.NativeConfig, dir string) string {
	t.Helper()

	cli := openJSONBackendAuth(t, cfg, dir)
	token, err := cli.RegisterLocalCLIClient()
	if err != nil {
		t.Fatalf("RegisterLocalCLIClient: %v", err)
	}
	return token
}

func expireLocalCLIClientOnDisk(t *testing.T, cfg *config.NativeConfig, dir string) {
	t.Helper()

	editor := openJSONBackendAuth(t, cfg, dir)
	editor.mu.Lock()
	defer editor.mu.Unlock()

	client, ok := editor.store.Clients[LocalCLIClientID]
	if !ok {
		t.Fatalf("local CLI client missing from the JSON store in %s", dir)
	}
	client.Expires = time.Now().Add(-time.Hour)
	if err := editor.persistClientLocked(LocalCLIClientID); err != nil {
		t.Fatalf("persisting the expired local CLI client: %v", err)
	}
}

func TestValidateToken_JSONStorePicksUpCredentialsFromAnotherProcess(t *testing.T) {
	tests := []struct {
		name           string
		arrange        func(t *testing.T, cfg *config.NativeConfig, dir string) (token string, gateway *AuthManager)
		wantValid      bool
		wantClientID   string
		wantDeviceName string
	}{
		{
			name: "token registered by another process after the gateway loaded its store",
			arrange: func(t *testing.T, cfg *config.NativeConfig, dir string) (string, *AuthManager) {
				gateway := openJSONBackendAuth(t, cfg, dir)
				token := mintLocalCLITokenInAnotherProcess(t, cfg, dir)
				return token, gateway
			},
			wantValid:      true,
			wantClientID:   LocalCLIClientID,
			wantDeviceName: "Lele CLI",
		},
		{
			name: "token registered before the gateway existed",
			arrange: func(t *testing.T, cfg *config.NativeConfig, dir string) (string, *AuthManager) {
				token := mintLocalCLITokenInAnotherProcess(t, cfg, dir)
				return token, openJSONBackendAuth(t, cfg, dir)
			},
			wantValid:      true,
			wantClientID:   LocalCLIClientID,
			wantDeviceName: "Lele CLI",
		},
		{
			name: "unknown token is rejected",
			arrange: func(t *testing.T, cfg *config.NativeConfig, dir string) (string, *AuthManager) {
				mintLocalCLITokenInAnotherProcess(t, cfg, dir)
				return "a-token-that-was-never-registered", openJSONBackendAuth(t, cfg, dir)
			},
			wantValid: false,
		},
		{
			name: "expired client from another process is rejected",
			arrange: func(t *testing.T, cfg *config.NativeConfig, dir string) (string, *AuthManager) {
				gateway := openJSONBackendAuth(t, cfg, dir)
				token := mintLocalCLITokenInAnotherProcess(t, cfg, dir)
				expireLocalCLIClientOnDisk(t, cfg, dir)
				return token, gateway
			},
			wantValid: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("LELE_CONFIG_DIR", t.TempDir())
			cfg := defaultTestCfg()
			dir := t.TempDir()

			token, gateway := tt.arrange(t, cfg, dir)

			client, valid := gateway.ValidateToken(token)
			if valid != tt.wantValid {
				t.Fatalf("ValidateToken valid = %v, want %v", valid, tt.wantValid)
			}
			if !tt.wantValid {
				if client != nil {
					t.Errorf("ValidateToken returned a client (%+v) for a rejected token", client)
				}
				return
			}
			if client.ClientID != tt.wantClientID {
				t.Errorf("client_id = %q, want %q", client.ClientID, tt.wantClientID)
			}
			if client.DeviceName != tt.wantDeviceName {
				t.Errorf("device_name = %q, want %q", client.DeviceName, tt.wantDeviceName)
			}
		})
	}
}
