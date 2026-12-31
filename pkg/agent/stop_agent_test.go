package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/group"
	"github.com/xilistudios/lele/pkg/providers"
)

func TestStopAgent_StopsActiveGroup(t *testing.T) {
	defs := []e2eAgentDef{
		{id: "agent-a", name: "Agent A", response: "response-A"},
	}
	al, _, _ := buildE2EAgentLoop(t, defs)

	blocking := &llmRunnerMockLLMProvider{
		onChatCalled: func(ctx context.Context, _ []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]interface{}) (*providers.LLMResponse, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	agent, _ := al.registry.GetAgent("agent-a")
	agent.Provider = blocking

	sessionKey := "test:chat123"

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	participants := []group.Participant{
		{AgentID: "agent-a", Label: "Agent A"},
	}

	groupID, err := al.GroupManager().Start(ctx,
		"test-group-stop", "", "test objective", "round_robin",
		participants,
		group.GroupOptions{Rounds: 100},
		"test", sessionKey,
	)
	if err != nil {
		t.Fatalf("GroupManager.Start failed: %v", err)
	}

	state, ok := al.GroupManager().Status(groupID)
	if !ok || state.Status != group.StatusRunning {
		t.Fatalf("group should be running, got status=%q found=%v", state.Status, ok)
	}

	response := al.providable.StopAgent(sessionKey)

	if !strings.Contains(response, "Agente detenido") {
		t.Errorf("response should contain 'Agente detenido', got: %s", response)
	}
	if !strings.Contains(response, "grupo(s)") {
		t.Errorf("response should mention groups, got: %s", response)
	}

	time.Sleep(200 * time.Millisecond)

	state, ok = al.GroupManager().Status(groupID)
	if !ok {
		t.Fatal("group should still be tracked after stop")
	}
	if state.Status != group.StatusStopped {
		t.Errorf("group status after StopAgent = %q, want %q", state.Status, group.StatusStopped)
	}
}

func TestStopAgent_ResponseMessageFormatting(t *testing.T) {
	cases := []struct {
		name           string
		subagentCount  int
		groupCount     int
		procCount      int
		goalPaused     bool
		cancelled      int
		sessionKey     string
		wantContains   []string
		wantNotContain []string
		exact          string
	}{
		{
			name:           "all zero is an honest no-op (A2)",
			subagentCount:  0,
			groupCount:     0,
			procCount:      0,
			cancelled:      0,
			sessionKey:     "cli:default",
			wantContains:   []string{"No active turn to stop", "cli:default"},
			wantNotContain: []string{"Agente detenido"},
			exact:          "⏹️ No active turn to stop for cli:default.",
		},
		{
			name:           "cancelled turn only still reports stopped",
			subagentCount:  0,
			groupCount:     0,
			procCount:      0,
			cancelled:      1,
			sessionKey:     "cli:default",
			wantContains:   []string{"Agente detenido"},
			wantNotContain: []string{"No active turn"},
			exact:          "⏹️ Agente detenido.",
		},
		{
			name:           "subagents only",
			subagentCount:  3,
			groupCount:     0,
			wantContains:   []string{"Agente detenido", "subagente(s)"},
			wantNotContain: []string{"grupo(s)", "proceso(s)"},
		},
		{
			name:           "groups only",
			subagentCount:  0,
			groupCount:     2,
			wantContains:   []string{"Agente detenido", "grupo(s)"},
			wantNotContain: []string{"subagente(s)"},
		},
		{
			name:           "processes only",
			subagentCount:  0,
			groupCount:     0,
			procCount:      1,
			wantContains:   []string{"Agente detenido", "proceso(s) en segundo plano"},
			wantNotContain: []string{"subagente(s)", "grupo(s)"},
		},
		{
			name:          "all three",
			subagentCount: 4,
			groupCount:    1,
			procCount:     2,
			wantContains:  []string{"Agente detenido", "subagente(s)", "grupo(s)", "proceso(s) en segundo plano"},
		},
		{
			name:           "goal paused only",
			goalPaused:     true,
			wantContains:   []string{"Agente detenido", "Objetivo pausado", "/goal resume"},
			wantNotContain: []string{"subagente(s)", "grupo(s)", "proceso(s)"},
		},
		{
			name:          "subagents and a paused goal",
			subagentCount: 2,
			goalPaused:    true,
			wantContains:  []string{"Agente detenido", "subagente(s)", "Objetivo pausado", "/goal resume"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := formatStopAgentResponse(tc.subagentCount, tc.groupCount, tc.procCount, tc.goalPaused, tc.cancelled, tc.sessionKey)
			for _, want := range tc.wantContains {
				if !strings.Contains(result, want) {
					t.Errorf("response should contain %q, got: %s", want, result)
				}
			}
			for _, avoid := range tc.wantNotContain {
				if strings.Contains(result, avoid) {
					t.Errorf("response should NOT contain %q, got: %s", avoid, result)
				}
			}
			if tc.exact != "" && result != tc.exact {
				t.Errorf("exact response = %q, want %q", result, tc.exact)
			}
			if !tc.goalPaused && strings.Contains(result, "Objetivo pausado") {
				t.Errorf("response should NOT claim a paused goal, got: %s", result)
			}
		})
	}
}

func TestFormatInterruptAgentResponse_HonestNoOp(t *testing.T) {
	if got := formatInterruptAgentResponse(0, "cli:default"); got != "⏹️ No active turn to interrupt for cli:default." {
		t.Errorf("cancelled=0: got %q", got)
	}
	if got := formatInterruptAgentResponse(0, ""); got != "⏹️ No active turn to interrupt." {
		t.Errorf("cancelled=0, empty key: got %q", got)
	}
	if got := formatInterruptAgentResponse(1, "cli:default"); got != "⏹️ Turno interrumpido." {
		t.Errorf("cancelled=1: got %q", got)
	}
}
