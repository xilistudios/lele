package channels

import (
	"bytes"
	"testing"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/voice"
)

// Audit R4-05 review MINOR-3: the gateway wires the voice transcriber once, at
// startup. ReloadConfig rebuilds the Telegram, Discord, Slack and OneBot
// channels with a nil transcriber, so after any config save voice notes arrive
// untranscribed.

func newTestManagerForTranscriberReload(t *testing.T) *Manager {
	t.Helper()

	t.Setenv("LELE_CONFIG_DIR", t.TempDir())

	return newTranscriberReloadManager(t)
}

func newTranscriberReloadManager(t *testing.T) *Manager {
	t.Helper()

	cfg := &config.Config{}
	cfg.Channels.Telegram.Enabled = true
	cfg.Channels.Telegram.Token = "123456:" + string(bytes.Repeat([]byte("a"), 35))
	cfg.Channels.Discord.Enabled = true
	cfg.Channels.Discord.Token = "discord-token"
	cfg.Channels.Slack.Enabled = true
	cfg.Channels.Slack.BotToken = "xoxb-test-bot-token"
	cfg.Channels.Slack.AppToken = "xapp-test-app-token"
	cfg.Channels.OneBot.Enabled = true
	cfg.Channels.OneBot.WSUrl = "ws://127.0.0.1:3001"

	m, err := NewManager(cfg, bus.NewMessageBus(), nil, nil)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	return m
}

func transcriberOf(t *testing.T, m *Manager, channelName string) *voice.GroqTranscriber {
	t.Helper()

	ch, ok := m.GetChannel(channelName)
	if !ok {
		t.Fatalf("channel %q not found in manager", channelName)
	}
	switch c := ch.(type) {
	case *TelegramChannel:
		return c.transcriber
	case *DiscordChannel:
		return c.transcriber
	case *SlackChannel:
		return c.transcriber
	case *OneBotChannel:
		return c.transcriber
	default:
		t.Fatalf("channel %q has type %T, which cannot transcribe", channelName, ch)
		return nil
	}
}

var transcriberChannels = []string{"telegram", "discord", "slack", "onebot"}

func TestReloadConfig_PreservesTranscriber(t *testing.T) {
	m := newTestManagerForTranscriberReload(t)
	transcriber := voice.NewGroqTranscriber("groq-key", "https://api.groq.example/v1")

	m.SetTranscriber(transcriber)

	for _, name := range transcriberChannels {
		if got := transcriberOf(t, m, name); got != transcriber {
			t.Fatalf("SetTranscriber: %s channel has no transcriber", name)
		}
	}

	reloaded := newTranscriberReloadManager(t)
	if err := m.ReloadConfig(reloaded.config); err != nil {
		t.Fatalf("ReloadConfig() error = %v", err)
	}

	for _, name := range transcriberChannels {
		if got := transcriberOf(t, m, name); got != transcriber {
			t.Fatalf("R4-05 sibling: the %s channel lost the voice transcriber after ReloadConfig; voice notes would arrive untranscribed until a restart", name)
		}
	}
}

func TestSetTranscriber_PersistsReference(t *testing.T) {
	m := newTestManagerForTranscriberReload(t)
	transcriber := voice.NewGroqTranscriber("groq-key", "https://api.groq.example/v1")

	m.SetTranscriber(transcriber)

	if m.transcriber != transcriber {
		t.Fatal("SetTranscriber did not persist the transcriber on Manager.transcriber")
	}
}
