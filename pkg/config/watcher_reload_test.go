package config

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

type reloadRecorder struct {
	mu      sync.Mutex
	configs []*Config
	errors  []error
}

func (r *reloadRecorder) onReload(cfg *Config) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.configs = append(r.configs, cfg)
	return nil
}

func (r *reloadRecorder) onError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errors = append(r.errors, err)
}

func (r *reloadRecorder) reloadCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.configs)
}

func (r *reloadRecorder) recordedErrors() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]error(nil), r.errors...)
}

func writeWatchedConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func sendWriteEvent(fake *fakeFileWatcher, path string) {
	fake.events <- fsnotify.Event{Name: path, Op: fsnotify.Write}
}

func waitForReloads(t *testing.T, recorder *reloadRecorder, wantReloads, wantErrors int) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if recorder.reloadCount() >= wantReloads && len(recorder.recordedErrors()) >= wantErrors {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("after the debounce: %d reloads and %d reported errors, want %d and %d",
		recorder.reloadCount(), len(recorder.recordedErrors()), wantReloads, wantErrors)
}

func TestWatcher_BrokenConfigKeepsTheOldConfigAndReportsTheError(t *testing.T) {
	recorder := &reloadRecorder{}
	path := watcherTestConfig(t)
	fake := newFakeFileWatcher()

	w := NewConfigWatcher(path)
	w.OnReloadError = recorder.onError
	done := startWatcher(t, w, fake, recorder.onReload)
	defer waitStartReturn(t, done)
	defer w.Stop()

	writeWatchedConfig(t, path, `{"agents": {"defaults": {"model": "half-written"`)
	sendWriteEvent(fake, path)

	waitForReloads(t, recorder, 0, 1)

	if got := recorder.reloadCount(); got != 0 {
		t.Fatalf("onReload ran %d times for an unparsable config, want 0: the running config must survive a broken edit", got)
	}
	reported := recorder.recordedErrors()
	if !strings.Contains(reported[0].Error(), path) {
		t.Errorf("reported error = %v, want it to name the config file", reported[0])
	}

	writeWatchedConfig(t, path, `{"agents": {"defaults": {"model": "recovered"}}}`)
	sendWriteEvent(fake, path)

	waitForReloads(t, recorder, 1, 1)
}

func TestWatcher_ReportsReloadCallbackError(t *testing.T) {
	recorder := &reloadRecorder{}
	path := watcherTestConfig(t)
	fake := newFakeFileWatcher()

	reloadErr := errors.New("channel reload failed")
	w := NewConfigWatcher(path)
	w.OnReloadError = recorder.onError
	done := startWatcher(t, w, fake, func(*Config) error { return reloadErr })
	defer waitStartReturn(t, done)
	defer w.Stop()

	writeWatchedConfig(t, path, `{"agents": {"defaults": {"model": "next"}}}`)
	sendWriteEvent(fake, path)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(recorder.recordedErrors()) == 0 {
		time.Sleep(20 * time.Millisecond)
	}

	reported := recorder.recordedErrors()
	if len(reported) != 1 {
		t.Fatalf("reported %d errors, want the failing reload reported once: %v", len(reported), reported)
	}
	if !errors.Is(reported[0], reloadErr) {
		t.Errorf("reported error = %v, want it to wrap %v", reported[0], reloadErr)
	}
}
