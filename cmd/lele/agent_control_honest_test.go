package main

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/xilistudios/lele/pkg/channels"
)

// Regression for A2: `agent stop` must not print a false success when
// the gateway reports that nothing was cancelled (cancelled=false),
// e.g. a direct `agent -m` run the gateway never registered.

func boolPtr(v bool) *bool { return &v }

func TestRunAgentStop_CancelledFalseIsHonestNoOp(t *testing.T) {
	newGatewayTestDir(t)
	g := newFakeGateway(t)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		writeGatewayFakeJSON(w, http.StatusOK, channels.SessionStopResponse{
			Result:    "⏹️ Agente detenido.",
			Cancelled: boolPtr(false),
		})
	})

	var out bytes.Buffer
	if err := runAgentStop(gatewayTestConfig(t, g.server.URL), []string{"cli:default"}, "", &out); err != nil {
		t.Fatalf("runAgentStop: %v", err)
	}
	if got, want := out.String(), "No active turn to stop for cli:default.\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	if strings.Contains(out.String(), "Agente detenido") {
		t.Errorf("output must not claim success: %q", out.String())
	}
}

func TestRunAgentStopTurn_CancelledFalseIsHonestNoOp(t *testing.T) {
	newGatewayTestDir(t)
	g := newFakeGateway(t)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		writeGatewayFakeJSON(w, http.StatusOK, channels.SessionStopResponse{
			Result:    "⏹️ Turno interrumpido.",
			Cancelled: boolPtr(false),
		})
	})

	var out bytes.Buffer
	if err := runAgentStop(gatewayTestConfig(t, g.server.URL), []string{"cli:default", "--turn"}, "", &out); err != nil {
		t.Fatalf("runAgentStop: %v", err)
	}
	if got, want := out.String(), "No active turn to interrupt for cli:default.\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestRunAgentStop_CancelledTruePassesResultThrough(t *testing.T) {
	newGatewayTestDir(t)
	g := newFakeGateway(t)
	g.respondWith(func(w http.ResponseWriter, r *http.Request) {
		writeGatewayFakeJSON(w, http.StatusOK, channels.SessionStopResponse{
			Result:    "⏹️ Agente detenido.",
			Cancelled: boolPtr(true),
		})
	})

	var out bytes.Buffer
	if err := runAgentStop(gatewayTestConfig(t, g.server.URL), []string{"cli:default"}, "", &out); err != nil {
		t.Fatalf("runAgentStop: %v", err)
	}
	if got, want := out.String(), "⏹️ Agente detenido.\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestFormatStopSessionResult_LegacyGatewayWithoutCancelledFlag(t *testing.T) {
	// Older gateways omit `cancelled`; keep the legacy passthrough.
	if got := formatStopSessionResult(channels.SessionStopResponse{Result: "stopped"}, "cli:default", "session"); got != "stopped" {
		t.Errorf("legacy result = %q, want %q", got, "stopped")
	}
}
