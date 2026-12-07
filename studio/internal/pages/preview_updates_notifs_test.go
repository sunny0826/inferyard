//go:build ui_debug && !release

package pages

import (
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestPreviewUpdateLifecycleAndCLIOutdatedRecovery(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1240, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.update_available")))
	tt.Frame()
	settleMotion(tt)
	s := p.state
	if !s.updateDialogOpen || s.updateState.State != core.UpdateAvailable {
		t.Fatalf("expected update_available dialog open: open=%v state=%q", s.updateDialogOpen, s.updateState.State)
	}
	assertHasTexts(t, tt, "update_available", "v0.0.17 → v0.10.0", l10n.TR("update.action.open_release"))

	// Download -> cancel -> return to UpdateAvailable.
	click(t, tt, l10n.TR("update.action.update_now"))
	p.advance(600 * time.Millisecond)
	tt.Frame()
	if s.updateState.State != core.UpdateDownloading || s.updateState.DownloadedBytes <= 0 {
		t.Fatalf("expected update downloading progress, got %+v", s.updateState)
	}
	click(t, tt, l10n.TR("common.action.cancel_download"))
	tt.Frame()
	if s.updateState.State != core.UpdateAvailable {
		t.Fatalf("expected cancel_download to return to UpdateAvailable, got %q", s.updateState.State)
	}

	// Simulate checksum error -> retry -> complete to UpdateUpToDate.
	p.failNext = true
	click(t, tt, l10n.TR("update.action.update_now"))
	p.advance(5 * time.Second)
	tt.Frame()
	if s.updateState.State != core.UpdateError || !tt.HasText(l10n.TR("preview.update.error.checksum_mismatch")) {
		t.Fatalf("expected checksum error state, got %+v", s.updateState)
	}
	click(t, tt, l10n.TR("common.retry"))
	p.advance(5 * time.Second)
	tt.Frame()
	if s.updateState.State != core.UpdateUpToDate || s.updateState.CurrentVersion != previewUpdateVersion || s.updateDialogOpen {
		t.Fatalf("expected retry to complete to v%s: open=%v state=%+v", previewUpdateVersion, s.updateDialogOpen, s.updateState)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.cli_outdated")))
	tt.Frame()
	s = p.state
	if s.ready.CLI.Status != "outdated" || !tt.HasText(l10n.TR("env.strip.idle_title")) {
		t.Fatalf("expected environment strip for outdated CLI: status=%q", s.ready.CLI.Status)
	}
	p.failNext = true
	click(t, tt, l10n.TR("env.action.start_setup"))
	p.advance(time.Second)
	tt.Frame()
	if s.envState.Phase != core.EnvPhaseFailed || s.ready.CLI.Status != "outdated" {
		t.Fatalf("expected EnvPhaseFailed when failNext=true, got %+v", s.envState)
	}
	click(t, tt, l10n.TR("common.retry"))
	tt.Frame()
	if s.envState.Phase != core.EnvPhaseRunning {
		t.Fatalf("expected EnvPhaseRunning immediately after retry, got %+v", s.envState)
	}
	click(t, tt, l10n.TR("common.cancel"))
	tt.Frame()
	if s.envState.Phase != core.EnvPhaseCancelled {
		t.Fatalf("expected EnvPhaseCancelled after cancel, got %+v", s.envState)
	}
	click(t, tt, l10n.TR("env.action.resume_setup"))
	p.advance(2 * time.Second)
	tt.Frame()
	if s.ready.CLI.Status != "ok" || !s.serveSupported || s.envState.Phase != core.EnvPhaseReady {
		t.Fatalf("expected CLI upgraded to ok and env ready: ready=%+v serve=%v env=%+v", s.ready.CLI, s.serveSupported, s.envState)
	}
	assertPreviewHomeClean(t, home)
}

func TestPreviewNotificationsCenterAndDesignSystem(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1240, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.notifications_center")))
	tt.Frame()
	settleMotion(tt)
	s, nc := p.state, p.state.notifications()
	if len(nc.screenItems()) != 3 || len(nc.inboxItems()) != 4 || nc.unreadCount() != 4 {
		t.Fatalf("expected 3 screen and 4 unread inbox items: screen=%d inbox=%d unread=%d", len(nc.screenItems()), len(nc.inboxItems()), nc.unreadCount())
	}
	assertHasTexts(t, tt, "notifications", l10n.TR("common.report_ready"))
	if tt.HasText(l10n.TR("notif.run.done.body")) {
		t.Fatal("4th center-only notification should not show before opening bell")
	}
	click(t, tt, l10n.TRf("notif.bell_unread", "count", 4))
	tt.Frame()
	settleMotion(tt)
	if !nc.bellOpen || !tt.HasText(l10n.TR("notif.run.done.body")) {
		t.Fatalf("expected bell popover open with center-only item")
	}
	click(t, tt, l10n.TR("notif.action.view_and_retry"))
	tt.Frame()
	if nc.bellOpen || nc.unreadCount() != 3 || s.selected != "engines" {
		t.Fatalf("expected view_and_retry to open engines page: bell=%v unread=%d page=%q", nc.bellOpen, nc.unreadCount(), s.selected)
	}
	click(t, tt, l10n.TR("common.report_ready"))
	tt.Frame()
	click(t, tt, l10n.TR("notif.clear_all"))
	tt.Frame()
	if len(nc.screenItems()) != 0 || nc.unreadCount() != 1 {
		t.Fatalf("expected clear_all to leave 1 center-only unread: screen=%d unread=%d", len(nc.screenItems()), nc.unreadCount())
	}
	click(t, tt, l10n.TRf("notif.bell_unread", "count", 1))
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("notif.mark_all_read"))
	tt.Frame()
	if nc.unreadCount() != 0 || !tt.HasText(l10n.TR("notif.empty")) {
		t.Fatalf("expected 0 unread and empty inbox")
	}
	nc.bellOpen = false
	tt.Frame()

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.design_system")))
	tt.Frame()
	if p.state.selected != "design_system" || !tt.HasText(l10n.TR("preview.ds.section.buttons")) {
		t.Fatalf("expected design_system audit view: page=%q", p.state.selected)
	}
	if specs := studioAccentSpecs(); len(specs) > 1 {
		nextSpec := specs[1]
		click(t, tt, l10n.TR(nextSpec.LabelKey))
		tt.Frame()
		if p.accentMode != nextSpec.ID {
			t.Fatalf("expected accent switched to %q, got %q", nextSpec.ID, p.accentMode)
		}
	}
	click(t, tt, l10n.TR("nav.services"))
	tt.Frame()
	if p.state.selected != "services" {
		t.Fatalf("expected design system jump button to navigate to services, got %q", p.state.selected)
	}
	assertPreviewHomeClean(t, home)
}
