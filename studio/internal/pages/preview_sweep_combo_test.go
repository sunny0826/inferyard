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
	assertPreviewHomeClean(t, home)
}
