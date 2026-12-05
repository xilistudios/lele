package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/xilistudios/lele/pkg/tui/i18n"
)

func openLangRemoteModal(m *Model) {
	m.modalMode = ModalLangRemote
	m.modalItems = []string{"Deutsch (de) — install", "Français (fr) — install"}
	m.modalLangCodes = []string{"de", "fr"}
	m.modalSelectedIdx = 0
}

func TestLangRemoteRendersBusyState(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	openLangRemoteModal(m)
	m.langInstallBusy = true

	view := m.renderActiveModal()
	if !strings.Contains(view, i18n.T("tui.languages.downloading")) {
		t.Fatalf("download in progress is not visible:\n%s", view)
	}
}

func TestLangInstallFailureStaysVisible(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	openLangRemoteModal(m)
	m.langInstallBusy = true

	m.Update(langInstallResultMsg{code: "de", err: errors.New("offline")})

	if m.langInstallBusy {
		t.Fatal("busy flag not cleared after a failure")
	}
	view := m.renderActiveModal()
	if !strings.Contains(view, "offline") {
		t.Fatalf("download failure is not visible:\n%s", view)
	}
	if !strings.Contains(view, i18n.T("tui.languages.downloadFailed")) {
		t.Fatalf("failure message lacks the downloadFailed label:\n%s", view)
	}
}

func TestLangInstallSelectIgnoredWhileBusy(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	openLangRemoteModal(m)
	m.langInstallBusy = true

	if cmd := m.handleLangInstallSelect(); cmd != nil {
		t.Fatal("a second download was started while one is in flight")
	}
}

func TestLangInstallSelectStartsDownloadWhenIdle(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 100, 40
	openLangRemoteModal(m)

	if cmd := m.handleLangInstallSelect(); cmd == nil {
		t.Fatal("no download command for an idle selector")
	}
	if !m.langInstallBusy {
		t.Fatal("busy flag not set when the download starts")
	}
	if got := m.renderActiveModal(); !strings.Contains(got, i18n.T("tui.languages.downloading")) {
		t.Fatalf("busy state not rendered after starting a download:\n%s", got)
	}
}
