//go:build ui_debug && !release

package pages

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestPreviewSweepScenesRenderAndStayInMemory(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1280, 2200)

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

	// Config scene primary UI button starts an in-memory running sweep.
	p.loadScene(previewSceneIndex(t, l10n.T(l10n.LanguageZhHans, "preview.scene.sweep_config")))
	tt.Frame()
	click(t, tt, l10n.TR("sweep.action.start"))
	tt.Frame()
	if p.state.openedSweepID() != "previewlive00001" {
		t.Fatalf("clicking Start Best Config did not open live batch, got %q", p.state.openedSweepID())
	}

	// Running scene header Cancel button transitions batch to cancelled + skipped items in memory.
	p.loadScene(previewSceneIndex(t, l10n.T(l10n.LanguageZhHans, "preview.scene.sweep_running")))
	tt.Frame()
	runID := p.state.openedSweepID()
	click(t, tt, l10n.TR("sweep.action.cancel"))
	tt.Frame()
	if rec, ok := p.state.findSweepRecord(runID); !ok || rec.State != core.SweepStateCancelled {
		t.Fatalf("clicking Cancel Sweep did not cancel batch: ok=%v state=%q", ok, rec.State)
	}

	// Partial-failed scene header Continue button transitions interrupted batch to running in memory.
	p.loadScene(previewSceneIndex(t, l10n.T(l10n.LanguageZhHans, "preview.scene.sweep_partial_failed")))
	tt.Frame()
	partID := p.state.openedSweepID()
	click(t, tt, l10n.TR("sweep.action.continue"))
	tt.Frame()
	if rec, ok := p.state.findSweepRecord(partID); !ok || rec.State != core.SweepStateRunning {
		t.Fatalf("clicking Continue Sweep did not resume batch: ok=%v state=%q", ok, rec.State)
	}

	// Completed scene: click each done row -> View Report -> Back, and save preset via UI controls.
	p.loadScene(previewSceneIndex(t, l10n.T(l10n.LanguageZhHans, "preview.scene.sweep_completed")))
	tt.Frame()
	s := p.state
	rec, ok := s.findSweepRecord(s.openedSweepID())
	if !ok {
		t.Fatal("completed sweep scene missing opened record")
	}
	for i := range 3 {
		it := rec.Items[i]
		click(t, tt, fmt.Sprintf("#%d", it.Index+1))
		tt.Frame()
		click(t, tt, fmt.Sprintf("%s · #%d", l10n.TR("sweep.action.view_report"), it.Index+1))
		tt.Frame()
		if s.selected != "reports" || s.openedReport == nil || s.openedReport.index == nil || len(s.openedReport.index.Runs) != 1 {
			t.Fatalf("item %d View Report button failed", i)
		}
		if got := s.openedReport.index.Runs[0].Source.RunID; got != it.RunID {
			t.Fatalf("item %d report RunID = %q, want %q", i, got, it.RunID)
		}
		click(t, tt, l10n.TR("sweep.action.back_result"))
		tt.Frame()
	}
	cmdStr := strings.Join(rec.Items[0].Command, " ")
	if !strings.Contains(cmdStr, "--n-gpu-layers -1") || !strings.Contains(cmdStr, "--threads 8") {
		t.Fatalf("preview command missing base GPU/threads flags: %q", cmdStr)
	}
	click(t, tt, l10n.TR("sweep.action.save_preset"))
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("sweep.preset.save_button"))
	tt.Frame()
	if !s.sweepPresetExists(rec.NodeID, rec.Items[0].Request.Model, rec.Items[0].Request.Engine, sweepDefaultPresetName(rec.ID)) {
		t.Fatal("clicking Save Preset on completed sweep row did not save preset")
	}
	matchedHistory := 0
	for _, hr := range s.historyRuns() {
		if s.findSweepIDForRun(hr) == rec.ID {
			matchedHistory++
		}
	}
	if matchedHistory != 3 {
		t.Fatalf("completed scene history matched %d runs, want 3", matchedHistory)
	}
	assertPreviewHomeClean(t, home)
}
