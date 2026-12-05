package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/xilistudios/lele/pkg/tui/i18n"
)

func (m *Model) modalTitleFor(mode modalType) string {
	switch mode {
	case ModalAgent:
		return i18n.T("tui.selectAgent")
	case ModalModel:
		return i18n.T("tui.selectModel")
	case ModalSessions:
		return i18n.T("tui.selectChat")
	case ModalSubagents:
		return i18n.T("tui.selectSubagent")
	case ModalThink:
		return i18n.T("tui.selectThinkLevel")
	case ModalLang:
		return i18n.T("tui.selectLanguage")
	case ModalLangRemote:
		return i18n.T("tui.languages.downloadMore")
	case ModalBackgroundExecs:
		return i18n.T("tui.backgroundProcesses")
	case ModalCron:
		return i18n.T("tui.cronJobs")
	case ModalSecrets:
		return m.secretsHeader()
	case ModalProviders:
		return i18n.T("tui.selectProvider")
	case ModalProviderDetail:
		return i18n.T("tui.providerDetail")
	case ModalAddProvider:
		return i18n.T("tui.addProvider")
	case ModalAddModel:
		return i18n.T("tui.addModel")
	case ModalEditModel:
		return i18n.T("tui.editModel")
	case ModalEditProvider:
		return i18n.T("tui.editProvider")
	case ModalAddSecret:
		return i18n.T("tui.addSecret")
	case ModalSkills:
		return i18n.T("tui.skills")
	case ModalSkillInstall:
		return i18n.T("tui.installSkill")
	case ModalSkillPicker:
		return i18n.T("tui.selectSkills")
	case ModalCommands:
		return i18n.T("tui.commands")
	case ModalMCP:
		return i18n.T("tui.mcp")
	case ModalMCPDetail:
		return i18n.T("tui.mcpDetail")
	case ModalMCPAuth:
		return i18n.T("tui.mcpAuth")
	case ModalMCPAdd:
		return i18n.T("tui.mcpAdd")
	case ModalConnectOAuth:
		return i18n.T("tui.connectOAuthTitle")
	case ModalCommandDetail:
		return i18n.T("tui.commands.detail")
	case ModalAddCommand:
		if m.commandsEditKey != "" {
			return i18n.T("tui.commands.edit")
		}
		return i18n.T("tui.commands.new")
	case ModalSettings, ModalSettingsAgents, ModalSettingsAgentEdit,
		ModalSettingsSystem, ModalSettingsSystemEdit, ModalSettingsTUI:
		title := i18n.T("tui.settings.title")
		switch mode {
		case ModalSettingsAgents:
			title += " › " + i18n.T("tui.settings.agents")
		case ModalSettingsAgentEdit:
			agentLabel := i18n.T("tui.settings.agentDefaults")
			if m.settingsAgentID != "" {
				agentLabel = m.settingsAgentID
			}
			title += " › " + i18n.T("tui.settings.agents") + " › " + agentLabel
		case ModalSettingsSystem:
			title += " › " + i18n.T("tui.settings.system")
		case ModalSettingsSystemEdit:
			title += " › " + i18n.T("tui.settings.system") + " › " + m.systemSettingsTitle()
		case ModalSettingsTUI:
			title += " › " + i18n.T("tui.settings.interface")
		}
		return title
	}
	return ""
}

func (m *Model) renderActiveModal() string {
	if m.modalMode == ModalBackgroundExecs && m.bgExecViewMode {
		return m.renderBgExecOutput()
	}
	if m.modalMode == ModalCron && m.cronDetailMode {
		return m.renderCronDetail()
	}
	if m.modalMode == ModalSecrets && m.secretsDetailMode {
		return m.renderSecretDetail()
	}

	title := m.modalTitleFor(m.modalMode)

	switch m.modalMode {
	case ModalAddProvider, ModalAddModel, ModalEditModel, ModalEditProvider, ModalAddSecret:
		return m.renderFormModal(title, m.formStepNames())
	case ModalSecrets:
		return m.renderSecretsList(title)
	case ModalSkillInstall:
		return m.renderFormModal(title, []string{i18n.T("tui.skillRepoPlaceholder")})
	case ModalSkillPicker:
		return m.renderSkillPicker(title)
	case ModalLangRemote:
		return m.renderLangRemote(title)
	case ModalCommandDetail:
		return m.renderCommandDetail()
	case ModalMCPDetail:
		return m.renderMCPDetail()
	case ModalMCPAuth:
		return m.renderMCPAuth()
	case ModalMCPAdd:
		return m.renderMCPAddModal()
	case ModalConnectOAuth:
		return m.renderConnectOAuth()
	case ModalAddCommand:
		if m.formStepIndex == commandTemplateStep {
			return m.renderCommandTemplateStep(title)
		}
		return m.renderFormModal(title, m.formStepNames())
	case ModalSettingsTUI:
		return m.renderTUISettings(title)
	case ModalSettingsAgents:
		if m.settingsEditField != "" {
			return m.renderAgentEditInput()
		}
		return m.renderModal(title)
	case ModalSettingsAgentEdit:
		if m.subagentPickerActive {
			return m.renderSubagentPicker(title)
		}
		if m.settingsSelectorActive {
			return m.renderSettingsSelector(title)
		}
		if m.settingsEditField != "" {
			return m.renderAgentEditInput()
		}
		return m.renderModal(title)
	case ModalSettingsSystemEdit:
		if m.settingsSelectorActive {
			return m.renderSettingsSelector(title)
		}
		if m.settingsEditField != "" {
			return m.renderSystemSettingsEdit(title)
		}
		return m.renderModal(title)
	}
	return m.renderModal(title)
}

func (m *Model) maxModalVisible() int {
	maxVisible := m.height - 8
	if maxVisible < 3 {
		maxVisible = 3
	}
	if maxVisible > len(m.modalItems) {
		maxVisible = len(m.modalItems)
	}
	return maxVisible
}

func (m *Model) renderModal(modalTitle string) string {
	maxVisible := m.maxModalVisible()
	if len(m.modalItems) > maxVisible && maxVisible > 1 {
		maxVisible--
	}

	if m.modalSelectedIdx < m.modalScrollOffset {
		m.modalScrollOffset = m.modalSelectedIdx
	}
	if m.modalSelectedIdx >= m.modalScrollOffset+maxVisible {
		m.modalScrollOffset = m.modalSelectedIdx - maxVisible + 1
	}
	if m.modalScrollOffset < 0 {
		m.modalScrollOffset = 0
	}

	var modalSb strings.Builder
	modalSb.WriteString(TitleStyle.Render(modalTitle) + "\n")

	if m.modalScrollOffset > 0 {
		modalSb.WriteString(CommentColorStyle.Render("  "+i18n.T("tui.moreAbove")) + "\n")
	} else {
		modalSb.WriteString("\n")
	}

	endIdx := m.modalScrollOffset + maxVisible
	if endIdx > len(m.modalItems) {
		endIdx = len(m.modalItems)
	}
	for i := m.modalScrollOffset; i < endIdx; i++ {
		if m.themePickerActive && i < len(m.themePickerItems) {
			tpItem := m.themePickerItems[i]
			if tpItem.kind == "header" || tpItem.kind == "loading" || tpItem.kind == "error" {
				modalSb.WriteString(CommentColorStyle.Render(tpItem.label) + "\n")
				continue
			}
		}
		item := m.modalItems[i]
		itemBudget := m.width - 8
		if itemBudget < 20 {
			itemBudget = 20
		}
		item = truncateRightCells(sanitizeDisplayText(item), itemBudget)
		if i == m.modalSelectedIdx {
			modalSb.WriteString(ModalItemActive.Render("> "+item) + "\n")
		} else {
			modalSb.WriteString(ModalItemInactive.Render("  "+item) + "\n")
		}
	}

	if endIdx < len(m.modalItems) {
		modalSb.WriteString(CommentColorStyle.Render("  "+i18n.T("tui.moreBelow")) + "\n")
	}

	if m.themePickerActive {
		modalSb.WriteString("\n" + HelpStyle.Render("  "+i18n.T("tui.settings.themePickerHint")) + "\n")
	}

	if m.modalMode == ModalSkills {
		if m.skillsFeedback != "" {
			modalSb.WriteString("\n" + SuccessStyle.Render("  "+m.skillsFeedback) + "\n")
		}
		modalSb.WriteString("\n" + HelpStyle.Render("  "+i18n.T("tui.skillsListHints")) + "\n")
	}

	if m.modalMode == ModalCommands {
		if m.commandsFeedback != "" {
			modalSb.WriteString("\n" + SuccessStyle.Render("  "+m.commandsFeedback) + "\n")
		}
		modalSb.WriteString("\n" + HelpStyle.Render("  "+i18n.T("tui.commands.listHints")) + "\n")
	}

	if m.modalMode == ModalMCP {
		if m.mcpFeedback != "" {
			modalSb.WriteString("\n" + SuccessStyle.Render("  "+m.mcpFeedback) + "\n")
		}
		modalSb.WriteString("\n" + HelpStyle.Render("  "+m.mcpFilterHint()) + "\n")
		modalSb.WriteString("\n" + HelpStyle.Render("  "+i18n.T("tui.mcpListHints")) + "\n")
	}

	if m.modalMode == ModalProviderDetail {
		if m.providerFeedback != "" {
			modalSb.WriteString("\n" + SuccessStyle.Render("  "+m.providerFeedback) + "\n")
		}
		modalSb.WriteString("\n" + HelpStyle.Render("  "+i18n.T("tui.providerDetailHints")) + "\n")
	}

	if m.modalMode == ModalSettingsTUI && m.keepAwakeErr != "" && !m.themePickerActive {
		budget := m.modalTextBudget(4)
		errLine := "  ⚠ " + truncateRightCells(sanitizeDisplayText(m.keepAwakeErr), budget)
		modalSb.WriteString("\n" + lipgloss.NewStyle().Foreground(YellowColor).Render(errLine) + "\n")
		if m.keepAwakeRequestedButFailed() {
			hint := truncateRightCells(sanitizeDisplayText(i18n.T("tui.settings.keepAwakeCancelHint")), m.modalTextBudget(2))
			modalSb.WriteString(HelpStyle.Render("  "+hint) + "\n")
		}
	}

	if isSettingsModal(m.modalMode) && !m.themePickerActive {
		modalSb.WriteString(m.renderSettingsError())
	}

	modalView := ModalContainer.Render(modalSb.String())
	return m.paintFrame(modalView)
}
