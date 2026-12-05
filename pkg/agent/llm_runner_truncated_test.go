package agent

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/channels"
	"github.com/xilistudios/lele/pkg/providers"
)

func indexOfContent(msgs []bus.OutboundMessage, content string) int {
	for i := range msgs {
		if msgs[i].Content == content {
			return i
		}
	}
	return -1
}

func countOutbound(msgs []bus.OutboundMessage, label string) int {
	count := 0
	for i := range msgs {
		if outboundLabel(msgs[i]) == label {
			count++
		}
	}
	return count
}

func truncationNotices(msgs []bus.OutboundMessage) []bus.OutboundMessage {
	var out []bus.OutboundMessage
	for _, msg := range msgs {
		if msg.Content == truncatedResponseNotice || strings.Contains(msg.Content, truncatedResponseNotice) {
			out = append(out, msg)
		}
	}
	return out
}

func truncationNoticeMessages(history []providers.Message, answer string) []providers.Message {
	var out []providers.Message
	for _, msg := range history {
		if msg.Role == "assistant" && msg.Content == answer {
			continue
		}
		if strings.Contains(msg.Content, truncatedResponseNotice) {
			out = append(out, msg)
		}
	}
	return out
}

func assistantContents(history []providers.Message) []string {
	var out []string
	for _, msg := range history {
		if msg.Role == "assistant" {
			out = append(out, msg.Content)
		}
	}
	return out
}

func truncatedTestProvider(finishReason string) *discardScriptedProvider {
	return &discardScriptedProvider{script: []*providers.LLMResponse{
		{Content: "The answer is 42, and the explana", FinishReason: finishReason, ToolCalls: []providers.ToolCall{}},
	}}
}

func TestRunAgentLoop_TruncatedResponseNoticesOnceOnChatChannels(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.MaxIterations = 10

	const sessionKey = "test-session"
	const answer = "The answer is 42, and the explana"
	agent.Provider = truncatedTestProvider(providers.FinishReasonTruncated)

	opts := processOptions{
		SessionKey:      sessionKey,
		Channel:         "telegram",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi",
		DefaultResponse: "Default fallback",
		SendResponse:    true,
		MessageID:       "m1",
	}

	if _, err := runner.runAgentLoop(context.Background(), agent, opts); err != nil {
		t.Fatalf("runAgentLoop returned an error: %v", err)
	}

	msgs := drainOutbound(al.bus)
	notices := truncationNotices(msgs)
	if len(notices) != 1 {
		t.Fatalf("truncation notices published = %d, want 1; events: %v", len(notices), labelsOf(msgs))
	}
	notice := notices[0]
	if notice.Channel != opts.Channel {
		t.Errorf("notice channel = %q, want %q", notice.Channel, opts.Channel)
	}
	if notice.ChatID != opts.ChatID {
		t.Errorf("notice chat_id = %q, want %q", notice.ChatID, opts.ChatID)
	}
	if notice.Metadata["reason"] != "max_tokens" {
		t.Errorf("notice reason = %q, want max_tokens", notice.Metadata["reason"])
	}
	if answerIdx := indexOfContent(msgs, answer); answerIdx < 0 {
		t.Fatalf("the answer was never published; events: %v", labelsOf(msgs))
	} else if answerIdx > indexOfContent(msgs, notice.Content) {
		t.Fatalf("the truncation notice was published before the answer; events: %v", labelsOf(msgs))
	}

	history := agent.Sessions.GetHistory(sessionKey)
	stored := truncationNoticeMessages(history, answer)
	if len(stored) != 1 {
		t.Fatalf("stored truncation notices = %d, want 1; history: %+v", len(stored), history)
	}
	if !stored[0].ExcludeFromContext {
		t.Error("stored truncation notice is not excluded from context: the model would read it back next turn")
	}

	contents := assistantContents(history)
	if len(contents) != 1 || contents[0] != answer {
		t.Fatalf("stored assistant contents = %v, want exactly [%q]", contents, answer)
	}
}

func TestRunAgentLoop_TruncatedStreamedResponseKeepsTheAnswerIntact(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.MaxIterations = 10

	const sessionKey = "test-session"
	const answer = "The answer is 42, and the explana"
	agent.Provider = truncatedTestProvider(providers.FinishReasonLength)

	opts := processOptions{
		SessionKey:      sessionKey,
		Channel:         channels.ChannelName,
		ChatID:          "test-chat-id",
		UserMessage:     "Hi",
		DefaultResponse: "Default fallback",
		SendResponse:    true,
		MessageID:       "m1",
	}

	if _, err := runner.runAgentLoop(context.Background(), agent, opts); err != nil {
		t.Fatalf("runAgentLoop returned an error: %v", err)
	}

	msgs := drainOutbound(al.bus)
	if indexOfOutbound(msgs, "message.stream:m1") < 0 {
		t.Fatalf("the turn did not stream, so the test proves nothing; events: %v", labelsOf(msgs))
	}
	if notices := truncationNotices(msgs); len(notices) != 0 {
		t.Fatalf("the native channel got %d outbound notices, want 0 (it renders the stored notice instead); events: %v",
			len(notices), labelsOf(msgs))
	}

	finalIdx := indexOfContent(msgs, answer)
	if finalIdx < 0 {
		t.Fatalf("the answer was never published; events: %v", labelsOf(msgs))
	}
	streamsBeforeFinal := 0
	for i := finalIdx + 1; i < len(msgs); i++ {
		if msgs[i].Event == "message.stream" {
			streamsBeforeFinal++
		}
	}
	if streamsBeforeFinal != 0 {
		t.Fatalf("%d stream frames were published after the final answer, so the answer would be shown twice; events: %v",
			streamsBeforeFinal, labelsOf(msgs))
	}

	refreshes := 0
	for _, msg := range msgs[finalIdx+1:] {
		if msg.Event == "history.updated" && msg.Metadata["reason"] == "truncated_response" {
			refreshes++
		}
	}
	if refreshes != 1 {
		t.Fatalf("history refresh requests after the answer = %d, want 1 so the client renders the stored notice; events: %v",
			refreshes, labelsOf(msgs))
	}

	history := agent.Sessions.GetHistory(sessionKey)
	stored := truncationNoticeMessages(history, answer)
	if len(stored) != 1 {
		t.Fatalf("stored truncation notices = %d, want 1; history: %+v", len(stored), history)
	}
	if stored[0].Role != "user" {
		t.Errorf("stored notice role = %q, want user (a system notice)", stored[0].Role)
	}
	if !strings.HasPrefix(stored[0].Content, "[System: ") {
		t.Errorf("stored notice = %q, want a [System: …] notice", stored[0].Content)
	}
	if !stored[0].ExcludeFromContext {
		t.Error("stored truncation notice is not excluded from context: the model would read it back next turn")
	}

	contents := assistantContents(history)
	if len(contents) != 1 || contents[0] != answer {
		t.Fatalf("stored assistant contents = %v, want exactly [%q]", contents, answer)
	}
}

func TestRunAgentLoop_CompleteResponsePublishesNoTruncationNotice(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.MaxIterations = 10

	const sessionKey = "test-session"
	const answer = "The answer is 42."
	agent.Provider = truncatedTestProvider("stop")
	agent.Provider.(*discardScriptedProvider).script[0].Content = answer

	opts := processOptions{
		SessionKey:      sessionKey,
		Channel:         "telegram",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi",
		DefaultResponse: "Default fallback",
		SendResponse:    true,
		MessageID:       "m1",
	}

	if _, err := runner.runAgentLoop(context.Background(), agent, opts); err != nil {
		t.Fatalf("runAgentLoop returned an error: %v", err)
	}

	msgs := drainOutbound(al.bus)
	if notices := truncationNotices(msgs); len(notices) != 0 {
		t.Fatalf("truncation notices published = %d for a complete response, want 0; events: %v",
			len(notices), labelsOf(msgs))
	}

	history := agent.Sessions.GetHistory(sessionKey)
	if stored := truncationNoticeMessages(history, answer); len(stored) != 0 {
		t.Fatalf("stored truncation notices = %d for a complete response, want 0; history: %+v", len(stored), history)
	}
	contents := assistantContents(history)
	if len(contents) != 1 || contents[0] != answer {
		t.Fatalf("stored assistant contents = %v, want exactly [%q]", contents, answer)
	}
}
func TestRunAgentLoop_TruncatedResponseOnASilentTurnSendsNothing(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.MaxIterations = 10

	const sessionKey = "test-session"
	const answer = "The answer is 42, and the explana"
	agent.Provider = truncatedTestProvider(providers.FinishReasonLength)

	opts := processOptions{
		SessionKey:      sessionKey,
		Channel:         "telegram",
		ChatID:          "test-chat-id",
		UserMessage:     "Hi",
		DefaultResponse: "Default fallback",
		SendResponse:    false,
		MessageID:       "m1",
	}

	if _, err := runner.runAgentLoop(context.Background(), agent, opts); err != nil {
		t.Fatalf("runAgentLoop returned an error: %v", err)
	}

	msgs := drainOutbound(al.bus)
	if notices := truncationNotices(msgs); len(notices) != 0 {
		t.Fatalf("a silent turn published %d truncation notice(s) the user never asked for; events: %v",
			len(notices), labelsOf(msgs))
	}
	if idx := indexOfContent(msgs, answer); idx >= 0 {
		t.Fatalf("a silent turn published the answer at index %d; events: %v", idx, labelsOf(msgs))
	}

	history := agent.Sessions.GetHistory(sessionKey)
	stored := truncationNoticeMessages(history, answer)
	if len(stored) != 1 {
		t.Fatalf("stored truncation notices = %d, want 1 (the history keeps it even when nothing is sent); history: %+v",
			len(stored), history)
	}
	if !stored[0].ExcludeFromContext {
		t.Error("stored truncation notice is not excluded from context: the model would read it back next turn")
	}
}
func TestRunAgentLoop_TruncationNoticeIsNeverFedBackToTheModel(t *testing.T) {
	al, tmpDir := createLLMRunnerTestAgentLoop(t)
	defer os.RemoveAll(tmpDir)

	runner := newLLMRunner(al)
	runner.retryWait = instantRetryWait
	agent := createLLMRunnerTestAgentInstance(t, tmpDir)
	agent.MaxIterations = 10

	const sessionKey = "test-session"
	const truncatedAnswer = "The answer is 42, and the explana"
	const completeAnswer = "The answer is 42."
	provider := &discardScriptedProvider{script: []*providers.LLMResponse{
		{Content: truncatedAnswer, FinishReason: providers.FinishReasonLength, ToolCalls: []providers.ToolCall{}},
		{Content: completeAnswer, FinishReason: "stop", ToolCalls: []providers.ToolCall{}},
	}}
	agent.Provider = provider

	opts := processOptions{
		SessionKey:      sessionKey,
		Channel:         "telegram",
		ChatID:          "test-chat-id",
		UserMessage:     "First question",
		DefaultResponse: "Default fallback",
		SendResponse:    true,
		MessageID:       "m1",
	}
	if _, err := runner.runAgentLoop(context.Background(), agent, opts); err != nil {
		t.Fatalf("turn 1 returned an error: %v", err)
	}

	followUp := opts
	followUp.UserMessage = "Follow-up question"
	followUp.MessageID = "m2"
	if _, err := runner.runAgentLoop(context.Background(), agent, followUp); err != nil {
		t.Fatalf("turn 2 returned an error: %v", err)
	}

	if calls := provider.calls(); calls != 2 {
		t.Fatalf("provider calls = %d, want 2 (one per turn)", calls)
	}
	turnTwo := provider.messagesAt(1)
	if len(turnTwo) == 0 {
		t.Fatal("the second turn never reached the provider")
	}

	var sawAnswer, sawFollowUp bool
	for _, msg := range turnTwo {
		if strings.Contains(msg.Content, truncatedResponseNotice) {
			t.Fatalf("the truncation notice was fed back to the model on the next turn: %+v", msg)
		}
		if msg.Role == "assistant" && msg.Content == truncatedAnswer {
			sawAnswer = true
		}
		if msg.Role == "user" && strings.Contains(msg.Content, "Follow-up question") {
			sawFollowUp = true
		}
	}
	if !sawAnswer {
		t.Fatalf("the next turn lost the previous answer; messages: %+v", turnTwo)
	}
	if !sawFollowUp {
		t.Fatalf("the next turn lost the follow-up message; messages: %+v", turnTwo)
	}

	history := agent.Sessions.GetHistory(sessionKey)
	if stored := truncationNoticeMessages(history, truncatedAnswer); len(stored) != 1 {
		t.Fatalf("stored truncation notices = %d, want 1 (the user still sees it); history: %+v", len(stored), history)
	}
}
