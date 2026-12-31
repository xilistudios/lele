package channels

import (
	"encoding/json"
	"net/http"
	"testing"
)

// Regression for A2: handleSessionStop must distinguish "cancelled
// something" from "no active turn" (cancelled=0 / no cancel group),
// instead of always returning a success-looking result.

type honestStopLoop struct {
	AgentProvidable
	stopResult      string
	stopCancelled   bool
	interruptResult string
	interruptCancel bool
}

func (l *honestStopLoop) StopAgentHonest(sessionKey string) (string, bool) {
	return l.stopResult, l.stopCancelled
}

func (l *honestStopLoop) InterruptAgentHonest(sessionKey string) (string, bool) {
	return l.interruptResult, l.interruptCancel
}

func TestStopSessionHonest_IdleSessionReportsCancelledFalse(t *testing.T) {
	loop := &honestStopLoop{
		stopResult:      "⏹️ No active turn to stop for cli:default.",
		stopCancelled:   false,
		interruptResult: "⏹️ No active turn to interrupt for cli:default.",
		interruptCancel: false,
	}

	result, cancelled, ack := stopSessionHonest(loop, "cli:default", CancelScopeSession)
	if cancelled == nil || *cancelled {
		t.Errorf("cancelled = %v, want pointer to false", cancelled)
	}
	if result != loop.stopResult {
		t.Errorf("result = %q, want %q", result, loop.stopResult)
	}
	if ack != "no_active_turn" {
		t.Errorf("ack status = %q, want %q", ack, "no_active_turn")
	}

	result, cancelled, ack = stopSessionHonest(loop, "cli:default", CancelScopeTurn)
	if cancelled == nil || *cancelled {
		t.Errorf("turn cancelled = %v, want pointer to false", cancelled)
	}
	if result != loop.interruptResult {
		t.Errorf("turn result = %q, want %q", result, loop.interruptResult)
	}
	if ack != "no_active_turn" {
		t.Errorf("turn ack status = %q, want %q", ack, "no_active_turn")
	}
}

func TestStopSessionHonest_ActiveSessionReportsCancelledTrue(t *testing.T) {
	loop := &honestStopLoop{stopResult: "⏹️ Agente detenido.", stopCancelled: true}

	result, cancelled, ack := stopSessionHonest(loop, "cli:default", CancelScopeSession)
	if cancelled == nil || !*cancelled {
		t.Errorf("cancelled = %v, want pointer to true", cancelled)
	}
	if result != "⏹️ Agente detenido." {
		t.Errorf("result = %q", result)
	}
	if ack != "cancelled" {
		t.Errorf("ack status = %q, want %q", ack, "cancelled")
	}
}

func TestStopSessionHonest_PlainLoopOmitsCancelledFlag(t *testing.T) {
	// nativeTestAgentLoop implements only StopAgent/InterruptAgent.
	ts := newNativeTestServer(t)
	_ = ts

	result, cancelled, ack := stopSessionHonest(ts.loop, "cli:default", CancelScopeSession)
	if result != "stopped" {
		t.Errorf("result = %q, want %q", result, "stopped")
	}
	if cancelled != nil {
		t.Errorf("cancelled = %v, want nil (omitted for plain loops)", cancelled)
	}
	if ack != "cancelled" {
		t.Errorf("ack status = %q, want %q", ack, "cancelled")
	}
}

func TestSessionStop_HonestLoopExposesCancelledInJSON(t *testing.T) {
	ts := newNativeTestServer(t)
	sessionKey := "native:" + ts.clientID
	ts.channel.agentLoop = &honestStopLoop{
		stopResult:    "⏹️ No active turn to stop for " + sessionKey + ".",
		stopCancelled: false,
	}

	status, data := doAgentControlRequest(t, ts, ts.token, http.MethodPost, sessionPath(sessionKey, "/stop"), "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %s)", status, http.StatusOK, string(data))
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	var cancelled bool
	if err := json.Unmarshal(raw["cancelled"], &cancelled); err != nil {
		t.Fatalf("cancelled field missing or not a bool: %v (body %s)", err, string(data))
	}
	if cancelled {
		t.Errorf("cancelled = true, want false (body %s)", string(data))
	}
}
