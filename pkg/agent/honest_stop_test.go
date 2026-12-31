package agent

import (
	"context"
	"strings"
	"testing"
)

// Regression for A2: StopAgent/InterruptAgent used to claim success even
// when nothing was cancelled (no cancel group, no subagents/groups/procs,
// no paused goal) — e.g. a direct `agent -m` run that the gateway never
// registered. The gateway log said "no cancel group found" / cancelled=0
// while the CLI printed "Agente detenido.".

func TestStopAgent_IdleSessionIsHonestNoOp(t *testing.T) {
	al := newCancelTestAgentLoop(t)

	resp := al.providable.StopAgent("cli:default")

	if strings.Contains(resp, "Agente detenido") {
		t.Errorf("StopAgent on an idle session must not claim success, got: %s", resp)
	}
	if !strings.Contains(resp, "No active turn to stop") {
		t.Errorf("StopAgent on an idle session should say there is no active turn to stop, got: %s", resp)
	}
	if !strings.Contains(resp, "cli:default") {
		t.Errorf("honest no-op should name the session, got: %s", resp)
	}
}

func TestInterruptAgent_IdleSessionIsHonestNoOp(t *testing.T) {
	al := newCancelTestAgentLoop(t)

	resp := al.providable.InterruptAgent("cli:default")

	if strings.Contains(resp, "Turno interrumpido") {
		t.Errorf("InterruptAgent on an idle session must not claim success, got: %s", resp)
	}
	if !strings.Contains(resp, "No active turn to interrupt") {
		t.Errorf("InterruptAgent on an idle session should say there is no active turn to interrupt, got: %s", resp)
	}
	if !strings.Contains(resp, "cli:default") {
		t.Errorf("honest no-op should name the session, got: %s", resp)
	}
}

func TestStopAgent_ActiveTurnStillReportsStopped(t *testing.T) {
	al := newCancelTestAgentLoop(t)

	_, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	unregister := al.sessionManager.RegisterSessionCancel("cli:default", cancel)
	t.Cleanup(unregister)

	resp := al.providable.StopAgent("cli:default")

	if !strings.Contains(resp, "Agente detenido") {
		t.Errorf("StopAgent with a registered cancel group should report success, got: %s", resp)
	}
	if strings.Contains(resp, "No active turn") {
		t.Errorf("StopAgent with a registered cancel group must not report a no-op, got: %s", resp)
	}
}

func TestInterruptAgent_ActiveTurnStillReportsInterrupted(t *testing.T) {
	al := newCancelTestAgentLoop(t)

	_, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	unregister := al.sessionManager.RegisterSessionCancel("cli:default", cancel)
	t.Cleanup(unregister)

	resp := al.providable.InterruptAgent("cli:default")

	if !strings.Contains(resp, "Turno interrumpido") {
		t.Errorf("InterruptAgent with a registered cancel group should report interruption, got: %s", resp)
	}
	if strings.Contains(resp, "No active turn") {
		t.Errorf("InterruptAgent with a registered cancel group must not report a no-op, got: %s", resp)
	}
}
