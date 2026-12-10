package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestSettingsHeadlessProxyPersistenceAndNoRetiredCardFolds(t *testing.T) {
	svc, _ := newTestService(t, core.UserSettings{}, nil)
	s := readyState("settings")
	s.ctx = t.Context()
	s.service = svc
	s.settingsLoaded = true
	s.settings = svc.Settings()
	s.loadSettings(s.settings)
	drain := withWindowUpdates(s, 8)

	dark := false
	tt := testUI(func(c *ui.Context) {
		c.SetTheme(studioThemeFor(c, dark))
		s.view(c)
	}, 1120, 2200)
	tt.Frame()

	// Save download proxy via Settings UI and verify real core.Service persistence.
	s.downloadProxy = "http://127.0.0.1:7890"
	tt.Frame()
	click(t, tt, l10n.TR("settings.proxy.save"))
	drain(t, 2)
	tt.Frame()
	if got := emptyText(s.settings.Effective.DownloadProxy); got != "http://127.0.0.1:7890" {
		t.Fatalf("Effective.DownloadProxy = %q, want http://127.0.0.1:7890", got)
	}
	if got := emptyText(svc.Settings().Effective.DownloadProxy); got != "http://127.0.0.1:7890" {
		t.Fatalf("persisted DownloadProxy = %q, want http://127.0.0.1:7890", got)
	}

	// Core pages render cleanly in both Light & Dark themes without any retired card folds.
	retiredFolds := []string{"报告详情", "间隔详情", "任务详情", "原始字段", "运行原始详情", "查看准备详情", "测评条件"}
	for _, page := range []string{"overview", "models", "engines", "services", "benchmarks", "reports", "settings"} {
		s.selected = page
		for _, isDark := range []bool{false, true} {
			dark = isDark
			tt.SetDark(isDark)
			tt.Frame()
			for _, retired := range retiredFolds {
				if tt.HasText(retired) {
					t.Fatalf("page %q (dark=%v) still renders retired card fold %q", page, isDark, retired)
				}
			}
		}
	}
}

func TestSettingsHeadlessHFMirrorTogglePersists(t *testing.T) {
	svc, _ := newTestService(t, core.UserSettings{}, nil)
	s := readyState("settings")
	s.ctx = t.Context()
	s.service = svc
	s.settingsLoaded = true
	s.settings = svc.Settings()
	s.loadSettings(s.settings)
	drain := withWindowUpdates(s, 8)

	tt := testUI(func(c *ui.Context) {
		c.SetTheme(studioThemeFor(c, false))
		s.view(c)
	}, 1120, 2200)
	tt.Frame()

	if !tt.HasText(l10n.TR("settings.hf_mirror.label")) {
		t.Fatalf("expected hf-mirror setting row to render")
	}
	click(t, tt, l10n.TR("settings.hf_mirror.switch_label"))
	s.hfMirrorPersist.wait()
	drain(t, 1)
	tt.Frame()

	if !s.useHFMirror || !s.settings.Effective.UseHFMirror || !svc.Settings().Effective.UseHFMirror {
		t.Fatalf("expected hf-mirror toggle to persist true, state=%v effective=%v", s.useHFMirror, svc.Settings().Effective.UseHFMirror)
	}
}
