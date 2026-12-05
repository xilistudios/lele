package notices

const (
	Sender = "lele"

	TruncatedResponse       = "⚠️ Response truncated: the model hit `max_tokens` — raise `max_tokens` or ask it to continue."
	SubagentTruncatedAnswer = "the subagent's final answer was truncated (max_tokens)"
)

func SystemNotice(sender, content string) string {
	return "[System: " + sender + "] " + content
}

func TruncatedResponseMessage() string {
	return SystemNotice(Sender, TruncatedResponse)
}

func SubagentTruncatedAnswerMessage() string {
	return SystemNotice(Sender, SubagentTruncatedAnswer)
}
