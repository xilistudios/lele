package agent

import (
	"sort"

	"github.com/xilistudios/lele/pkg/channels"
	"github.com/xilistudios/lele/pkg/session"
	"github.com/xilistudios/lele/pkg/tools"
)

func (al *AgentLoop) subagentTasksBySessionKey() map[string][]channels.SubagentTaskInfo {
	bySessionKey := make(map[string][]channels.SubagentTaskInfo)
	seen := make(map[string]map[string]bool)

	markSeen := func(sessionKey, taskID string) {
		if seen[sessionKey] == nil {
			seen[sessionKey] = make(map[string]bool)
		}
		seen[sessionKey][taskID] = true
	}

	for _, task := range al.liveSubagentTasksSorted() {
		resolvedKey := al.subagentParentSessionKey(task)
		markSeen(resolvedKey, task.ID)
		markSeen(al.ResolveSessionKey(task.OriginSessionKey), task.ID)
		bySessionKey[resolvedKey] = append(bySessionKey[resolvedKey], liveSubagentTaskInfo(resolvedKey, task))
	}

	if al.registry == nil {
		return bySessionKey
	}

	visited := make(map[*session.SessionManager]bool)
	agentIDs := al.registry.ListAgentIDs()
	sort.Strings(agentIDs)
	for _, agentID := range agentIDs {
		agent, ok := al.registry.GetAgent(agentID)
		if !ok || agent == nil || agent.Sessions == nil || visited[agent.Sessions] {
			continue
		}
		visited[agent.Sessions] = true
		for parentKey, pasts := range agent.Sessions.SubagentSessionsByParent() {
			for _, past := range pasts {
				if seen[parentKey][past.TaskID] {
					continue
				}
				markSeen(parentKey, past.TaskID)
				bySessionKey[parentKey] = append(bySessionKey[parentKey], al.pastSubagentTaskInfo(agentID, past))
			}
		}
	}

	return bySessionKey
}

func (al *AgentLoop) liveSubagentTasksSorted() []*tools.SubagentTask {
	if al.toolCoordinator == nil {
		return nil
	}

	managers := al.toolCoordinator.GetSubagents()
	agentIDs := make([]string, 0, len(managers))
	for agentID := range managers {
		agentIDs = append(agentIDs, agentID)
	}
	sort.Strings(agentIDs)

	var ordered []*tools.SubagentTask
	for _, agentID := range agentIDs {
		manager := managers[agentID]
		if manager == nil {
			continue
		}
		ordered = append(ordered, sortedSubagentTasks(manager.ListTasks())...)
	}
	return ordered
}

func sortedSubagentTasks(list []*tools.SubagentTask) []*tools.SubagentTask {
	tasks := make([]*tools.SubagentTask, 0, len(list))
	for _, task := range list {
		if task == nil {
			continue
		}
		tasks = append(tasks, task)
	}
	sort.SliceStable(tasks, func(i, j int) bool {
		if tasks[i].Created != tasks[j].Created {
			return tasks[i].Created < tasks[j].Created
		}
		return tasks[i].ID < tasks[j].ID
	})
	return tasks
}

func liveSubagentTaskInfo(resolvedKey string, task *tools.SubagentTask) channels.SubagentTaskInfo {
	return channels.SubagentTaskInfo{
		TaskID:     task.ID,
		SessionKey: resolvedKey + ":" + task.ID,
		Label:      task.Label,
		AgentID:    task.AgentID,
		Status:     task.Status,
		Summary:    task.Summary,
		Created:    task.Created,
		Updated:    task.Updated,
		Iterations: task.Iterations,
	}
}

func (al *AgentLoop) pastSubagentTaskInfo(agentID string, past session.SubagentSessionInfo) channels.SubagentTaskInfo {
	status := past.Status
	if status == "" {
		status = tools.SubagentStatusCompleted
	}

	executor := past.AgentID
	if executor == "" {
		executor = al.subagentSessionPin(past.Key)
	}
	if executor == "" {
		executor = agentID
	}

	return channels.SubagentTaskInfo{
		TaskID:     past.TaskID,
		SessionKey: past.Key,
		Label:      past.Name,
		AgentID:    executor,
		Status:     status,
		Summary:    past.Summary,
		Created:    past.Created.UnixMilli(),
		Updated:    past.Updated.UnixMilli(),
		Iterations: past.Iterations,
	}
}
