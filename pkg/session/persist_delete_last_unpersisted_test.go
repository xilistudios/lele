package session

import "testing"

func TestSQLite_RemoveLastMessage_UnpersistedPrefixNotLost(t *testing.T) {
	s := newTestStore(t)
	sm := NewSessionManager()
	sm.SetSessionRepo(s.Sessions())

	key := "test:remove-last-unpersisted"
	sm.GetOrCreate(key)
	sm.AddMessage(key, "user", "msg1")
	if err := sm.Save(key); err != nil {
		t.Fatalf("save: %v", err)
	}

	sm.AddMessage(key, "assistant", "msg2")
	sm.AddMessage(key, "assistant", "plain-text tool call")
	if !sm.RemoveLastMessage(key) {
		t.Fatal("expected message to be removed")
	}
	sm.AddMessage(key, "user", "guidance")
	if err := sm.Save(key); err != nil {
		t.Fatalf("save after removal: %v", err)
	}

	sm2 := NewSessionManager()
	sm2.SetSessionRepo(s.Sessions())
	history := sm2.GetHistory(key)
	if len(history) != 3 {
		var got []string
		for _, m := range history {
			got = append(got, m.Role+":"+m.Content)
		}
		t.Fatalf("expected 3 messages after removal+save, got %d (%v); unpersisted messages around the removed tail were lost", len(history), got)
	}
	if history[1].Content != "msg2" || history[2].Content != "guidance" {
		t.Fatalf("unexpected history contents: %q, %q", history[1].Content, history[2].Content)
	}
}
