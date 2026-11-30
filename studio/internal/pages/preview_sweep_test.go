//go:build ui_debug && !release

package pages

import (
	"context"
	"testing"

	"inferyard/studio/internal/l10n"
)

func TestPreviewSweepScenesRenderAndStayInMemory(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1280, 1400)

	cases := []struct {
		labelKey string
		wantText string
	}{
		{"preview.scene.sweep_config", "zh-core"},
		{"preview.scene.sweep_running", "Apple M4 Pro"},
		{"preview.scene.sweep_partial_failed", "ggml_metal_buffer_init"},
		{"preview.scene.sweep_completed", "46.80 tok/s"},
	}
	for _, tc := range cases {
		idx := previewSceneIndex(t, l10n.T(l10n.LanguageZhHans, tc.labelKey))
		p.loadScene(idx)
		p.themeMode = 1
		tt.Frame()
		if !tt.HasText(tc.wantText) {
			t.Fatalf("scene %q missing expected text %q", tc.labelKey, tc.wantText)
		}
		p.themeMode = 2
		tt.Frame()
	}

	// Interactive preview actions on completed sweep (open report + back, save preset) stay in memory with zero real IO.
	completedIdx := previewSceneIndex(t, l10n.T(l10n.LanguageZhHans, "preview.scene.sweep_completed"))
	p.loadScene(completedIdx)
	s := p.state
	rec, ok := s.findSweepRecord(s.openedSweepID())
	if !ok {
		t.Fatal("completed sweep scene missing opened record")
	}
	s.openSweepReport(rec.ID, rec.Items[0].ReportPath)
	tt.Frame()
	if s.selected != "reports" || s.openedReport == nil {
		t.Fatalf("preview openSweepReport failed: page=%q opened=%v", s.selected, s.openedReport != nil)
	}
	s.openSweep(rec.ID)
	saved, needConfirm, errMsg := s.saveSweepItemAsPreset(rec, rec.Items[0], sweepDefaultPresetName(rec.ID), false)
	if !saved || needConfirm || errMsg != "" {
		t.Fatalf("preview saveSweepItemAsPreset failed: saved=%v confirm=%v err=%q", saved, needConfirm, errMsg)
	}
	assertPreviewHomeClean(t, home)
}
