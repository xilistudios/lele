package agent

import (
	"strconv"
	"strings"
	"time"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/constants"
	"github.com/xilistudios/lele/pkg/providers"
)

const (
	llmRetryEvent      = "llm.retry"
	llmRetryErrorRunes = 300
)

type llmRetryNotice struct {
	Attempt  int
	Max      int
	Wait     time.Duration
	Provider string
	Model    string
	Err      error
}

func (al *AgentLoop) publishLLMRetry(channel, chatID string, notice llmRetryNotice) {
	if al == nil || al.bus == nil {
		return
	}
	if strings.TrimSpace(channel) == "" || strings.TrimSpace(chatID) == "" {
		return
	}
	if constants.IsInternalChannel(channel) {
		return
	}

	errText := ""
	if notice.Err != nil {
		errText = truncateRunes(singleLine(notice.Err.Error()), llmRetryErrorRunes)
	}

	al.bus.PublishOutbound(bus.OutboundMessage{
		Channel: channel,
		ChatID:  chatID,
		Event:   llmRetryEvent,
		Metadata: map[string]string{
			"attempt":      strconv.Itoa(notice.Attempt),
			"max_attempts": strconv.Itoa(notice.Max),
			"wait_ms":      strconv.FormatInt(notice.Wait.Milliseconds(), 10),
			"error":        errText,
			"provider":     notice.Provider,
			"model":        notice.Model,
		},
	})
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func (lc *llmCaller) retryObserver(opts llmCallOptions) func(providers.RetryNotice) {
	return func(n providers.RetryNotice) {
		lc.al.publishLLMRetry(opts.channel, opts.chatID, llmRetryNotice{
			Attempt:  n.Attempt,
			Max:      n.Max,
			Wait:     n.Wait,
			Provider: n.Provider,
			Model:    n.Model,
			Err:      n.Err,
		})
	}
}
