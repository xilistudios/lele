package agent

import (
	"sort"

	"github.com/xilistudios/lele/pkg/channels"
	"github.com/xilistudios/lele/pkg/tools"
)

func (al *AgentLoop) ActiveSessions() []channels.ActiveSessionInfo {
	ap := al.providable
	if ap == nil {
		return nil
	}

	subagentsBySession := al.subagentTasksBySessionKey()

	sessions := ap.ListAllSessions()
	result := make([]channels.ActiveSessionInfo, 0, len(sessions))
	for _, entry := range sessions {
		processing := ap.IsSessionProcessing(entry.Key)
		subagents := activeSubagentTasks(subagentsBySession[al.ResolveSessionKey(entry.Key)])
		if !processing && len(subagents) == 0 {
			continue
		}
		result = append(result, channels.ActiveSessionInfo{
			SessionKey: entry.Key,
			Name:       ap.GetName(entry.Key),
			AgentID:    ap.GetSessionAgent(entry.Key),
			Model:      ap.GetSessionModel(entry.Key),
			Processing: processing,
			Updated:    ap.GetUpdated(entry.Key),
			Subagents:  subagents,
		})
	}

	sort.SliceStable(result, func(i, j int) bool {
		return result[i].Updated.After(result[j].Updated)
	})

	return result
}

func activeSubagentTasks(tasks []channels.SubagentTaskInfo) []channels.SubagentTaskInfo {
	active := make([]channels.SubagentTaskInfo, 0, len(tasks))
	for _, task := range tasks {
		if subagentStatusIsActive(task.Status) {
			active = append(active, task)
		}
	}
	return active
}

func subagentStatusIsActive(status string) bool {
	switch status {
	case tools.SubagentStatusRunning, tools.SubagentStatusPending, tools.SubagentStatusNeedsContext:
		return true
	}
	return false
}
