//go:build ui_debug && !release

package pages

import (
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestPreviewSweepScenesRenderAndStayInMemory(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1280, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.sweep_config")))
	for _, theme := range []int{1, 2} {
		p.themeMode = theme
		tt.Frame()
		assertHasTexts(t, tt, "sweep_config", "zh-core")
	}
	click(t, tt, l10n.TR("sweep.action.start"))
	tt.Frame()
	if p.state.openedSweepID() != "previewlive00001" {
		t.Fatalf("expected live sweep opened, got %q", p.state.openedSweepID())
	}
	click(t, tt, l10n.TR("sweep.action.cancel"))
	tt.Frame()
	if rec, ok := p.state.findSweepRecord("previewlive00001"); !ok || rec.State != core.SweepStateCancelled {
		t.Fatalf("expected live sweep cancelled: ok=%v state=%q", ok, rec.State)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.sweep_combo_config")))
	tt.Frame()
	assertHasTexts(t, tt, "sweep_combo_config", l10n.TR("sweep.exclude.format_incompatible"))
	if cl := p.state.sweepState().combo; cl.plan == nil || cl.plan.Round2Max != 8 {
		t.Fatalf("config scene plan %+v err %v", cl.plan, cl.planErr)
	}
	click(t, tt, l10n.TR("sweep.action.start"))
	tt.Frame()
	if rec, ok := p.state.findSweepRecord(p.state.openedSweepID()); !ok || !rec.IsCombo() || rec.Items[0].Status != core.SweepItemRunning || rec.Items[0].Round != 1 {
		t.Fatalf("preview combo start failed: ok=%v rec=%+v", ok, rec)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.sweep_combo_recommended")))
	tt.Frame()
	assertHasTexts(t, tt, "sweep_combo_recommended", l10n.TR("sweep.recommend.reason.tie_faster"))
	s := p.state
	rec, _ := s.findSweepRecord(s.openedSweepID())
	best, _ := rec.ItemByIndex(*rec.Recommendation.Index)
	if best.Round != 2 || best.Values[core.RunParamKVCacheType] != "q8_0" {
		t.Fatalf("unexpected recommended item: %+v", best)
	}
	click(t, tt, l10n.TR("sweep.action.save_preset"))
	tt.Frame()
	settleMotion(tt)
	if r := s.sweepResultUI(); r.saveItemIndex != best.Index || r.table2.Selected == nil {
		t.Fatalf("save_preset did not focus round-2 row: %d", r.saveItemIndex)
	}
	click(t, tt, l10n.TR("sweep.preset.save_button"))
	tt.Frame()
	if s.sweepResultUI().saveItemIndex != -1 {
		t.Fatal("expected preset form to close after saving")
	}

	assertPreviewHomeClean(t, home)
}
