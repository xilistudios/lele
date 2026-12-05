package tools

import (
	"encoding/json"
	"strings"

	"github.com/xilistudios/lele/pkg/logger"
	"github.com/xilistudios/lele/pkg/providers"
)

const (
	defaultToolLoopMaxIterations = 150
	toolLoopUnlimitedIterations  = -1
	toolLoopRepeatGuidanceAt     = 3
	toolLoopRepeatStopAt         = 12
)

const toolLoopRepeatedCallsGuidanceContent = "\u26a0\ufe0f GUIDANCE: You have sent the same tool calls repeatedly, so this looks like a loop. " +
	"The previous identical calls were already executed and their results are in the conversation history. " +
	"Stop repeating them and either analyze the results you already have, try a different approach, or return a final response."

const toolLoopRepeatedCallsContent = "STATUS: not_done\nSUMMARY: The run was stopped because the same tool calls kept repeating\nDETAILS:\nThe subagent issued the same tool calls repeatedly without changing its approach. The run was stopped to avoid an unbounded loop; the results of the earlier calls are in the conversation history."

type toolLoopRepeatVerdict int

const (
	toolLoopRepeatProgressing toolLoopRepeatVerdict = iota
	toolLoopRepeatGuidance
	toolLoopRepeatStop
)

var toolLoopWaitPollTools = map[string]struct{}{
	"wait_for_subagent":          {},
	"sleep":                      {},
	"get_background_exec_output": {},
	"list_background_execs":      {},
	"list_active_subagents":      {},
}

func isToolLoopWaitPollCalls(calls []providers.ToolCall) bool {
	if len(calls) == 0 {
		return false
	}
	for _, call := range calls {
		if _, ok := toolLoopWaitPollTools[call.Name]; !ok {
			return false
		}
	}
	return true
}

type toolLoopRepeatGuard struct {
	lastSignature string
	count         int
}

func (g *toolLoopRepeatGuard) Observe(calls []providers.ToolCall) toolLoopRepeatVerdict {
	signature := toolCallsSignature(calls)
	if signature == "" {
		g.Reset()
		return toolLoopRepeatProgressing
	}
	if signature == g.lastSignature {
		g.count++
	} else {
		g.lastSignature = signature
		g.count = 1
	}

	if isToolLoopWaitPollCalls(calls) {
		return toolLoopRepeatProgressing
	}

	switch {
	case g.count >= toolLoopRepeatStopAt:
		return toolLoopRepeatStop
	case g.count%toolLoopRepeatGuidanceAt == 0:
		return toolLoopRepeatGuidance
	default:
		return toolLoopRepeatProgressing
	}
}

func (g *toolLoopRepeatGuard) Reset() {
	g.lastSignature = ""
	g.count = 0
}

func toolCallsSignature(calls []providers.ToolCall) string {
	parts := make([]string, 0, len(calls))
	for _, call := range calls {
		args, _ := json.Marshal(call.Arguments)
		parts = append(parts, call.Name+"("+string(args)+")")
	}
	return strings.Join(parts, "|")
}

func logRepeatedToolCalls(verdict toolLoopRepeatVerdict, guard *toolLoopRepeatGuard, iteration int, sessionKey string) {
	logger.WarnCF("toolloop", "Detected repeated tool calls in the tool loop",
		map[string]any{
			"verdict":     verdictName(verdict),
			"repetitions": guard.count,
			"iteration":   iteration,
			"session_key": sessionKey,
			"signature":   guard.lastSignature,
		})
}

func verdictName(verdict toolLoopRepeatVerdict) string {
	switch verdict {
	case toolLoopRepeatStop:
		return "stop"
	case toolLoopRepeatGuidance:
		return "guidance"
	default:
		return "progressing"
	}
}
