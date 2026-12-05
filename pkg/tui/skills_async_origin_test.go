package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xilistudios/lele/pkg/channels"
)

func twoScannedSkills() []channels.ScannedSkill {
	return []channels.ScannedSkill{{Name: "a", Path: "a"}, {Name: "b", Path: "b"}}
}

func TestSkillScanResultIgnoredOutsideSkillsFlow(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40

	m.modalMode = ModalNone
	m.modalItems = nil
	m.skillsFeedback = ""

	m.Update(skillsScanResultMsg{repo: "o/r", skills: twoScannedSkills()})

	if m.modalMode != ModalNone {
		t.Fatalf("scan result switched the modal to %d, want to stay in chat", m.modalMode)
	}
	if len(m.skillsScanResults) != 0 {
		t.Fatalf("scan result was applied while the user was in chat: %+v", m.skillsScanResults)
	}
	if m.modalItems != nil {
		t.Fatalf("chat rows were replaced: %v", m.modalItems)
	}
}

func TestSkillScanErrorDoesNotOverwriteForeignForm(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40

	m.modalMode = ModalAddCommand
	m.formError = ""
	m.skillsFeedback = ""

	m.Update(skillsScanResultMsg{err: errors.New("boom")})

	if m.formError != "" {
		t.Fatalf("scan error landed in the open form: %q", m.formError)
	}
	if !strings.Contains(m.skillsFeedback, "boom") {
		t.Fatalf("scan error was not reported as skills feedback: %q", m.skillsFeedback)
	}
}

func TestSkillScanErrorStillShowsInTheInstallForm(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40

	m.modalMode = ModalSkillInstall
	m.formError = ""

	m.Update(skillsScanResultMsg{err: errors.New("boom")})

	if !strings.Contains(m.formError, "boom") {
		t.Fatalf("install form does not show the scan error: %q", m.formError)
	}
}

func TestSkillToggleResultDoesNotHitSessionsModal(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40

	m.modalMode = ModalSessions
	m.modalItems = []string{"chat-one", "chat-two"}
	m.modalSessionKeys = []string{"tui:chat:1", "tui:chat:2"}

	m.Update(skillToggleResultMsg{skillName: "my-skill", enabled: false})

	if m.modalMode != ModalSessions {
		t.Fatalf("modal changed to %d", m.modalMode)
	}
	if len(m.modalItems) != 2 || m.modalItems[0] != "chat-one" {
		t.Fatalf("session rows were overwritten: %v", m.modalItems)
	}
	if len(m.modalSessionKeys) != 2 || m.modalSessionKeys[0] != "tui:chat:1" {
		t.Fatalf("session keys were overwritten: %v", m.modalSessionKeys)
	}
	if m.skillsFeedback == "" {
		t.Fatal("toggle result was dropped instead of being reported as skills feedback")
	}
}

func TestSkillToggleResultRefreshesOpenSkillsList(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40

	m.resetModal(ModalSkills)
	m.skillsModalKeys = []string{"stale-skill"}
	m.modalItems = []string{"stale"}

	m.Update(skillToggleResultMsg{skillName: "my-skill", enabled: false})

	if m.modalMode != ModalSkills {
		t.Fatalf("modal changed to %d", m.modalMode)
	}
	if len(m.skillsModalKeys) == 1 && m.skillsModalKeys[0] == "stale-skill" {
		t.Fatal("skills list was not refreshed after a toggle")
	}
}

func TestStaleSkillScanResultIgnored(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	m.resetModal(ModalSkillInstall)
	m.skillsRequestID = 7

	m.Update(skillsScanResultMsg{repo: "o/r", requestID: 3, skills: twoScannedSkills()})
	if m.modalMode != ModalSkillInstall || len(m.skillsScanResults) != 0 {
		t.Fatalf("stale scan result was applied: mode=%d results=%d", m.modalMode, len(m.skillsScanResults))
	}

	m.Update(skillsScanResultMsg{repo: "o/r", requestID: 7, skills: twoScannedSkills()})
	if m.modalMode != ModalSkillPicker {
		t.Fatalf("current scan result was ignored: mode=%d", m.modalMode)
	}
}

func TestSkillInstallSubmitStampsRequestID(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	m.resetModal(ModalSkillInstall)
	m.textInput.SetValue("owner/repo")

	before := m.skillsRequestID
	cmd := m.handleSkillInstallSubmit()
	if cmd == nil {
		t.Fatal("no scan command")
	}
	if m.skillsRequestID == before {
		t.Fatal("scan request was not stamped")
	}

	msg, ok := cmd().(skillsScanResultMsg)
	if !ok {
		t.Fatalf("scan command returned %T", msg)
	}
	if msg.requestID != m.skillsRequestID {
		t.Fatalf("scan result requestID = %d, want %d", msg.requestID, m.skillsRequestID)
	}
}

func TestScanResultAfterEscOnInstallFormIsIgnored(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	m.resetModal(ModalSkillInstall)
	requestID := m.nextSkillsRequest()

	updated, _ := m.handleModalKey(tea.KeyMsg{Type: tea.KeyEsc})
	mm := updated.(*Model)

	if mm.modalMode != ModalSkills {
		t.Fatalf("mode after ESC = %d, want the skills list", mm.modalMode)
	}

	mm.Update(skillsScanResultMsg{repo: "o/r", requestID: requestID, skills: twoScannedSkills()})

	if mm.modalMode != ModalSkills {
		t.Fatalf("cancelled scan opened modal %d over the skills list", mm.modalMode)
	}
	if len(mm.skillsScanResults) != 0 {
		t.Fatalf("cancelled scan results were stored: %+v", mm.skillsScanResults)
	}
}

func TestScanResultAfterEscOnPickerIsIgnored(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	m.resetModal(ModalSkillPicker)
	m.skillsScanResults = twoScannedSkills()
	m.skillsSelectedMap = map[int]bool{0: true}
	requestID := m.nextSkillsRequest()

	updated, _ := m.handleModalKey(tea.KeyMsg{Type: tea.KeyEsc})
	mm := updated.(*Model)

	if mm.modalMode != ModalSkillInstall {
		t.Fatalf("mode after ESC = %d, want the install form", mm.modalMode)
	}

	mm.Update(skillsScanResultMsg{repo: "o/r", requestID: requestID, skills: twoScannedSkills()})

	if mm.modalMode != ModalSkillInstall {
		t.Fatalf("cancelled picker scan reopened modal %d", mm.modalMode)
	}
}

func TestStaleSkillResultsLeaveTheSkillsFlowUntouched(t *testing.T) {
	for _, tc := range []struct {
		name string
		msg  func(requestID int) tea.Msg
	}{
		{"install", func(id int) tea.Msg {
			return skillsInstallResultMsg{installed: []string{"a"}, requestID: id}
		}},
		{"toggle", func(id int) tea.Msg {
			return skillToggleResultMsg{skillName: "a", enabled: true, requestID: id}
		}},
		{"delete", func(id int) tea.Msg {
			return skillDeleteResultMsg{skillName: "a", requestID: id}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			m.width, m.height = 100, 40
			m.resetModal(ModalSkills)
			m.modalItems = []string{"sentinel-row"}
			m.skillsModalKeys = []string{"sentinel-key"}
			m.skillsFeedback = ""
			m.skillsRequestID = 7

			m.Update(tc.msg(3))

			if m.modalMode != ModalSkills {
				t.Fatalf("stale result switched the modal to %d", m.modalMode)
			}
			if len(m.modalItems) != 1 || m.modalItems[0] != "sentinel-row" {
				t.Fatalf("stale result replaced the rows: %v", m.modalItems)
			}
			if len(m.skillsModalKeys) != 1 || m.skillsModalKeys[0] != "sentinel-key" {
				t.Fatalf("stale result reloaded the skills list: %v", m.skillsModalKeys)
			}
			if m.skillsFeedback != "" {
				t.Fatalf("stale result produced feedback: %q", m.skillsFeedback)
			}
		})
	}
}

func TestInstallResultKeepsAForeignModal(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	m.modalMode = ModalSessions
	m.modalItems = []string{"chat-one", "chat-two"}
	m.modalSessionKeys = []string{"tui:chat:1", "tui:chat:2"}
	requestID := m.nextSkillsRequest()

	m.Update(skillsInstallResultMsg{installed: []string{"a"}, requestID: requestID})

	if m.modalMode != ModalSessions {
		t.Fatalf("install result switched the modal to %d", m.modalMode)
	}
	if len(m.modalItems) != 2 || m.modalItems[0] != "chat-one" {
		t.Fatalf("install result replaced the session rows: %v", m.modalItems)
	}
	if len(m.modalSessionKeys) != 2 || m.modalSessionKeys[0] != "tui:chat:1" {
		t.Fatalf("install result replaced the session keys: %v", m.modalSessionKeys)
	}
	if m.skillsFeedback == "" {
		t.Fatal("install result was dropped instead of being reported as skills feedback")
	}
}
