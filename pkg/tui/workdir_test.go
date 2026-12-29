package tui

import (
	"context"
	"testing"
	"time"

	"github.com/xilistudios/lele/pkg/agent"
	"github.com/xilistudios/lele/pkg/bus"
)

func TestPublishUserMessageCarriesTheTUIWorkDir(t *testing.T) {
	cfg := testModelConfig(t)
	msgBus := bus.NewMessageBus()
	al := agent.NewAgentLoop(cfg, msgBus)
	m := NewModel(cfg, al, al.SessionManager())
	m.workspacePath = "/where/the/tui/was/opened"
	m.currentKey = "tui:chat:workdir"

	m.publishUserMessage("hola")

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	msg, ok := msgBus.ConsumeInbound(ctx)
	if !ok {
		t.Fatal("no inbound message was published")
	}
	if got := msg.Metadata[bus.MetadataWorkDir]; got != m.workspacePath {
		t.Errorf("work dir metadata = %q, want %q", got, m.workspacePath)
	}
}
