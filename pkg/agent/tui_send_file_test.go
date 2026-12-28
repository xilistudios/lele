package agent

import (
	"context"
	"testing"

	"github.com/xilistudios/lele/pkg/tools"
)

func TestTUISessionTools_HideSendFile(t *testing.T) {
	tc, agent := sessionScopeWiring(t)
	agent.Tools.Register(tools.NewSendFileTool())

	tuiView := tc.sessionTools(agent, "tui:chat:abc")
	if _, ok := tuiView.Get("send_file"); ok {
		t.Error("a TUI session must not be offered send_file")
	}
	for _, def := range tuiView.ToProviderDefs() {
		if def.Function.Name == "send_file" {
			t.Error("a TUI session tool definitions must not contain send_file")
		}
	}

	res := tuiView.Execute(context.Background(), "send_file", map[string]interface{}{})
	if !res.IsError {
		t.Errorf("executing send_file in a TUI session = %+v, want an error", res)
	}

	other := tc.sessionTools(agent, "chat-a")
	if _, ok := other.Get("send_file"); !ok {
		t.Error("a non-TUI session must keep send_file")
	}
}

func TestTUISessionTools_KeepDynamicallyLoadedMCPTools(t *testing.T) {
	tc, agent := sessionScopeWiring(t)
	agent.Tools.Register(tools.NewSendFileTool())

	mcpLoadTools(t, tc, agent, "tui:chat:abc", "demo", mcpDemoTools()...)

	tuiView := tc.sessionTools(agent, "tui:chat:abc")
	if _, ok := tuiView.Get("mcp_demo_echo"); !ok {
		t.Error("a TUI session must see MCP tools loaded into it")
	}
	if _, ok := tuiView.Get("send_file"); ok {
		t.Error("a TUI session must keep send_file hidden after MCP loading")
	}
}
