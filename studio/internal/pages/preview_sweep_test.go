//go:build ui_debug && !release

package pages

import (
	"context"
	"strings"
	"testing"

	"inferyard/studio/internal/core"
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

	// Config scene primary action starts an in-memory running sweep.
	p.loadScene(previewSceneIndex(t, l10n.T(l10n.LanguageZhHans, "preview.scene.sweep_config")))
	tt.Frame()
	p.state.startSweep(false)
	if p.state.openedSweepID() != "previewlive00001" {
		t.Fatalf("preview startSweep did not open live batch, got %q", p.state.openedSweepID())
	}

	// Running scene cancel transitions batch to cancelled + skipped items in memory.
	p.loadScene(previewSceneIndex(t, l10n.T(l10n.LanguageZhHans, "preview.scene.sweep_running")))
	runID := p.state.openedSweepID()
	p.state.cancelSweep(runID)
	if rec, ok := p.state.findSweepRecord(runID); !ok || rec.State != core.SweepStateCancelled {
		t.Fatalf("preview cancelSweep did not cancel batch: ok=%v state=%q", ok, rec.State)
	}

	// Partial-failed scene continue transitions interrupted batch to running in memory.
	p.loadScene(previewSceneIndex(t, l10n.T(l10n.LanguageZhHans, "preview.scene.sweep_partial_failed")))
	partID := p.state.openedSweepID()
	p.state.continueSweep(partID, false)
	if rec, ok := p.state.findSweepRecord(partID); !ok || rec.State != core.SweepStateRunning {
		t.Fatalf("preview continueSweep did not resume batch: ok=%v state=%q", ok, rec.State)
	}

	// Completed scene: each done row opens its own matching report, command matches preset flags, and history matches all 3 runs.
	p.loadScene(previewSceneIndex(t, l10n.T(l10n.LanguageZhHans, "preview.scene.sweep_completed")))
	s := p.state
	rec, ok := s.findSweepRecord(s.openedSweepID())
	if !ok {
		t.Fatal("completed sweep scene missing opened record")
	}
	for i := range 3 {
		it := rec.Items[i]
		s.openSweepReport(rec.ID, it.ReportPath)
		tt.Frame()
		if s.selected != "reports" || s.openedReport == nil || s.openedReport.index == nil || len(s.openedReport.index.Runs) != 1 {
			t.Fatalf("item %d openSweepReport failed", i)
		}
		if got := s.openedReport.index.Runs[0].Source.RunID; got != it.RunID {
			t.Fatalf("item %d report RunID = %q, want %q", i, got, it.RunID)
		}
		s.openSweep(rec.ID)
	}
	cmdStr := strings.Join(rec.Items[0].Command, " ")
	if !strings.Contains(cmdStr, "--n-gpu-layers -1") || !strings.Contains(cmdStr, "--threads 8") {
		t.Fatalf("preview command missing base GPU/threads flags: %q", cmdStr)
	}
	saved, needConfirm, errMsg := s.saveSweepItemAsPreset(rec, rec.Items[0], sweepDefaultPresetName(rec.ID), false)
	if !saved || needConfirm || errMsg != "" {
		t.Fatalf("preview saveSweepItemAsPreset failed: saved=%v confirm=%v err=%q", saved, needConfirm, errMsg)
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
