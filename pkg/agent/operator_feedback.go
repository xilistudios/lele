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

	feedbackChannel  = "cli"
	feedbackSenderID = "cli-feedback"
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

	task, ok := al.toolCoordinator.getSubagentTask(taskID)
	if !ok {
		return "", fmt.Errorf("subagent task not found: %s", taskID)
	}

	switch task.Status {
	case tools.SubagentStatusNeedsContext:
		if _, err := al.toolCoordinator.continueSubagentTask(ctx, al.ResolveSessionKey(sessionKey), taskID, content); err != nil {
			return "", err
		}
		return feedbackDeliveryContinued, nil
	case tools.SubagentStatusRunning, tools.SubagentStatusPending:
		return al.toolCoordinator.queueSubagentFeedback(taskID, content)
	default:
		return "", fmt.Errorf("subagent task %s is not active (status: %s)", taskID, task.Status)
	}
}

func (al *AgentLoop) StopSubagentTask(taskID string) bool {
	if al.toolCoordinator == nil {
		return false
	}
	return al.toolCoordinator.stopSubagentTask(taskID)
}
