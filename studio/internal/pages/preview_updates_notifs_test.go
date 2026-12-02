//go:build ui_debug && !release

package pages

import (
	"context"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestPreviewUpdateLifecycleAndCLIOutdatedRecovery(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1240, 2200)

	// 1. Update Available -> start download -> cancel -> one-click download + verify + apply.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.update_available")))
	tt.Frame()
	settleMotion(tt)
	s := p.state
	if !s.updateDialogOpen || s.updateState.State != core.UpdateAvailable {
		t.Fatalf("expected update_available dialog open: open=%v state=%q", s.updateDialogOpen, s.updateState.State)
	}
	if !tt.HasText("v0.0.17 → v0.10.0") || !tt.HasText(l10n.TR("update.action.open_release")) {
		t.Fatalf("missing version transition badge or release notes link: %v", tt.Texts())
	}

	click(t, tt, l10n.TR("update.action.update_now"))
	p.advance(600 * time.Millisecond)
	tt.Frame()
	if s.updateState.State != core.UpdateDownloading || s.updateState.DownloadedBytes <= 0 {
		t.Fatalf("expected update downloading progress, got %+v", s.updateState)
	}
	click(t, tt, l10n.TR("update.action.cancel_download"))
	tt.Frame()
	if s.updateState.State != core.UpdateAvailable {
		t.Fatalf("expected cancel_download to return to UpdateAvailable, got %q", s.updateState.State)
	}

	// Start one-click update again and advance through download + verify + apply.
	click(t, tt, l10n.TR("update.action.update_now"))
	p.advance(5 * time.Second)
	tt.Frame()
	if s.updateState.State != core.UpdateUpToDate || s.updateState.CurrentVersion != previewUpdateVersion || s.updateDialogOpen {
		t.Fatalf("expected one-click update to complete to v%s, got open=%v state=%+v", previewUpdateVersion, s.updateDialogOpen, s.updateState)
	}

	// 2. Update Downloading scene -> background tick reaches ReadyToApply -> click Update & Restart in dialog.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.update_downloading")))
	tt.Frame()
	s = p.state
	if s.updateState.State != core.UpdateDownloading {
		t.Fatalf("expected update_downloading initial state, got %q", s.updateState.State)
	}
	p.advance(3 * time.Second)
	tt.Frame()
	if s.updateState.State != core.UpdateReadyToApply {
		t.Fatalf("expected background download scene to reach UpdateReadyToApply, got %q", s.updateState.State)
	}
	click(t, tt, l10n.TR("update.action.update_and_restart"))
	p.advance(time.Second)
	tt.Frame()
	if s.updateState.State != core.UpdateUpToDate || s.updateDialogOpen {
		t.Fatalf("expected dialog Update & Restart to complete update: open=%v state=%+v", s.updateDialogOpen, s.updateState)
	}

	// 3. Update Ready floating prompt -> dismiss ("Later"), then reload and apply ("Update & Restart").
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.update_ready")))
	tt.Frame()
	settleMotion(tt)
	s = p.state
	readyBody := l10n.TRf("update.prompt.ready_body", "version", previewUpdateVersion)
	if s.updateDialogOpen || !tt.HasText(readyBody) {
		t.Fatalf("expected floating update_ready prompt: open=%v texts=%v", s.updateDialogOpen, tt.Texts())
	}
	click(t, tt, l10n.TR("update.action.later"))
	tt.Frame()
	if s.updateReadyPromptDismissedVersion != previewUpdateVersion {
		t.Fatalf("expected prompt dismissed for %q, got %q", previewUpdateVersion, s.updateReadyPromptDismissedVersion)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.update_ready")))
	tt.Frame()
	settleMotion(tt)
	s = p.state
	click(t, tt, l10n.TR("update.action.update_and_restart"))
	p.advance(time.Second)
	tt.Frame()
	if s.updateState.State != core.UpdateUpToDate || s.updateState.CurrentVersion != previewUpdateVersion {
		t.Fatalf("expected floating prompt apply to reach UpdateUpToDate, got %+v", s.updateState)
	}

	// 4. Update Error scene -> fallback package button visible -> Retry recovers to UpToDate.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.update_error")))
	tt.Frame()
	settleMotion(tt)
	s = p.state
	if !tt.HasText(l10n.TR("preview.update.error.app_dir_unwritable")) || !tt.HasText(l10n.TR("update.action.open_package")) {
		t.Fatalf("missing error message or open_package fallback in update_error scene: %v", tt.Texts())
	}
	click(t, tt, l10n.TR("common.retry"))
	p.advance(5 * time.Second)
	tt.Frame()
	if s.updateState.State != core.UpdateUpToDate {
		t.Fatalf("expected retry from update_error to reach UpdateUpToDate, got %+v", s.updateState)
	}

	// 5. CLI Outdated scene -> simulate failed upgrade then successful CLI recovery.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.cli_outdated")))
	tt.Frame()
	s = p.state
	if s.ready.CLI.Status != "outdated" || !tt.HasText(l10n.TR("onboarding.cli.upgrade_card")) {
		t.Fatalf("expected CLI outdated card: status=%q texts=%v", s.ready.CLI.Status, tt.Texts())
	}
	p.failNext = true
	click(t, tt, l10n.TR("onboarding.cli.upgrade_button"))
	p.advance(time.Second)
	tt.Frame()
	if s.cliUpgrade.State != core.CLIUpgradeFailed || s.ready.CLI.Status != "outdated" {
		t.Fatalf("expected CLIUpgradeFailed when failNext=true, got upgrade=%+v status=%q", s.cliUpgrade, s.ready.CLI.Status)
	}

	click(t, tt, l10n.TR("onboarding.cli.upgrade_button"))
	p.advance(2 * time.Second)
	tt.Frame()
	if s.ready.CLI.Status != "ok" || !s.serveSupported {
		t.Fatalf("expected CLI upgraded to ok with serveSupported=true, got ready=%+v serve=%v", s.ready.CLI, s.serveSupported)
	}

	assertPreviewHomeClean(t, home)
}

func TestPreviewNotificationsCenterAndDesignSystem(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1240, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.notifications_center")))
	tt.Frame()
	settleMotion(tt)
	s := p.state
	nc := s.notifications()

	if len(nc.screenItems()) != 3 || len(nc.inboxItems()) != 4 || nc.unreadCount() != 4 {
		t.Fatalf("expected 3 screen items and 4 unread inbox items: screen=%d inbox=%d unread=%d", len(nc.screenItems()), len(nc.inboxItems()), nc.unreadCount())
	}
	if !tt.HasText(l10n.TR("notif.report_created.title")) {
		t.Fatalf("missing front report notification on screen: %v", tt.Texts())
	}
	if tt.HasText(l10n.TR("notif.run.done.body")) {
		t.Fatal("4th center-only notification should not be visible on screen before opening bell")
	}

	// Open notification bell popover -> verify all 4 items (including center-only history) appear, then handle "View & Retry".
	click(t, tt, l10n.TRf("notif.bell_unread", "count", 4))
	tt.Frame()
	settleMotion(tt)
	if !nc.bellOpen || !tt.HasText(l10n.TR("notif.run.done.body")) {
		t.Fatalf("expected bell popover open with center-only history item: bellOpen=%v texts=%v", nc.bellOpen, tt.Texts())
	}
	click(t, tt, l10n.TR("notif.action.view_and_retry"))
	tt.Frame()
	if nc.bellOpen || nc.unreadCount() != 3 || s.selected != "library" || s.libraryTab != libraryTabEngines {
		t.Fatalf("expected view_and_retry to close bell and open library engines: bell=%v unread=%d page=%q tab=%d", nc.bellOpen, nc.unreadCount(), s.selected, s.libraryTab)
	}

	// Tap front notification card to expand stack -> clear_all dismisses the 2 remaining screen cards, keeping 1 center-only item unread.
	click(t, tt, l10n.TR("notif.report_created.title"))
	tt.Frame()
	click(t, tt, l10n.TR("notif.clear_all"))
	tt.Frame()
	if len(nc.screenItems()) != 0 || nc.unreadCount() != 1 {
		t.Fatalf("expected clear_all to dismiss remaining screen cards and keep 1 center-only item unread: screen=%d unread=%d", len(nc.screenItems()), nc.unreadCount())
	}

	// Re-open bell and mark remaining history read -> unreadCount reaches 0.
	click(t, tt, l10n.TRf("notif.bell_unread", "count", 1))
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("notif.mark_all_read"))
	tt.Frame()
	if nc.unreadCount() != 0 || !tt.HasText(l10n.TR("notif.empty")) {
		t.Fatalf("expected 0 unread notifications and empty inbox after mark_all_read: unread=%d texts=%v", nc.unreadCount(), tt.Texts())
	}
	nc.bellOpen = false
	tt.Frame()

	// Load Design System scene -> switch palette accent chip and jump back to Services.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.design_system")))
	tt.Frame()
	if p.state.selected != "design_system" || !tt.HasText(l10n.TR("preview.ds.section.buttons")) {
		t.Fatalf("expected design_system audit view: page=%q texts=%v", p.state.selected, tt.Texts())
	}
	if len(studioAccentSpecs) > 1 {
		nextSpec := studioAccentSpecs[1]
		click(t, tt, l10n.TR(nextSpec.labelKey))
		tt.Frame()
		if p.accentMode != nextSpec.id {
			t.Fatalf("expected accent switched to %q, got %q", nextSpec.id, p.accentMode)
		}
	}
	click(t, tt, l10n.TR("nav.services"))
	tt.Frame()
	if p.state.selected != "services" {
		t.Fatalf("expected design system jump button to navigate to services, got %q", p.state.selected)
	}

	assertPreviewHomeClean(t, home)
}
