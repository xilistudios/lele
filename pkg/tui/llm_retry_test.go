package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/tui/i18n"
)

func llmRetryEvent(chatID string, meta map[string]string) outboundMsg {
	return outboundMsg{msg: bus.OutboundMessage{
		Channel:  "native",
		ChatID:   chatID,
		Event:    "llm.retry",
		Metadata: meta,
	}}
}

func TestLLMRetryNoticeIsShownWhileTheRequestIsRetried(t *testing.T) {
	t.Cleanup(func() { i18n.InitWithLanguage("en") })

	m := newTestModel(t)
	i18n.InitWithLanguage("en")
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m = updated.(*Model)

	key := "native:chat:llm-retry"
	m.sessionMgr.GetOrCreate(key)
	m.currentKey = key
	m.showWelcome = false
	m.processing = true
	m.startTime = time.Now()

	updated, _ = m.Update(llmRetryEvent(key, map[string]string{
		"attempt":      "2",
		"max_attempts": "10",
		"wait_ms":      "8000",
		"error":        "429 Too Many Requests",
		"provider":     "nanogpt",
		"model":        "moonshotai/kimi-k2",
	}))
	m = updated.(*Model)

	squashed := squashBox(ansi.Strip(m.View()))
	for _, want := range []string{i18n.T("tui.llmRetry"), "2/10", "8s", "429 Too Many Requests"} {
		if !strings.Contains(squashed, squashBox(want)) {
			t.Fatalf("retry feedback missing %q from the frame:\n%s", want, ansi.Strip(m.View()))
		}
	}
}

func TestLLMRetryNoticeIsClearedOnceTheModelAnswers(t *testing.T) {
	t.Cleanup(func() { i18n.InitWithLanguage("en") })

	m := newTestModel(t)
	i18n.InitWithLanguage("en")
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m = updated.(*Model)

	key := "native:chat:llm-retry-clear"
	m.sessionMgr.GetOrCreate(key)
	m.currentKey = key
	m.showWelcome = false
	m.processing = true
	m.startTime = time.Now()

	updated, _ = m.Update(llmRetryEvent(key, map[string]string{
		"attempt":      "1",
		"max_attempts": "3",
		"wait_ms":      "500",
		"error":        "timeout",
	}))
	m = updated.(*Model)

	updated, _ = m.Update(outboundMsg{msg: bus.OutboundMessage{
		Channel:   "native",
		ChatID:    key,
		Event:     "message.stream",
		MessageID: "msg-1",
		Content:   "here is your answer",
	}})
	m = updated.(*Model)

	if notice := squashBox(ansi.Strip(m.View())); strings.Contains(notice, "1/3") {
		t.Fatalf("stale retry feedback survived the answer:\n%s", ansi.Strip(m.View()))
	}
}

func TestLLMRetryNoticeIgnoresOtherChats(t *testing.T) {
	m := newTestModel(t)
	key := "native:chat:llm-retry-other"
	m.sessionMgr.GetOrCreate(key)
	m.currentKey = key

	updated, _ := m.Update(llmRetryEvent("native:chat:different", map[string]string{
		"attempt":      "1",
		"max_attempts": "3",
		"wait_ms":      "500",
		"error":        "429",
	}))
	m = updated.(*Model)

	if m.currentToolAction != "" {
		t.Errorf("another chat's retry leaked into this one: %q", m.currentToolAction)
	}
}
