package keyring

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func assertOpenErrorIsActionable(t *testing.T, err error, backend string) {
	t.Helper()

	require.Error(t, err)
	message := err.Error()
	assert.Contains(t, message, `open vault with "`+backend+`" backend`, "error = %q, want the backend that opened the vault", message)
	assert.Contains(t, message, "master key may have changed", "error = %q, want the underlying decrypt failure", message)
	assert.Contains(t, message, "docs/security-and-sandbox.md", "error = %q, want the recovery doc", message)
}

func TestEnsureOpenErrorNamesTheBackendInUse(t *testing.T) {
	dir := t.TempDir()
	vaultPath := filepath.Join(dir, "keyring.enc")
	writeVault(t, vaultPath, testKey())

	wrongKey := &flakyKeyProvider{key: bytes.Repeat([]byte{5}, masterKeySize)}
	svc := NewServiceWithDeps(ServiceConfig{Enabled: true, VaultPath: vaultPath}, NewFileStore(vaultPath), wrongKey)

	assertOpenErrorIsActionable(t, svc.EnsureOpen(), BackendKeychain)
}

func TestEnsureOpenErrorNamesStrayFileKeyBackend(t *testing.T) {
	dir := t.TempDir()
	vaultPath := filepath.Join(dir, "keyring.enc")

	keychainKey := bytes.Repeat([]byte{3}, masterKeySize)
	writeVault(t, vaultPath, keychainKey)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "keyring.key"), bytes.Repeat([]byte{9}, masterKeySize), 0o600))

	keychain := &stubKeychain{key: keychainKey}
	svc := NewServiceWithDeps(
		ServiceConfig{Enabled: true, VaultPath: vaultPath, Backend: BackendAuto},
		NewFileStore(vaultPath),
		newAutoProviderWithKeychain(t, dir, vaultPath, keychain),
	)

	assertOpenErrorIsActionable(t, svc.EnsureOpen(), BackendFile)
	assert.Equal(t, 0, keychain.gets, "a stray keyring.key must be used without consulting the keychain")
}
