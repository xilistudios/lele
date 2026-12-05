package keyring

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubKeychain struct {
	key  []byte
	err  error
	gets int
}

func (s *stubKeychain) GetKey() ([]byte, error) {
	s.gets++
	if s.err != nil {
		return nil, s.err
	}
	return s.key, nil
}

func (s *stubKeychain) Backend() string { return BackendKeychain }

func testKey() []byte { return bytes.Repeat([]byte{7}, masterKeySize) }

func newAutoProviderWithKeychain(t *testing.T, dir, vaultPath string, keychain KeyProvider) *AutoKeyProvider {
	t.Helper()
	p := NewAutoKeyProvider(filepath.Join(dir, "keyring.key"), vaultPath)
	p.keychain = keychain
	return p
}

func writeVault(t *testing.T, path string, key []byte) {
	t.Helper()
	store := NewFileStore(path)
	require.NoError(t, store.Open(key))
	require.NoError(t, store.Set(&Secret{Name: "openai.api_key", Value: "sk-existing"}))
	require.NoError(t, store.Flush())
}

func TestAutoProviderFailsWhenKeychainUnavailableAndVaultExists(t *testing.T) {
	dir := t.TempDir()
	vaultPath := filepath.Join(dir, "keyring.enc")
	writeVault(t, vaultPath, testKey())

	keychain := &stubKeychain{err: errors.New("keychain is locked")}
	p := newAutoProviderWithKeychain(t, dir, vaultPath, keychain)

	key, err := p.GetKey()
	require.Error(t, err)
	assert.Nil(t, key)
	assert.Contains(t, err.Error(), "keychain")
	assert.Contains(t, err.Error(), "unavailable")

	_, statErr := os.Stat(filepath.Join(dir, "keyring.key"))
	assert.True(t, os.IsNotExist(statErr), "a locked keychain must not mint a file master key")
}

func TestAutoProviderFallsBackToFileWithoutVault(t *testing.T) {
	dir := t.TempDir()
	vaultPath := filepath.Join(dir, "keyring.enc")

	keychain := &stubKeychain{err: errors.New("keychain is unavailable")}
	p := newAutoProviderWithKeychain(t, dir, vaultPath, keychain)

	key, err := p.GetKey()
	require.NoError(t, err)
	assert.Len(t, key, masterKeySize)
	assert.Equal(t, BackendFile, p.Backend())

	written, err := os.ReadFile(filepath.Join(dir, "keyring.key"))
	require.NoError(t, err)
	assert.NotEmpty(t, written)
}

func TestAutoProviderKeepsFileKeyAfterFallback(t *testing.T) {
	dir := t.TempDir()
	vaultPath := filepath.Join(dir, "keyring.enc")

	unavailable := &stubKeychain{err: errors.New("keychain is unavailable")}
	fallbackKey, err := newAutoProviderWithKeychain(t, dir, vaultPath, unavailable).GetKey()
	require.NoError(t, err)
	writeVault(t, vaultPath, fallbackKey)

	available := &stubKeychain{key: bytes.Repeat([]byte{9}, masterKeySize)}
	p := newAutoProviderWithKeychain(t, dir, vaultPath, available)

	key, err := p.GetKey()
	require.NoError(t, err)
	assert.Equal(t, fallbackKey, key, "an existing file key must not be replaced once the keychain comes back")
	assert.Equal(t, BackendFile, p.Backend())
	assert.Equal(t, 0, available.gets, "the file key must win without consulting the keychain")
}

func TestAutoProviderUsesKeychainWhenAvailable(t *testing.T) {
	dir := t.TempDir()
	vaultPath := filepath.Join(dir, "keyring.enc")

	keychainKey := bytes.Repeat([]byte{3}, masterKeySize)
	p := newAutoProviderWithKeychain(t, dir, vaultPath, &stubKeychain{key: keychainKey})

	key, err := p.GetKey()
	require.NoError(t, err)
	assert.Equal(t, keychainKey, key)
	assert.Equal(t, BackendKeychain, p.Backend())

	_, statErr := os.Stat(filepath.Join(dir, "keyring.key"))
	assert.True(t, os.IsNotExist(statErr), "the file backend must stay unused when the keychain works")
}

type flakyKeyProvider struct {
	key  []byte
	err  error
	gets int
}

func (f *flakyKeyProvider) GetKey() ([]byte, error) {
	f.gets++
	if f.err != nil {
		return nil, f.err
	}
	return f.key, nil
}

func (f *flakyKeyProvider) Backend() string { return BackendKeychain }

func TestEnsureOpenRetriesAfterFailure(t *testing.T) {
	dir := t.TempDir()
	vaultPath := filepath.Join(dir, "keyring.enc")
	writeVault(t, vaultPath, testKey())

	keyProv := &flakyKeyProvider{err: errors.New("keychain is locked"), key: testKey()}
	svc := NewServiceWithDeps(ServiceConfig{Enabled: true, VaultPath: vaultPath}, NewFileStore(vaultPath), keyProv)

	err := svc.EnsureOpen()
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "keychain"), "error = %q, want the keychain failure", err)

	keyProv.err = nil
	require.NoError(t, svc.EnsureOpen(), "EnsureOpen must retry after a failure instead of caching it")

	value, err := svc.GetRaw("openai.api_key")
	require.NoError(t, err)
	assert.Equal(t, "sk-existing", value)
	assert.Equal(t, 2, keyProv.gets)
}

func TestServiceReportsFileBackendForAutoFallback(t *testing.T) {
	dir := t.TempDir()
	vaultPath := filepath.Join(dir, "keyring.enc")

	svc := NewServiceWithDeps(
		ServiceConfig{Enabled: true, VaultPath: vaultPath, Backend: BackendAuto},
		NewFileStore(vaultPath),
		newAutoProviderWithKeychain(t, dir, vaultPath, &stubKeychain{err: errors.New("keychain is unavailable")}),
	)

	require.NoError(t, svc.SetFromUI("token", "value", "", nil, nil, "tui"))
	assert.Equal(t, BackendFile, svc.Backend())
	assert.Equal(t, 1, svc.Count())
}
