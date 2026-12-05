package notices

import (
	"strings"
	"testing"
)

func TestSystemNotice(t *testing.T) {
	if got, want := SystemNotice("subagent", "done"), "[System: subagent] done"; got != want {
		t.Fatalf("SystemNotice = %q, want %q", got, want)
	}
}

func TestTruncatedResponseMessage(t *testing.T) {
	got := TruncatedResponseMessage()
	if !strings.HasPrefix(got, "[System: "+Sender+"] ") {
		t.Fatalf("notice = %q, want a [System: %s] prefix", got, Sender)
	}
	if !strings.Contains(got, TruncatedResponse) {
		t.Fatalf("notice = %q, want it to carry %q", got, TruncatedResponse)
	}
}

func TestSubagentTruncatedAnswerMessage(t *testing.T) {
	got := SubagentTruncatedAnswerMessage()
	if want := "[System: " + Sender + "] " + SubagentTruncatedAnswer; got != want {
		t.Fatalf("marker = %q, want %q", got, want)
	}
}
