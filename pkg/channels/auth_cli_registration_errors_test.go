package channels

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func failRandAfter(t *testing.T, allowedCalls int) {
	t.Helper()

	original := randRead
	calls := 0
	randRead = func(b []byte) (int, error) {
		calls++
		if calls > allowedCalls {
			return 0, errors.New("entropy source unavailable")
		}
		for i := range b {
			b[i] = 9
		}
		return len(b), nil
	}
	t.Cleanup(func() { randRead = original })
}

func TestRegisterLocalCLIClient_WrapsTokenGenerationErrors(t *testing.T) {
	tests := []struct {
		name          string
		allowedCalls  int
		wantMessage   string
		wantRefreshOk bool
	}{
		{name: "access token generation fails", allowedCalls: 0, wantMessage: "generating access token"},
		{name: "refresh token generation fails", allowedCalls: 1, wantMessage: "generating refresh token"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("LELE_CONFIG_DIR", t.TempDir())
			dir := t.TempDir()
			am := openJSONBackendAuth(t, defaultTestCfg(), dir)

			failRandAfter(t, tt.allowedCalls)

			token, err := am.RegisterLocalCLIClient()
			if err == nil {
				t.Fatal("expected an error when the entropy source fails")
			}
			if !errors.Is(err, errEntropyUnavailable) {
				t.Errorf("error = %v, want it to wrap errEntropyUnavailable", err)
			}
			if !strings.Contains(err.Error(), tt.wantMessage) {
				t.Errorf("error = %q, want it to name the failing step %q", err.Error(), tt.wantMessage)
			}
			if token != "" {
				t.Errorf("token = %q, want empty", token)
			}
			if clients := am.ListClients(); len(clients) != 0 {
				t.Errorf("clients = %d, want 0: a failed registration must not leave a client behind", len(clients))
			}
		})
	}
}

func TestRegisterLocalCLIClient_WrapsPersistenceErrorAndRollsBack(t *testing.T) {
	t.Setenv("LELE_CONFIG_DIR", t.TempDir())
	dir := t.TempDir()
	am := openJSONBackendAuth(t, defaultTestCfg(), dir)

	blocker := am.storePath + ".tmp"
	if err := os.Mkdir(blocker, 0o755); err != nil {
		t.Fatalf("creating the write blocker %s: %v", blocker, err)
	}

	token, err := am.RegisterLocalCLIClient()
	if err == nil {
		t.Fatal("expected an error when the JSON store cannot be written")
	}
	if !strings.Contains(err.Error(), "persisting local CLI registration") {
		t.Errorf("error = %q, want it to name the failing step %q", err.Error(), "persisting local CLI registration")
	}
	if token != "" {
		t.Errorf("token = %q, want empty", token)
	}
	if _, ok := am.GetClient(LocalCLIClientID); ok {
		t.Error("expected the local CLI client to be rolled back after a persistence failure")
	}
}
