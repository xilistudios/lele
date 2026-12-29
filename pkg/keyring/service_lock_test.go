package keyring

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/xilistudios/lele/pkg/utils/filelock"
)

func newLockTestService(t *testing.T, dir string) *Service {
	t.Helper()
	svc := NewService(ServiceConfig{Enabled: true, Backend: BackendFile, LeleDir: dir})
	require.NoError(t, svc.EnsureOpen())
	return svc
}

func TestService_MutationWaitsForTheVaultLock(t *testing.T) {
	dir := t.TempDir()
	svc := newLockTestService(t, dir)

	release, err := filelock.Acquire(filepath.Join(dir, "keyring.enc"))
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- svc.SetFromUI("locked", "value", "", nil, nil, "test") }()

	select {
	case err := <-done:
		release()
		t.Fatalf("SetFromUI finished while another process held the vault lock (err = %v)", err)
	case <-time.After(100 * time.Millisecond):
	}

	release()
	require.NoError(t, <-done)

	got, err := svc.GetRaw("locked")
	require.NoError(t, err)
	assert.Equal(t, "value", got)
}

func TestService_ConcurrentWritersKeepBothEntries(t *testing.T) {
	dir := t.TempDir()
	services := []*Service{newLockTestService(t, dir), newLockTestService(t, dir)}
	names := []string{"first", "second"}

	var wg sync.WaitGroup
	errs := make([]error, len(names))
	for i := range names {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = services[i].SetFromUI(names[i], "value-"+names[i], "", nil, nil, "test")
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		require.NoError(t, err, "writer %d", i)
	}

	metas, err := services[0].ListAll()
	require.NoError(t, err)

	stored := make([]string, 0, len(metas))
	for _, m := range metas {
		stored = append(stored, m.Name)
	}
	assert.ElementsMatch(t, names, stored)
}
