//go:build ui_debug && !release

package pages

import (
	"context"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestPreviewSweepComboScenesRenderRoundsAndRecommendation(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1280, 1600)
	zh := func(key string) string { return l10n.T(l10n.LanguageZhHans, key) }
	cases := []struct{ scene, want string }{
		{"preview.scene.sweep_combo_config", zh("sweep.exclude.format_incompatible")},
		{"preview.scene.sweep_combo_round1", zh("sweep.combo.round2_pending")},
		{"preview.scene.sweep_combo_round2", zh("sweep.combo.round2_title")},
		{"preview.scene.sweep_combo_recommended", zh("sweep.recommend.reason.tie_faster")},
		{"preview.scene.sweep_combo_no_qualified", zh("sweep.recommend.none_title")},
		{"preview.scene.sweep_remote_paused", zh("sweep.result.stale")},
	}
	for _, tc := range cases {
		p.loadScene(previewSceneIndex(t, zh(tc.scene)))
		for _, theme := range []int{1, 2} {
			p.themeMode = theme
			tt.Frame()
			if !tt.HasText(tc.want) {
				t.Fatalf("scene %s missing %q", tc.scene, tc.want)
			}
		}
	}

	p.loadScene(previewSceneIndex(t, zh("preview.scene.sweep_remote_paused")))
	tt.Frame()
	if !tt.HasText("Win-RTX4090") || !p.state.remoteView() {
		t.Fatal("remote batch result did not show its node")
	}
	if reason := p.state.sweepNodeBlockReason(); reason != "" {
		t.Fatalf("online remote node blocked: %s", reason)
	}

	p.loadScene(previewSceneIndex(t, zh("preview.scene.sweep_combo_config")))
	tt.Frame()
	if cl := p.state.sweepState().combo; cl.plan == nil || cl.plan.Round2Max != 8 {
		t.Fatalf("config scene plan %+v err %v", cl.plan, cl.planErr)
	}
	p.state.startSweep(false)
	rec, ok := p.state.findSweepRecord(p.state.openedSweepID())
	if !ok || !rec.IsCombo() || rec.Items[0].Status != core.SweepItemRunning || rec.Items[0].Round != 1 {
		t.Fatalf("preview combo start: ok=%v rec=%+v", ok, rec)
	}

	p.loadScene(previewSceneIndex(t, zh("preview.scene.sweep_combo_recommended")))
	s := p.state
	rec, _ = s.findSweepRecord(s.openedSweepID())
	best, _ := rec.ItemByIndex(*rec.Recommendation.Index)
	if best.Round != 2 || best.Values[core.RunParamKVCacheType] != "q8_0" {
		t.Fatalf("recommended item %+v", best)
	}
	s.focusSweepItem(rec, best, true)
	tt.Frame()
	if r := s.sweepResultUI(); r.saveItemIndex != best.Index || r.table2.Selected == nil || rec.Items[0].Index == best.Index {
		t.Fatalf("save from recommendation did not focus the round-2 row: %+v", r.saveItemIndex)
	}
	if saved, _, errMsg := s.saveSweepItemAsPreset(rec, best, sweepDefaultPresetName(rec.ID), false); !saved {
		t.Fatalf("save recommended preset: %s", errMsg)
	}

	// Interactive check on sweep_combo_round1: open completed round-1 item report, return, and cancel active sweep.
	p.loadScene(previewSceneIndex(t, zh("preview.scene.sweep_combo_round1")))
	tt.Frame()
	s = p.state
	rec, _ = s.findSweepRecord(s.openedSweepID())
	s.openSweepReport(rec.ID, rec.Items[0].ReportPath)
	tt.Frame()
	if s.openedReport == nil || s.reportReturnSweepID != rec.ID {
		t.Fatalf("expected round-1 item report open with returnSweepID=%q, got %+v", rec.ID, s.openedReport)
	}
	click(t, tt, l10n.TR("sweep.action.back_result"))
	tt.Frame()
	if s.openedSweepID() != rec.ID {
		t.Fatalf("expected back_result to return to sweep %q, got %q", rec.ID, s.openedSweepID())
	}
	s.cancelSweep(rec.ID)
	tt.Frame()
	if updated, _ := s.findSweepRecord(rec.ID); updated.State != core.SweepStateCancelled {
		t.Fatalf("expected round-1 sweep cancelled in memory, got %q", updated.State)
	}

	// Interactive check on sweep_combo_round2: focus completed round-2 trial while round 2 is running and save preset.
	p.loadScene(previewSceneIndex(t, zh("preview.scene.sweep_combo_round2")))
	tt.Frame()
	s = p.state
	rec, _ = s.findSweepRecord(s.openedSweepID())
	var r2Done core.SweepItem
	for _, it := range rec.Items {
		if it.Round == 2 && it.Status == core.SweepItemDone {
			r2Done = it
			break
		}
	}
	s.focusSweepItem(rec, r2Done, true)
	tt.Frame()
	if saved, _, errMsg := s.saveSweepItemAsPreset(rec, r2Done, "combo-r2-preset", false); !saved {
		t.Fatalf("expected saving completed round-2 item preset to succeed: %s", errMsg)
	}

	// Interactive check on sweep_combo_no_qualified: focus top fallback candidate and open its report.
	p.loadScene(previewSceneIndex(t, zh("preview.scene.sweep_combo_no_qualified")))
	tt.Frame()
	s = p.state
	rec, _ = s.findSweepRecord(s.openedSweepID())
	if rec.Recommendation == nil || rec.Recommendation.Index != nil || len(rec.Recommendation.Nearest) == 0 {
		t.Fatalf("expected unqualified recommendation with nearest candidates, got %+v", rec.Recommendation)
	}
	closest, ok := rec.ItemByIndex(rec.Recommendation.Nearest[0])
	if !ok {
		t.Fatalf("missing nearest item index %d", rec.Recommendation.Nearest[0])
	}
	s.focusSweepItem(rec, closest, false)
	s.openSweepReport(rec.ID, closest.ReportPath)
	tt.Frame()
	if s.openedReport == nil || s.openedReport.reference != closest.ReportPath {
		t.Fatalf("expected nearest fallback candidate report opened, got %+v", s.openedReport)
	}

	assertPreviewHomeClean(t, home)
}
