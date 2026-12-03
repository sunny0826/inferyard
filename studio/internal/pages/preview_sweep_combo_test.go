//go:build ui_debug && !release

package pages

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestPreviewSweepComboScenesRenderRoundsAndRecommendation(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1280, 2200)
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

	// sweep_remote_paused: verify remote node context, then click Continue to resume interrupted batch in memory.
	p.loadScene(previewSceneIndex(t, zh("preview.scene.sweep_remote_paused")))
	tt.Frame()
	if !tt.HasText("Win-RTX4090") || !p.state.remoteView() {
		t.Fatal("remote batch result did not show its node")
	}
	if reason := p.state.sweepNodeBlockReason(); reason != "" {
		t.Fatalf("online remote node blocked: %s", reason)
	}
	remoteID := p.state.openedSweepID()
	click(t, tt, l10n.TR("sweep.action.continue"))
	tt.Frame()
	if rec, ok := p.state.findSweepRecord(remoteID); !ok || rec.State != core.SweepStateRunning {
		t.Fatalf("clicking Continue on sweep_remote_paused did not resume batch: ok=%v state=%q", ok, rec.State)
	}

	// sweep_combo_config: click real Start Best Config button.
	p.loadScene(previewSceneIndex(t, zh("preview.scene.sweep_combo_config")))
	tt.Frame()
	if cl := p.state.sweepState().combo; cl.plan == nil || cl.plan.Round2Max != 8 {
		t.Fatalf("config scene plan %+v err %v", cl.plan, cl.planErr)
	}
	click(t, tt, l10n.TR("sweep.action.start"))
	tt.Frame()
	rec, ok := p.state.findSweepRecord(p.state.openedSweepID())
	if !ok || !rec.IsCombo() || rec.Items[0].Status != core.SweepItemRunning || rec.Items[0].Round != 1 {
		t.Fatalf("preview combo start: ok=%v rec=%+v", ok, rec)
	}

	// sweep_combo_recommended: click Save as Preset on recommendation card -> click Save in inline form.
	p.loadScene(previewSceneIndex(t, zh("preview.scene.sweep_combo_recommended")))
	tt.Frame()
	s := p.state
	rec, _ = s.findSweepRecord(s.openedSweepID())
	best, _ := rec.ItemByIndex(*rec.Recommendation.Index)
	if best.Round != 2 || best.Values[core.RunParamKVCacheType] != "q8_0" {
		t.Fatalf("recommended item %+v", best)
	}
	click(t, tt, l10n.TR("sweep.action.save_preset"))
	tt.Frame()
	settleMotion(tt)
	if r := s.sweepResultUI(); r.saveItemIndex != best.Index || r.table2.Selected == nil {
		t.Fatalf("save_preset button did not focus round-2 row: %+v", r.saveItemIndex)
	}
	click(t, tt, l10n.TR("sweep.preset.save_button"))
	tt.Frame()
	if s.sweepResultUI().saveItemIndex != -1 {
		t.Fatal("expected preset form to close after clicking save_button")
	}

	// sweep_combo_round1: click completed row #1 -> click View Report · #1 -> click Back -> click Cancel button.
	p.loadScene(previewSceneIndex(t, zh("preview.scene.sweep_combo_round1")))
	tt.Frame()
	s = p.state
	rec, _ = s.findSweepRecord(s.openedSweepID())
	click(t, tt, "#1")
	tt.Frame()
	click(t, tt, fmt.Sprintf("%s · #1", l10n.TR("sweep.action.view_report")))
	tt.Frame()
	if s.openedReport == nil || s.reportReturnSweepID != rec.ID {
		t.Fatalf("expected round-1 item report open with returnSweepID=%q, got %+v", rec.ID, s.openedReport)
	}
	click(t, tt, l10n.TR("sweep.action.back_result"))
	tt.Frame()
	if s.openedSweepID() != rec.ID {
		t.Fatalf("expected back_result to return to sweep %q, got %q", rec.ID, s.openedSweepID())
	}
	click(t, tt, l10n.TR("sweep.action.cancel"))
	tt.Frame()
	if updated, _ := s.findSweepRecord(rec.ID); updated.State != core.SweepStateCancelled {
		t.Fatalf("expected round-1 sweep cancelled via UI button, got %q", updated.State)
	}

	// sweep_combo_round2: click completed round-2 row -> click its scoped Save as Preset button -> verify tuned ExtraArgs.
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
	if len(r2Done.Request.ExtraArgs) == 0 {
		t.Fatalf("expected round-2 item #%d to carry tuned ExtraArgs: %+v", r2Done.Index+1, r2Done.Request)
	}
	click(t, tt, fmt.Sprintf("#%d", r2Done.Index+1))
	tt.Frame()
	click(t, tt, fmt.Sprintf("%s · #%d", l10n.TR("sweep.action.save_preset"), r2Done.Index+1))
	tt.Frame()
	if s.sweepResultUI().saveItemIndex != r2Done.Index {
		t.Fatalf("expected round-2 item #%d preset form open, got saveItemIndex=%d", r2Done.Index+1, s.sweepResultUI().saveItemIndex)
	}
	s.sweepResultUI().saveNameDraft = "combo-r2-preset"
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("sweep.preset.save_button"))
	tt.Frame()
	var savedPreset *core.ServicePreset
	for _, pr := range s.lookupServicePresets(r2Done.Request.Model, r2Done.Request.Engine) {
		if pr.PresetName == "combo-r2-preset" {
			savedPreset = &pr
			break
		}
	}
	wantExtra, _ := core.SanitizeExtraArgs(r2Done.Request.ExtraArgs)
	if savedPreset == nil || !slices.Equal(savedPreset.ExtraArgs, wantExtra) {
		t.Fatalf("expected combo-r2-preset saved with round-2 ExtraArgs %v, got %+v", wantExtra, savedPreset)
	}

	// sweep_combo_no_qualified: verify nearest fallback list, select #1 in Round 1 table -> expand command & click View Report.
	p.loadScene(previewSceneIndex(t, zh("preview.scene.sweep_combo_no_qualified")))
	tt.Frame()
	s = p.state
	rec, _ = s.findSweepRecord(s.openedSweepID())
	if rec.Recommendation == nil || rec.Recommendation.Index != nil || len(rec.Recommendation.Nearest) == 0 {
		t.Fatalf("expected unqualified recommendation with nearest candidates, got %+v", rec.Recommendation)
	}
	click(t, tt, "#1")
	tt.Frame()
	click(t, tt, fmt.Sprintf("%s · #1", l10n.TR("sweep.action.show_command")))
	tt.Frame()
	click(t, tt, fmt.Sprintf("%s · #1", l10n.TR("sweep.action.view_report")))
	tt.Frame()
	if s.openedReport == nil || s.openedReport.reference != rec.Items[0].ReportPath {
		t.Fatalf("expected row #1 report %q opened via UI button, got %+v", rec.Items[0].ReportPath, s.openedReport)
	}

	assertPreviewHomeClean(t, home)
}
