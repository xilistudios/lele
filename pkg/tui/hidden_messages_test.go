package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/xilistudios/lele/pkg/providers"
	"github.com/xilistudios/lele/pkg/tui/i18n"
)

func TestIsHiddenHistoryMessage(t *testing.T) {
	cases := []struct {
		name   string
		msg    providers.Message
		hidden bool
	}{
		{"loop guidance", providers.Message{Role: "user", Content: "⚠️ GUIDANCE: You have sent the same tool calls multiple times"}, true},
		{"plain guidance", providers.Message{Role: "user", Content: "GUIDANCE: use another approach"}, true},
		{"malformed tool call", providers.Message{Role: "user", Content: "⚠️ Your previous tool call was malformed and could not be parsed"}, true},
		{"compaction summary", providers.Message{Role: "user", Content: "## Summary of Previous Conversation\n\nolder turns"}, true},
		{"real user message", providers.Message{Role: "user", Content: "hola mundo"}, false},
		{"user message mentioning guidance", providers.Message{Role: "user", Content: "mira el GUIDANCE de la doc"}, false},
		{"assistant message with guidance text", providers.Message{Role: "assistant", Content: "⚠️ GUIDANCE: said by the model"}, false},
		{"tool result", providers.Message{Role: "tool", Content: "GUIDANCE: tool output"}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isHiddenHistoryMessage(tc.msg); got != tc.hidden {
				t.Fatalf("isHiddenHistoryMessage(%q) = %v, want %v", tc.msg.Content, got, tc.hidden)
			}
		})
	}
}

func TestView_HidesGuidanceMessages(t *testing.T) {
	forceTrueColor(t)
	m := newTestModel(t)

	const key = "tui:chat:hidden-guidance"
	m.sessionMgr.GetOrCreate(key)
	m.sessionMgr.AddMessage(key, "user", "pregunta real")
	m.sessionMgr.AddMessage(key, "assistant", "respuesta real")
	m.sessionMgr.AddMessage(key, "user", "⚠️ GUIDANCE: You have sent the same tool calls repeatedly, so this looks like a loop.")
	m.sessionMgr.AddMessage(key, "assistant", "sigo trabajando")
	m.sessionMgr.AddMessage(key, "user", "GUIDANCE: use another approach")
	m.sessionMgr.AddMessage(key, "user", "⚠️ Your previous tool call was malformed and could not be parsed")

	m.currentKey = key
	m.showWelcome = false
	m.forceGotoBottom = true
	m.reloadSessions()
	m.updateViewport()

	plain := ansi.Strip(renderedBase(m))

	if strings.Contains(plain, "GUIDANCE") {
		t.Fatalf("guidance message leaked into the transcript:\n%s", plain)
	}
	if strings.Contains(plain, "malformed") {
		t.Fatalf("synthetic malformed-tool message leaked into the transcript:\n%s", plain)
	}
	for _, want := range []string{"pregunta real", "respuesta real", "sigo trabajando"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("transcript is missing %q:\n%s", want, plain)
		}
	}
	youLabel := i18n.T("tui.you")
	youLines := 0
	for _, line := range strings.Split(plain, "\n") {
		if strings.TrimSpace(line) == youLabel {
			youLines++
		}
	}
	if youLines != 1 {
		t.Fatalf("transcript shows %d %q role lines, want 1 (only the real user message):\n%s", youLines, youLabel, plain)
	}
}
