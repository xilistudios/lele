package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/xilistudios/lele/pkg/bus"
	"github.com/xilistudios/lele/pkg/config"
	lelecontext "github.com/xilistudios/lele/pkg/context"
	"github.com/xilistudios/lele/pkg/group"
	"github.com/xilistudios/lele/pkg/logger"
	"github.com/xilistudios/lele/pkg/providers"
	"github.com/xilistudios/lele/pkg/routing"
	"github.com/xilistudios/lele/pkg/session"
)

type commandHandler interface {
	handleCommand(ctx context.Context, msg bus.InboundMessage) (string, bool)
}

type commandHandlerImpl struct {
	al *AgentLoop
}

func newCommandHandler(al *AgentLoop) *commandHandlerImpl {
	return &commandHandlerImpl{al: al}
}

var handledCommands = []string{
	"/agent",
	"/clear",
	"/compact",
	"/goal",
	"/group",
	"/list",
	"/model",
	"/new",
	"/show",
	"/status",
	"/stop",
	"/subagents",
	"/switch",
	"/think",
	"/toggle",
	"/verbose",
}

func HandledCommands() []string {
	out := make([]string, len(handledCommands))
	copy(out, handledCommands)
	return out
}

func (ch *commandHandlerImpl) handleCommand(ctx context.Context, msg bus.InboundMessage) (string, bool) {
	content := strings.TrimSpace(msg.Content)
	if !strings.HasPrefix(content, "/") {
		return "", false
	}

	parts := strings.Fields(content)
	if len(parts) == 0 {
		return "", false
	}

	cmd := parts[0]
	args := parts[1:]
	route := ch.al.registry.ResolveRoute(routing.RouteInput{
		Channel:    msg.Channel,
		AccountID:  msg.Metadata["account_id"],
		Peer:       extractPeer(msg),
		ParentPeer: extractParentPeer(msg),
		GuildID:    msg.Metadata["guild_id"],
		TeamID:     msg.Metadata["team_id"],
	})

	agent, ok := ch.al.registry.GetAgent(route.AgentID)
	if !ok {
		agent = ch.al.registry.GetDefaultAgent()
	}
	sessionKey := route.SessionKey
	if msg.SessionKey != "" {
		sessionKey = msg.SessionKey
	}
	baseSessionKey := sessionKey
	sessionKey = ch.al.ResolveSessionKey(sessionKey)
	if sessionAgentID, pinned := ch.al.sessionAgentOverride(sessionKey); pinned {
		if sessionAgent, ok := ch.al.registry.GetAgent(sessionAgentID); ok {
			agent = sessionAgent
		}
	}

	switch cmd {
	case "/new":
		return ch.handleNewCommand(agent, baseSessionKey), true
	case "/toggle":
		return ch.handleToggleCommand(args), true
	case "/clear":
		if agent != nil {
			if err := ch.al.resetAgentSession(agent, sessionKey); err != nil {
				return fmt.Sprintf("❌ Failed to clear conversation: %s", err.Error()), true
			}
		}
		return "✅ Conversation cleared.", true
	case "/status":
		return ch.formatStatusResponse(agent, sessionKey, msg.Channel), true
	case "/model":
		return ch.handleModelCommand(agent, sessionKey, args), true
	case "/verbose":
		return ch.handleVerboseCommand(sessionKey), true
	case "/think":
		return ch.handleThinkCommand(sessionKey, args), true
	case "/agent":
		return ch.handleAgentCommand(baseSessionKey, args), true
	case "/subagents":
		return formatSubagentsCommand(ctx, ch.al.toolCoordinator, sessionKey, args), true
	case "/stop":
		subagentCount, groupCount, procCount := ch.al.toolCoordinator.cancelSessionTree(sessionKey)
		cancelled := ch.al.toolCoordinator.cancelSession(sessionKey)
		_, goalPaused := ch.al.stopGoalLoop(sessionKey)
		return formatStopAgentResponse(subagentCount, groupCount, procCount, goalPaused, cancelled, sessionKey), true
	case "/show":
		if len(args) < 1 {
			return "Usage: /show [model|channel|agents]", true
		}
		switch args[0] {
		case "model":
			defaultAgent := ch.al.registry.GetDefaultAgent()
			if defaultAgent == nil {
				return "No default agent configured", true
			}
			return fmt.Sprintf("Current model: %s", defaultAgent.Model), true
		case "channel":
			return fmt.Sprintf("Current channel: %s", msg.Channel), true
		case "agents":
			agentIDs := ch.al.registry.ListAgentIDs()
			return fmt.Sprintf("Registered agents: %s", strings.Join(agentIDs, ", ")), true
		default:
			return fmt.Sprintf("Unknown show target: %s", args[0]), true
		}
	case "/list":
		if len(args) < 1 {
			return "Usage: /list [models|channels|agents]", true
		}
		switch args[0] {
		case "models":
			return "Available models: configured in config.json per agent", true
		case "channels":
			if ch.al.channelManager == nil {
				return "Channel manager not initialized", true
			}
			channels := ch.al.channelManager.GetEnabledChannels()
			if len(channels) == 0 {
				return "No channels enabled", true
			}
			return fmt.Sprintf("Enabled channels: %s", strings.Join(channels, ", ")), true
		case "agents":
			agentIDs := ch.al.registry.ListAgentIDs()
			return fmt.Sprintf("Registered agents: %s", strings.Join(agentIDs, ", ")), true
		default:
			return fmt.Sprintf("Unknown list target: %s", args[0]), true
		}
	case "/switch":
		if len(args) < 3 || args[1] != "to" {
			return "Usage: /switch [model|channel] to <name>", true
		}
		target := args[0]
		value := args[2]
		switch target {
		case "model":
			defaultAgent := ch.al.registry.GetDefaultAgent()
			if defaultAgent == nil {
				return "No default agent configured", true
			}
			oldModel := defaultAgent.Model
			defaultAgent.Model = value
			return fmt.Sprintf("Switched model from %s to %s", oldModel, value), true
		case "channel":
			if ch.al.channelManager == nil {
				return "Channel manager not initialized", true
			}
			if _, exists := ch.al.channelManager.GetChannel(value); !exists && value != "cli" {
				return fmt.Sprintf("Channel '%s' not found or not enabled", value), true
			}
			return fmt.Sprintf("Switched target channel to %s", value), true
		default:
			return fmt.Sprintf("Unknown switch target: %s", target), true
		}
	case "/compact":
		if agent == nil {
			return "No agent available for compaction", true
		}
		if ch.al.sessionManager == nil {
			return "Session manager not available for compaction", true
		}
		if agent.Sessions.GetTotalMessageCount(sessionKey) <= 4 {
			return "📭 Not enough messages to compact (need 5+).", true
		}
		ch.al.bus.PublishOutbound(bus.OutboundMessage{
			Channel: msg.Channel,
			ChatID:  msg.ChatID,
			Content: "🔄 Compacting conversation history...",
		})
		stats := ch.al.sessionManager.summarizeSession(agent, sessionKey)
		if stats == nil {
			return "❌ Compaction failed or nothing to compact.", true
		}
		return fmt.Sprintf("📊 Memory compacted:\n• Messages: %d → %d (dropped %d)\n• Tokens: ~%d → ~%d (saved ~%d)",
			stats.BeforeMessages, stats.AfterMessages, stats.DroppedMessages,
			stats.BeforeTokens, stats.AfterTokens, stats.SavedTokens), true
	case "/group":
		callerID := route.AgentID
		if agent != nil {
			callerID = agent.ID
		}
		return ch.handleGroupCommand(ctx, msg, callerID, strings.Join(args, " ")), true
	case "/goal":
		return ch.handleGoalCommand(ctx, msg.Channel, msg.ChatID, sessionKey, args), true
	}

	return "", false
}

func (ch *commandHandlerImpl) handleNewCommand(agent *AgentInstance, sessionKey string) string {
	if agent == nil {
		return "No default agent configured"
	}
	agentModel := agent.Model
	if agentModel == "" {
		agentModel = ch.al.cfg().Agents.Defaults.Model
	}
	ch.al.startFreshConversation(sessionKey, agent.ID, agentModel)
	if agent.ContextBuilder != nil {
		agent.ContextBuilder.ResetMemoryContext()
		agent.ContextBuilder.ClearLoadedSkills(sessionKey)
	}
	return lelecontext.ContextRefreshedMessage
}

func (ch *commandHandlerImpl) handleToggleCommand(args []string) string {
	if len(args) != 1 {
		return "Usage: /toggle [ephemeral]"
	}

	switch args[0] {
	case "ephemeral":
		return ch.al.ToggleEphemeral()
	default:
		return fmt.Sprintf("Unknown toggle target: %s", args[0])
	}
}

func (ch *commandHandlerImpl) handleModelCommand(agent *AgentInstance, sessionKey string, args []string) string {
	if agent == nil {
		return "No default agent configured"
	}
	currentModel := ch.al.sessionManager.ModelForSession(agent, sessionKey)
	if len(args) == 0 {
		return fmt.Sprintf("Current model: %s\n\nUse /model <name> to change.\nUse /models to see available options.", currentModel)
	}
	next := ch.al.cfg().Providers.ResolveModelAlias(args[0], ch.al.cfg().Agents.Defaults.Provider)
	if sessionKey == "" {
		return "Model switching requires a session context. Please start a conversation first."
	}
	ch.al.sessionModels.Store(sessionKey, next)
	return fmt.Sprintf("Model changed for this chat: %s -> %s", currentModel, next)
}

func (ch *commandHandlerImpl) handleVerboseCommand(sessionKey string) string {
	if sessionKey == "" {
		return "Verbose mode requires a session context. Please start a conversation first."
	}
	newLevel := ch.al.verboseManager.CycleLevel(sessionKey)
	switch newLevel {
	case session.VerboseOff:
		return "🔇 Verbose mode **OFF**\nTool execution notifications are hidden."
	case session.VerboseBasic:
		return "🛠️ Verbose mode **BASIC**\nYou will see simplified tool execution notifications."
	case session.VerboseFull:
		return "📋 Verbose mode **FULL**\nYou will see detailed tool execution and results."
	}
	return "Unknown verbose level"
}

// thinkLevels is the ordered /think cycle, shared with config validation.
var thinkLevels = config.ThinkingLevels

func (ch *commandHandlerImpl) handleThinkCommand(sessionKey string, args []string) string {
	if sessionKey == "" {
		return "Think mode requires a session context. Please start a conversation first."
	}

	providable := ch.al.GetProvidable()

	if len(args) > 0 {
		level := strings.ToLower(args[0])
		if !providable.SetThinkLevel(sessionKey, level) {
			return fmt.Sprintf("❌ Unknown think level: %s\nValid levels: default, %s", args[0], strings.Join(config.ThinkingLevels, ", "))
		}
		return thinkLevelResponse(level)
	}

	current := providable.GetThinkLevel(sessionKey)
	next := "low"
	for i, l := range thinkLevels {
		if l == current {
			next = thinkLevels[(i+1)%len(thinkLevels)]
			break
		}
	}
	providable.SetThinkLevel(sessionKey, next)
	return thinkLevelResponse(next)
}

func thinkLevelResponse(level string) string {
	switch level {
	case "default", "none":
		return "🧠 Think mode **DEFAULT**\nOverride cleared; using thinking level from agent configuration."
	case "off":
		return "🧠 Think mode **OFF**\nUsing default reasoning level from agent configuration."
	case "low":
		return "💡 Think mode **LOW**\nMinimal reasoning effort for fast responses."
	case "medium":
		return "🤔 Think mode **MEDIUM**\nBalanced reasoning effort."
	case "high":
		return "🧩 Think mode **HIGH**\nHigh reasoning effort for complex tasks."
	case "xhigh":
		return "🔬 Think mode **XHIGH**\nExtra-high reasoning effort for very complex tasks."
	case "max":
		return "🔥 Think mode **MAX**\nMaximum reasoning effort for the hardest tasks."
	}
	return "Unknown think level"
}

func (ch *commandHandlerImpl) handleAgentCommand(sessionKey string, args []string) string {
	if sessionKey == "" {
		return "Agent switching requires a session context. Please start a conversation first."
	}

	if len(args) == 0 {
		agentList := ch.al.registry.ListAgentIDs()
		if len(agentList) == 0 {
			return "No agents configured."
		}

		var lines []string
		lines = append(lines, "🤖 Available agents:")
		for _, id := range agentList {
			if agent, ok := ch.al.registry.GetAgent(id); ok {
				name := agent.Name
				if name == "" {
					name = id
				}
				lines = append(lines, fmt.Sprintf("- %s (%s)", id, name))
			}
		}
		lines = append(lines, "")
		lines = append(lines, "Use /agent <agent_id> to switch.")
		return strings.Join(lines, "\n")
	}

	agentID := args[0]

	agent, ok := ch.al.registry.GetAgent(agentID)
	if !ok {
		return fmt.Sprintf("❌ Agent not found: %s", agentID)
	}

	agentModel := agent.Model
	if agentModel == "" {
		agentModel = ch.al.cfg().Agents.Defaults.Model
	}
	ch.al.startFreshConversation(sessionKey, agentID, agentModel)

	agentName := agent.Name
	if agentName == "" {
		agentName = agentID
	}

	return fmt.Sprintf("🤖 Agent changed to: %s\n🧠 Using model: %s", agentName, agentModel)
}

func (ch *commandHandlerImpl) formatStatusResponse(agent *AgentInstance, sessionKey, originChannel string) string {
	if agent == nil {
		return "No default agent configured"
	}
	currentModel := ch.al.sessionManager.ModelForSession(agent, sessionKey)
	providerName := ch.al.cfg().Agents.Defaults.Provider
	if idx := strings.Index(currentModel, "/"); idx > 0 {
		providerName = currentModel[:idx]
	}
	apiKey := ""
	if provider, ok := ch.al.cfg().Providers.GetNamed(providerName); ok {
		apiKey = provider.APIKey
		if len(apiKey) > 10 {
			apiKey = apiKey[:6] + "…" + apiKey[len(apiKey)-4:]
		}
	}

	inputTokens, outputTokens := agent.Sessions.GetTokenCounts(sessionKey)
	totalTokens := inputTokens + outputTokens

	history := agent.Sessions.GetHistoryView(sessionKey)
	historyTokens := ch.al.sessionManager.EstimateTokens(history)
	summary := agent.Sessions.GetSummary(sessionKey)
	summaryTokens := 0
	if summary != "" && !hasSummaryMessage(history, summary) {
		summaryTokens = ch.al.sessionManager.EstimateTokens([]providers.Message{{Role: "user", Content: summary}})
	}

	systemPrompt := agent.ContextBuilder.BuildSystemPromptForSessionWithFolder(sessionKey, originChannel)
	systemTokens := ch.al.sessionManager.EstimateTokens([]providers.Message{{Role: "system", Content: systemPrompt}})

	contextTokens := systemTokens + summaryTokens + historyTokens

	contextWindow := ch.al.getSessionContextWindow(sessionKey)
	contextPercent := contextTokens * 100 / contextWindow
	if contextPercent > 100 {
		contextPercent = 100
	}

	thinkLevel := ch.al.GetProvidable().GetEffectiveThinkLevel(sessionKey)

	return fmt.Sprintf("lele %s\nGateway version: %s\n🧠 Model: %s · 🔑 api-key %s\n🧮 Tokens: ~%d in / ~%d out (~%d total)\n📚 Context: ~%d/%d (%d%%)\n🧵 Session: %s\n⚙️ Runtime: %s · Think: %s",
		gatewayVersion(), gatewayVersion(), currentModel, apiKey, inputTokens, outputTokens, totalTokens, contextTokens, contextWindow, contextPercent, sessionKey, originChannel, thinkLevel)
}

func gatewayVersion() string {
	return GatewayVersion()
}

func extractPeer(msg bus.InboundMessage) *routing.RoutePeer {
	peerKind := msg.Metadata["peer_kind"]
	if peerKind == "" {
		return nil
	}
	peerID := msg.Metadata["peer_id"]
	if peerID == "" {
		if peerKind == "direct" {
			peerID = msg.SenderID
		} else {
			peerID = msg.ChatID
		}
	}
	return &routing.RoutePeer{Kind: peerKind, ID: peerID}
}

func extractParentPeer(msg bus.InboundMessage) *routing.RoutePeer {
	parentKind := msg.Metadata["parent_peer_kind"]
	parentID := msg.Metadata["parent_peer_id"]
	if parentKind == "" || parentID == "" {
		return nil
	}
	return &routing.RoutePeer{Kind: parentKind, ID: parentID}
}

func (ch *commandHandlerImpl) handleGroupCommand(ctx context.Context, msg bus.InboundMessage, callerAgentID, args string) string {
	if !ch.al.cfg().GroupsFeatureEnabled() {
		return "❌ groups are disabled — enable them in config: groups.enabled = true"
	}

	args = strings.TrimSpace(args)
	if args == "" {
		return "Uso: /group [list|status|stop|start] [opciones]\n" +
			"  /group list - Lista grupos activos\n" +
			"  /group status [id] - Estado de un grupo\n" +
			"  /group stop [id] - Detener un grupo\n" +
			"  /group start <profileID> <task> - Iniciar desde perfil\n" +
			"  /group start --agents a,b --strategy moa <task> - Modo ad-hoc"
	}

	parts := strings.Fields(args)
	subcmd := parts[0]
	rest := ""
	if len(parts) > 1 {
		rest = strings.Join(parts[1:], " ")
	}

	switch subcmd {
	case "help":
		return ch.handleGroupCommand(ctx, msg, callerAgentID, "")
	case "list":
		return ch.handleGroupListCommand()
	case "status":
		return ch.handleGroupStatusCommand(strings.TrimSpace(rest))
	case "stop":
		return ch.handleGroupStopCommand(strings.TrimSpace(rest))
	case "start":
		return ch.handleGroupStartCommand(ctx, msg, callerAgentID, rest)
	default:
		return fmt.Sprintf("Subcomando desconocido: %s\nUsa /group help para ver los comandos disponibles.", subcmd)
	}
}

func (ch *commandHandlerImpl) tagGroupSession(groupID, task, targetChatID string) {
	sessionKey := "group:" + groupID
	p := ch.al.GetProvidable()
	if p == nil {
		return
	}
	if err := p.SetSessionMode(sessionKey, "group"); err != nil {
		logger.WarnCF("agent", "Failed to set group session mode", map[string]interface{}{"session_key": sessionKey, "error": err.Error()})
	}
	_ = p.AddSessionMessage(sessionKey, providers.Message{Role: "user", Content: task})
	if targetChatID != "" {
		_ = p.SetSessionMode(targetChatID, "group")
		_ = p.AddSessionMessage(targetChatID, providers.Message{Role: "user", Content: task})
	}
}

func (ch *commandHandlerImpl) handleGroupListCommand() string {
	states := ch.al.GroupManager().List()
	if len(states) == 0 {
		return "📭 No hay grupos activos."
	}
	var lines []string
	lines = append(lines, "👥 Grupos activos:")
	for _, gs := range states {
		lines = append(lines, fmt.Sprintf("  • %s | strategy=%s | status=%s | participantes=%d | turnos=%d | tokens=%d",
			gs.ID, gs.Strategy, gs.Status, len(gs.Participants), len(gs.Transcript), gs.TotalTokens))
	}
	return strings.Join(lines, "\n")
}

func (ch *commandHandlerImpl) handleGroupStatusCommand(id string) string {
	if id == "" {
		return ch.handleGroupListCommand()
	}
	gs, ok := ch.al.GroupManager().Status(id)
	if !ok {
		return fmt.Sprintf("❌ Grupo no encontrado: %s", id)
	}
	var lines []string
	lines = append(lines, fmt.Sprintf("👥 Grupo: %s", gs.ID))
	lines = append(lines, fmt.Sprintf("  Estrategia: %s", gs.Strategy))
	lines = append(lines, fmt.Sprintf("  Estado: %s", gs.Status))
	lines = append(lines, fmt.Sprintf("  Tarea: %s", gs.Task))
	lines = append(lines, "  Participantes:")
	for _, p := range gs.Participants {
		role := p.Role
		if role == "" {
			role = "(sin rol)"
		}
		lines = append(lines, fmt.Sprintf("    - %s [%s]", p.AgentID, role))
	}
	lines = append(lines, fmt.Sprintf("  Turnos: %d", len(gs.Transcript)))
	lines = append(lines, fmt.Sprintf("  Tokens totales: %d", gs.TotalTokens))
	if t, ok := gs.LastTurn(); ok {
		lastContent := t.Content
		if len(lastContent) > 200 {
			lastContent = lastContent[:200] + "..."
		}
		lines = append(lines, fmt.Sprintf("  Último turno (%s): %s", t.Label, lastContent))
	}
	return strings.Join(lines, "\n")
}

func (ch *commandHandlerImpl) handleGroupStopCommand(id string) string {
	if id == "" {
		return "Uso: /group stop <grupo_id>"
	}
	if ch.al.GroupManager().Stop(id) {
		return fmt.Sprintf("⏹ Grupo detenido: %s", id)
	}
	return fmt.Sprintf("❌ Grupo no encontrado: %s", id)
}

func (ch *commandHandlerImpl) handleGroupStartCommand(ctx context.Context, msg bus.InboundMessage, callerAgentID, args string) string {
	args = strings.TrimSpace(args)
	if args == "" {
		return "Uso: /group start <profileID> <task>\n" +
			"  o: /group start --agents a,b --strategy moa <task>"
	}

	parts := strings.Fields(args)
	if len(parts) == 0 {
		return "Uso: /group start <profileID> <task>"
	}

	isAdHoc := false
	for _, p := range parts {
		if p == "--agents" {
			isAdHoc = true
			break
		}
	}

	if isAdHoc {
		return ch.handleGroupStartAdHoc(ctx, msg, callerAgentID, parts)
	}
	return ch.handleGroupStartProfile(ctx, msg, callerAgentID, parts)
}

func (ch *commandHandlerImpl) handleGroupStartAdHoc(ctx context.Context, msg bus.InboundMessage, callerAgentID string, parts []string) string {
	agentsFlag := ""
	strategy := config.StrategyRoundRobin
	rounds := 0
	moderator := ""
	parallel := false
	var taskParts []string

	i := 0
	for i < len(parts) {
		switch parts[i] {
		case "--agents":
			if i+1 < len(parts) {
				i++
				agentsFlag = parts[i]
			}
		case "--strategy":
			if i+1 < len(parts) {
				i++
				strategy = parts[i]
			}
		case "--rounds":
			if i+1 < len(parts) {
				i++
				fmt.Sscanf(parts[i], "%d", &rounds)
			}
		case "--moderator":
			if i+1 < len(parts) {
				i++
				moderator = parts[i]
			}
		case "--parallel":
			parallel = true
		default:
			taskParts = append(taskParts, parts[i])
		}
		i++
	}

	if agentsFlag == "" {
		return "❌ --agents es requerido. Ejemplo: /group start --agents agent1,agent2 --strategy moa <task>"
	}

	agentIDs := strings.Split(agentsFlag, ",")
	for i := range agentIDs {
		agentIDs[i] = strings.TrimSpace(agentIDs[i])
	}
	if len(agentIDs) == 0 {
		return "❌ Se requiere al menos un agente."
	}

	if !config.ValidStrategy(strategy) {
		return fmt.Sprintf("❌ Estrategia inválida: %s. Usa: round_robin, moa, moderator, pipeline", strategy)
	}

	task := strings.TrimSpace(strings.Join(taskParts, " "))
	if task == "" {
		return "❌ Se requiere una tarea. Ejemplo: /group start --agents a,b --strategy moa <task>"
	}

	var denied []string
	for _, aid := range agentIDs {
		if !ch.al.registry.CanSpawnSubagent(callerAgentID, aid) {
			denied = append(denied, aid)
		}
	}
	if len(denied) > 0 {
		return fmt.Sprintf("❌ Sin permiso para participar con: %s", strings.Join(denied, ", "))
	}

	participants := make([]group.Participant, 0, len(agentIDs))
	for _, aid := range agentIDs {
		role := ""
		if aid == moderator {
			if strategy == config.StrategyMoA {
				role = group.RoleAggregator
			} else if strategy == config.StrategyModerator {
				role = group.RoleModerator
			}
		} else {
			role = group.RoleProposer
		}
		participants = append(participants, group.Participant{
			AgentID: aid,
			Role:    role,
			Label:   aid,
		})
	}

	opts := group.GroupOptions{
		Rounds:    rounds,
		Parallel:  parallel,
		Moderator: moderator,

		OriginSenderID: msg.SenderID,
	}

	groupID := group.NewGroupID("adhoc")
	_, err := ch.al.GroupManager().Start(ctx, groupID, "", task, strategy, participants, opts, msg.Channel, msg.ChatID)
	if err != nil {
		return fmt.Sprintf("❌ Error al iniciar grupo: %s", err.Error())
	}
	ch.tagGroupSession(groupID, task, msg.ChatID)
	return fmt.Sprintf("✅ Grupo iniciado: %s\nEstrategia: %s · Participantes: %d\nLos turnos se mostrarán aquí en streaming. Usa /group stop %s para detenerlo.",
		groupID, strategy, len(participants), groupID)
}

func (ch *commandHandlerImpl) handleGroupStartProfile(ctx context.Context, msg bus.InboundMessage, callerAgentID string, parts []string) string {
	profileID := parts[0]
	task := ""
	if len(parts) > 1 {
		task = strings.TrimSpace(strings.Join(parts[1:], " "))
	}
	if task == "" {
		return fmt.Sprintf("❌ Se requiere una tarea. Uso: /group start %s <task>", profileID)
	}

	var profile *config.GroupProfile
	for i := range ch.al.cfg().Groups.List {
		if ch.al.cfg().Groups.List[i].ID == profileID {
			profile = &ch.al.cfg().Groups.List[i]
			break
		}
	}
	if profile == nil {
		return fmt.Sprintf("❌ Perfil de grupo no encontrado: %s\nUsa /group start --agents a,b --strategy moa <task> para ad-hoc.", profileID)
	}

	var denied []string
	for _, aid := range profile.Participants {
		if !ch.al.registry.CanSpawnSubagent(callerAgentID, aid) {
			denied = append(denied, aid)
		}
	}
	if len(denied) > 0 {
		return fmt.Sprintf("❌ Sin permiso para participar con: %s", strings.Join(denied, ", "))
	}

	participants := make([]group.Participant, 0, len(profile.Participants))
	for _, aid := range profile.Participants {
		role := ""
		if aid == profile.Moderator {
			if profile.Strategy == config.StrategyMoA {
				role = group.RoleAggregator
			} else if profile.Strategy == config.StrategyModerator {
				role = group.RoleModerator
			}
		} else {
			role = group.RoleProposer
		}
		participants = append(participants, group.Participant{
			AgentID: aid,
			Role:    role,
			Label:   aid,
		})
	}

	opts := group.GroupOptions{
		Rounds:           profile.Rounds,
		MaxTurns:         profile.MaxTurns,
		Parallel:         profile.Parallel,
		Moderator:        profile.Moderator,
		StopKeywords:     profile.StopKeywords,
		MaxTokensPerTurn: profile.MaxTokensPerTurn,
		TotalTokenBudget: profile.TotalTokenBudget,

		OriginSenderID: msg.SenderID,
	}

	groupID := group.NewGroupID(profile.ID)
	_, err := ch.al.GroupManager().Start(ctx, groupID, profile.ID, task, profile.Strategy, participants, opts, msg.Channel, msg.ChatID)
	if err != nil {
		return fmt.Sprintf("❌ Error al iniciar grupo: %s", err.Error())
	}
	ch.tagGroupSession(groupID, task, msg.ChatID)
	return fmt.Sprintf("✅ Grupo iniciado: %s\nEstrategia: %s · Participantes: %d\nLos turnos se mostrarán aquí en streaming. Usa /group stop %s para detenerlo.",
		groupID, profile.Strategy, len(participants), groupID)
}

func (ch *commandHandlerImpl) handleGoalCommand(ctx context.Context, channel, chatID, sessionKey string, args []string) string {
	gm := ch.al.GoalManager()
	if gm == nil {
		return "❌ Goal manager not initialized."
	}

	if len(args) == 0 {
		goal := gm.Get(sessionKey)
		if goal != nil {
			return goal.FormatStatus()
		}
		return "🎯 Uso: /goal <texto del objetivo>\n" +
			"   Establece un objetivo persistente que el agente perseguirá automáticamente.\n\n" +
			"Subcomandos:\n" +
			"  /goal status  - Ver estado del objetivo actual\n" +
			"  /goal pause   - Pausar el loop\n" +
			"  /goal resume  - Reanudar un objetivo pausado\n" +
			"  /goal clear   - Eliminar el objetivo\n\n" +
			"Ejemplo: /goal Fix every lint error in src/ and verify the build passes"
	}

	subcmd := args[0]
	switch subcmd {
	case "status":
		goal := gm.Get(sessionKey)
		if goal == nil {
			return "📭 No hay objetivo activo para esta sesión."
		}
		return goal.FormatStatus()

	case "pause":
		if gm.Pause(sessionKey) {
			return "⏸️ Objetivo pausado. Usa /goal resume para reanudar."
		}
		return "❌ No hay objetivo activo para pausar."

	case "resume":
		if gm.Resume(sessionKey) {
			goal := gm.Get(sessionKey)
			return fmt.Sprintf("▶️ Objetivo reanudado.\n%s", goal.FormatStatus())
		}
		return "❌ No hay objetivo pausado para reanudar."

	case "clear":
		if gm.Clear(sessionKey) {
			return "🗑️ Objetivo eliminado."
		}
		return "❌ No hay objetivo activo para eliminar."

	default:
		goalText := strings.Join(args, " ")
		maxTurns := DefaultGoalMaxTurns

		parts := strings.Fields(goalText)
		var textParts []string
		for i := 0; i < len(parts); i++ {
			if parts[i] == "--turns" && i+1 < len(parts) {
				fmt.Sscanf(parts[i+1], "%d", &maxTurns)
				i++
			} else {
				textParts = append(textParts, parts[i])
			}
		}
		goalText = strings.Join(textParts, " ")

		if goalText == "" {
			return "❌ Se requiere un texto para el objetivo. Uso: /goal <texto>"
		}

		goal := gm.Set(sessionKey, goalText, maxTurns)
		ch.kickoffGoalTurn(ctx, "", channel, chatID, sessionKey, goalText)
		return fmt.Sprintf("🎯 Objetivo establecido:\n%s\n\nEl agente continuará trabajando automáticamente hacia este objetivo después de cada turno.\nCualquier mensaje tuyo interrumpirá el loop. Usa /goal clear para cancelarlo.",
			goal.FormatStatus())
	}
}

func (ch *commandHandlerImpl) kickoffGoalTurn(ctx context.Context, senderID, channel, chatID, sessionKey, goalText string) {
	if channel == "" {
		channel = "native"
	}
	if senderID == "" {
		senderID = "tui"
	}

	prompt := fmt.Sprintf(
		"[GOAL KICKOFF]\n"+
			"A new persistent goal has just been set for this session:\n\n🎯 %s\n\n"+
			"Begin working on this goal now. Take the first concrete step. Do NOT ask for confirmation.",
		goalText,
	)

	ch.al.bus.PublishInbound(bus.InboundMessage{
		Channel:    channel,
		SenderID:   senderID,
		ChatID:     chatID,
		Content:    prompt,
		SessionKey: sessionKey,
	})
}
