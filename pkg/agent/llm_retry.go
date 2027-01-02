package agent

import (
	"strconv"
	"strings"
	"time"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/channels"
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

func (al *AgentLoop) publishLLMRetry(sessionKey, channel, chatID string, notice llmRetryNotice) {
	if al == nil || al.bus == nil {
		return
	}
	if strings.TrimSpace(channel) == "" || strings.TrimSpace(chatID) == "" {
		return
	}
	if constants.IsInternalChannel(channel) {
		return
	}

	if sessionKey != "" {
		al.lastLLMRetries.Store(sessionKey, notice)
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

func (al *AgentLoop) LastLLMRetry(sessionKey string) (*channels.WSLLMRetryPayload, bool) {
	if al == nil || sessionKey == "" {
		return nil, false
	}
	resolvedKey := al.ResolveSessionKey(sessionKey)
	raw, ok := al.lastLLMRetries.Load(resolvedKey)
	if !ok && resolvedKey != sessionKey {
		raw, ok = al.lastLLMRetries.Load(sessionKey)
	}
	if !ok {
		return nil, false
	}
	notice, ok := raw.(llmRetryNotice)
	if !ok {
		return nil, false
	}
	payload := &channels.WSLLMRetryPayload{
		SessionKey:  sessionKey,
		Attempt:     notice.Attempt,
		MaxAttempts: notice.Max,
		WaitMS:      notice.Wait.Milliseconds(),
		Provider:    notice.Provider,
		Model:       notice.Model,
	}
	if notice.Err != nil {
		payload.Error = truncateRunes(singleLine(notice.Err.Error()), llmRetryErrorRunes)
	}
	return payload, true
}

func (al *AgentLoop) clearLLMRetry(sessionKey string) {
	if al == nil || sessionKey == "" {
		return
	}
	al.lastLLMRetries.Delete(al.ResolveSessionKey(sessionKey))
	al.lastLLMRetries.Delete(sessionKey)
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func (lc *llmCaller) retryObserver(opts llmCallOptions) func(providers.RetryNotice) {
	return func(n providers.RetryNotice) {
		lc.al.publishLLMRetry(opts.sessionKey, opts.channel, opts.chatID, llmRetryNotice{
			Attempt:  n.Attempt,
			Max:      n.Max,
			Wait:     n.Wait,
			Provider: n.Provider,
			Model:    n.Model,
			Err:      n.Err,
		})
	}
}
