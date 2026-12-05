package session

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/store"
)

func TestCleanupIdleSessionsKeepsSessionWhenSaveFails(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "eviction.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	sm := NewSessionManager()
	sm.SetSessionRepo(s.Sessions())
	sm.SetSessionKV(s.KV())

	const key = "session:eviction"
	sm.GetOrCreate(key)
	sm.AddMessage(key, "user", "persisted-1")
	sm.AddMessage(key, "assistant", "persisted-2")
	if err := sm.Save(key); err != nil {
		t.Fatalf("initial save: %v", err)
	}

	sm.AddMessage(key, "assistant", "unsaved-tool-result")
	sm.AddMessage(key, "assistant", "unsaved-final-answer")

	if err := s.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	sm.mu.Lock()
	sm.accessTimes[key] = time.Now().Add(-2 * time.Hour)
	sm.mu.Unlock()

	if evicted := sm.CleanupIdleSessions(); evicted != 0 {
		t.Fatalf("CleanupIdleSessions evicted %d session(s) after a failed save", evicted)
	}

	sm.mu.RLock()
	_, resident := sm.sessions[key]
	sm.mu.RUnlock()
	if !resident {
		t.Fatal("session was dropped from memory although its save failed")
	}

	if got := sm.GetTotalMessageCount(key); got != 4 {
		t.Fatalf("messages visible after failed save = %d, want 4", got)
	}
}

func TestEvictSessionKeepsSessionWhenSaveFails(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "eviction.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	sm := NewSessionManager()
	sm.SetSessionRepo(s.Sessions())
	sm.SetSessionKV(s.KV())

	const key = "session:manual-eviction"
	sm.GetOrCreate(key)
	sm.AddMessage(key, "user", "persisted")
	if err := sm.Save(key); err != nil {
		t.Fatalf("initial save: %v", err)
	}
	sm.AddMessage(key, "assistant", "unsaved")

	if err := s.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	if evicted := sm.EvictSession(key); evicted {
		t.Fatal("EvictSession reported success although the save failed")
	}

	sm.mu.RLock()
	_, resident := sm.sessions[key]
	sm.mu.RUnlock()
	if !resident {
		t.Fatal("session was dropped from memory although its save failed")
	}
}
