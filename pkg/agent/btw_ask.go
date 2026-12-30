package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/providers"
)

const (
	btwChannel     = "btw"
	btwAnswerEvent = "btw.answer"

	btwTranscriptMessageLimit = 40
	btwUserChars              = 1500
	btwAssistantChars         = 1500
	btwToolChars              = 500
	btwToolCallArgsChars      = 200
	btwOtherChars             = 500

	btwWireSessionSuffix = ":btw"

	btwAnswerMaxTokens   = 1024
	btwAnswerTemperature = 0.3

	btwObserverUnavailable = "ask is not available with CLI-subprocess providers; configure an API provider"

	btwObserverPrompt = "You are a read-only observer of an AI agent session. " +
		"Answer the operator's question about this session concisely and factually, " +
		"using ONLY the provided transcript and live status. " +
		"You cannot perform actions and must never claim to perform or change anything. " +
		"If the provided transcript and live status do not contain the answer, say so explicitly."
)

func (al *AgentLoop) AskAboutSession(ctx context.Context, sessionKey, question string) (string, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return "", fmt.Errorf("question is required")
	}

	resolved := al.ResolveSessionKey(strings.TrimSpace(sessionKey))
	if resolved == "" {
		return "", fmt.Errorf("session key is required")
	}

	ap := al.providable
	if ap == nil || !ap.HasMessages(resolved) {
		return "", fmt.Errorf("session %s not found or has no history", resolved)
	}

	agent := al.agentForSession(resolved)
	if agent == nil || agent.Provider == nil {
		return "", fmt.Errorf("no provider available for session %s", resolved)
	}

	transcript := btwTranscript(ap.GetHistoryView(resolved))
	status := btwLiveStatus(ap, resolved)

	messages := []providers.Message{
		{Role: "system", Content: btwObserverPrompt},
		{Role: "user", Content: btwObserverRequest(status, transcript, question)},
	}

	answer, err := btwAnswer(ctx, al, agent, resolved, messages)
	if err != nil {
		return "", err
	}

	al.publishBtwAnswer(resolved, question, answer)
	return answer, nil
}

func btwAnswer(ctx context.Context, al *AgentLoop, agent *AgentInstance, sessionKey string, messages []providers.Message) (string, error) {
	model := al.sessionManager.ModelForSession(agent, sessionKey)
	if cm := al.cfg().CompactionModel(); cm != "" {
		model = cm
	}

	provider := agent.Provider
	apiModel := providers.StripProviderPrefix(model)
	if ref := providers.ParseModelRef(model, ""); ref != nil && ref.Provider != "" {
		agentRef := providers.ParseModelRef(agent.Model, "")
		if agentRef == nil || agentRef.Provider != ref.Provider {
			selected, err := providers.CreateProviderForCandidate(al.cfg(), ref.Provider)
			if err != nil {
				return "", fmt.Errorf("btw provider for model %s: %w", model, err)
			}
			provider = selected
			defer providers.CloseProvider(selected)
		}
	}

	if btwProviderCanRunCommands(provider) {
		observer, observerModel, err := btwObserverAPIProvider(al.cfg())
		if err != nil {
			return "", err
		}
		provider = observer
		apiModel = observerModel
		defer providers.CloseProvider(observer)
	}

	opts := providers.WithWireSessionID(map[string]interface{}{
		"max_tokens":  btwAnswerMaxTokens,
		"temperature": btwAnswerTemperature,
	}, sessionKey+btwWireSessionSuffix)

	resp, err := providers.ChatIdle(ctx, provider, messages, nil, apiModel, opts)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "temperature") {
		delete(opts, "temperature")
		resp, err = providers.ChatIdle(ctx, provider, messages, nil, apiModel, opts)
	}
	if err != nil {
		return "", fmt.Errorf("btw answer failed: %w", err)
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		return "", fmt.Errorf("btw answer produced empty result")
	}

	return strings.TrimSpace(resp.Content), nil
}

func btwProviderCanRunCommands(provider providers.LLMProvider) bool {
	switch provider.(type) {
	case *providers.CodexCliProvider:
		return true
	}
	return false
}

func btwObserverAPIProvider(cfg *config.Config) (providers.LLMProvider, string, error) {
	observer, err := providers.CreateProvider(cfg)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", btwObserverUnavailable, err)
	}
	if btwProviderCanRunCommands(observer) {
		providers.CloseProvider(observer)
		return nil, "", errors.New(btwObserverUnavailable)
	}

	defaults := cfg.Agents.Defaults
	model := providers.StripProviderPrefix(cfg.Providers.ResolveModelAlias(defaults.Model, defaults.Provider))
	if model == "" {
		model = observer.GetDefaultModel()
	}
	return observer, model, nil
}

func (al *AgentLoop) publishBtwAnswer(sessionKey, question, answer string) {
	if al.bus == nil {
		return
	}

	al.bus.PublishOutbound(bus.OutboundMessage{
		Channel: btwChannel,
		ChatID:  sessionKey,
		Event:   btwAnswerEvent,
		Content: answer,
		Metadata: map[string]string{
			"session_key": sessionKey,
			"question":    question,
		},
	})
}

func btwObserverRequest(status, transcript, question string) string {
	return "=== LIVE STATUS ===\n" + status +
		"\n=== TRANSCRIPT ===\n" + transcript +
		"\n=== QUESTION ===\n" + question
}

func btwLiveStatus(ap *agentProvidableImpl, sessionKey string) string {
	inputTokens, outputTokens, contextWindow := ap.GetTokenCounts(sessionKey)
	subagents := activeSubagentTasks(ap.GetSessionSubagents(sessionKey))

	var sb strings.Builder
	fmt.Fprintf(&sb, "processing: %t\n", ap.IsSessionProcessing(sessionKey))
	fmt.Fprintf(&sb, "agent: %s\n", ap.GetSessionAgent(sessionKey))
	fmt.Fprintf(&sb, "model: %s\n", ap.GetSessionModel(sessionKey))
	fmt.Fprintf(&sb, "tokens: input=%d output=%d context_window=%d\n", inputTokens, outputTokens, contextWindow)

	if len(subagents) == 0 {
		sb.WriteString("active_subagents: none\n")
		return sb.String()
	}

	sb.WriteString("active_subagents:\n")
	for _, task := range subagents {
		fmt.Fprintf(&sb, "- %s [%s] %s\n", task.TaskID, task.Status, task.Label)
	}
	return sb.String()
}

func btwTranscript(history []providers.Message) string {
	if len(history) > btwTranscriptMessageLimit {
		history = history[len(history)-btwTranscriptMessageLimit:]
	}

	var lines []string
	for _, msg := range history {
		lines = append(lines, btwTranscriptLines(msg)...)
	}
	return strings.Join(lines, "\n") + "\n"
}

func btwTranscriptLines(msg providers.Message) []string {
	var lines []string
	if content := truncateForObserver(msg.TextOnlyContent(), btwContentLimit(msg.Role)); content != "" {
		lines = append(lines, strings.ToUpper(btwRoleLabel(msg.Role))+": "+content)
	}
	for _, call := range msg.ToolCalls {
		lines = append(lines, "TOOL CALL: "+btwToolCallLine(call))
	}
	return lines
}

func btwRoleLabel(role string) string {
	if trimmed := strings.TrimSpace(role); trimmed != "" {
		return trimmed
	}
	return "unknown"
}

func btwContentLimit(role string) int {
	switch strings.TrimSpace(role) {
	case "user":
		return btwUserChars
	case "assistant":
		return btwAssistantChars
	case "tool":
		return btwToolChars
	}
	return btwOtherChars
}

func btwToolCallLine(call providers.ToolCall) string {
	name := call.Name
	args := ""
	if call.Function != nil {
		if name == "" {
			name = call.Function.Name
		}
		args = call.Function.Arguments
	}
	if name == "" {
		name = "unknown"
	}
	return name + "(" + truncateForObserver(args, btwToolCallArgsChars) + ")"
}

func truncateForObserver(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}
