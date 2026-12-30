package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/tools"
)

const (
	feedbackDeliveryInjected  = "injected"
	feedbackDeliveryQueued    = "queued"
	feedbackDeliveryContinued = "continued"

	feedbackChannel  = "feedback"
	feedbackSenderID = "operator-feedback"
)

func (al *AgentLoop) SendFeedback(sessionKey, content string) (string, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", fmt.Errorf("feedback content is required")
	}

	resolved := al.ResolveSessionKey(strings.TrimSpace(sessionKey))
	if resolved == "" {
		return "", fmt.Errorf("session key is required")
	}

	if al.isSessionProcessing(resolved) && al.enqueueMidTurnFeedback(resolved, content) {
		return feedbackDeliveryInjected, nil
	}

	if al.bus == nil {
		return "", fmt.Errorf("message bus unavailable for session %s", resolved)
	}

	published := al.bus.PublishInbound(bus.InboundMessage{
		Channel:    feedbackChannel,
		SenderID:   feedbackSenderID,
		ChatID:     resolved,
		SessionKey: resolved,
		Content:    content,
	})
	if !published {
		return "", fmt.Errorf("failed to queue feedback for session %s", resolved)
	}

	return feedbackDeliveryQueued, nil
}

func (al *AgentLoop) SendSubagentFeedback(ctx context.Context, sessionKey, taskID, content string) (string, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", fmt.Errorf("feedback content is required")
	}

	if al.toolCoordinator == nil {
		return "", fmt.Errorf("subagent task not found: %s", taskID)
	}

	task, ok := al.toolCoordinator.subagentTaskInSession(sessionKey, taskID)
	if !ok {
		return "", fmt.Errorf("subagent task not found: %s", taskID)
	}

	switch task.Status {
	case tools.SubagentStatusNeedsContext:
		if _, err := al.toolCoordinator.continueSubagentTaskInSession(ctx, sessionKey, taskID, content); err != nil {
			return "", fmt.Errorf("continuing subagent task %s: %w", taskID, err)
		}
		return feedbackDeliveryContinued, nil
	case tools.SubagentStatusRunning, tools.SubagentStatusPending:
		return al.toolCoordinator.queueSubagentFeedbackInSession(sessionKey, taskID, content)
	default:
		return "", fmt.Errorf("subagent task %s is not active (status: %s)", taskID, task.Status)
	}
}

func (mp *messageProcessorImpl) feedbackAgent(sessionKey string, routed *AgentInstance) *AgentInstance {
	if sessionAgentID, pinned := mp.al.sessionAgentOverride(sessionKey); pinned {
		if sessionAgent, ok := mp.al.registry.GetAgent(sessionAgentID); ok {
			return sessionAgent
		}
	}
	if sessionAgent := mp.al.agentForSession(sessionKey); sessionAgent != nil {
		return sessionAgent
	}
	return routed
}

func (al *AgentLoop) subagentParentSessionKey(task *tools.SubagentTask) string {
	if task == nil {
		return ""
	}
	if spawner := strings.TrimSpace(task.SpawnerSessionKey); spawner != "" {
		return al.ResolveSessionKey(spawner)
	}
	return al.ResolveSessionKey(strings.TrimSpace(task.OriginSessionKey))
}

func (al *AgentLoop) subagentTaskOwnedBySession(task *tools.SubagentTask, resolved string) bool {
	if task == nil || resolved == "" {
		return false
	}
	if al.subagentParentSessionKey(task) == resolved {
		return true
	}
	return al.ResolveSessionKey(strings.TrimSpace(task.OriginSessionKey)) == resolved
}

func (al *AgentLoop) StopSubagentTask(sessionKey, taskID string) bool {
	if al.toolCoordinator == nil {
		return false
	}
	return al.toolCoordinator.stopSubagentTaskInSession(sessionKey, taskID)
}
