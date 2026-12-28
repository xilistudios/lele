package keyring

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/xilistudios/lele/pkg/utils/filelock"
)

type vaultLocker interface {
	LockVault() (func(), error)
}

func (s *FileStore) LockVault() (func(), error) {
	if dir := filepath.Dir(s.path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("keyring: create vault dir: %w", err)
		}
	}
	return filelock.Acquire(s.path)
}
