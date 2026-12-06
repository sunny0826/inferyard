//go:build ui_debug && !release

package pages

import (
	"context"
	"testing"
	"time"

	"inferyard/studio/internal/l10n"
)

func TestPreviewBenchmarkRunningFailedSpeedAndResources(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1240, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.task_ready")))
	tt.Frame()
	s := p.state
	click(t, tt, l10n.TR("dashboard.candidate.start"))
	p.advance(2 * time.Second)
	tt.Frame()
	if s.running() == nil {
		t.Fatalf("expected clicking Start Benchmark on task_ready to start a run, got tasks=%+v", s.tasks)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.task_running")))
	tt.Frame()
	s = p.state
	beforeDone := s.runProgress.Done
	p.advance(2 * time.Second)
	tt.Frame()
	if s.runProgress == nil || s.runProgress.Done <= beforeDone {
		t.Fatalf("expected live run progress to advance from %d, got %+v", beforeDone, s.runProgress)
	}
	click(t, tt, l10n.TR("common.confirm.cancel_run.label"))
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("common.confirm.cancel_run.confirm"))
	p.advance(2 * time.Second)
	tt.Frame()
	if s.running() != nil {
		t.Fatalf("expected running benchmark cancelled via UI button, got %+v", s.running())
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.task_failed")))
	tt.Frame()
	s = p.state
	if s.engineState.State != "failed" {
		t.Fatalf("expected failed engine state in task_failed, got %q", s.engineState.State)
	}
	click(t, tt, l10n.TR("dashboard.service.start_button"))
	p.advance(3 * time.Second)
	tt.Frame()
	if s.engineState.State != "running" || len(s.tasks) == 0 {
		t.Fatalf("expected Start Service button to start engine and queue run: state=%q tasks=%d", s.engineState.State, len(s.tasks))
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.speed_running")))
	tt.Frame()
	s = p.state
	if s.speed == nil || s.speed.current == nil || !s.speed.current.active() {
		t.Fatalf("expected active speed task in speed_running, got %+v", s.speed)
	}
	click(t, tt, l10n.TR("speed.cancel.label"))
	tt.Frame()
	settleMotion(tt)
	click(t, tt, l10n.TR("speed.cancel.confirm"))
	p.advance(2 * time.Second)
	tt.Frame()
	if s.speed.current != nil && s.speed.current.active() {
		t.Fatalf("expected speed task cancelled via UI confirmation, got %+v", s.speed.current)
	}

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.speed_history_results")))
	tt.Frame()
	s = p.state
	click(t, tt, "preview-speed-128k-gap")
	tt.Frame()
	click(t, tt, l10n.TR("speed.history.open_result"))
	p.advance(time.Second)
	tt.Frame()
	if s.speed.opened == nil || s.speed.opened.id != "preview-speed-128k-gap" {
		t.Fatalf("expected preview-speed-128k-gap opened via UI button, got %+v", s.speed.opened)
	}
	click(t, tt, l10n.TR("speed.result.diagnostics_fold"))
	tt.Frame()
	wantDiag := speedReasonsLabel(l10n.LanguageZhHans, s.speed.opened.result.Measurement.Reasons)
	if wantDiag == "" || !tt.HasText(wantDiag) {
		t.Fatalf("expected missing timing diagnostic %q after expanding fold: %v", wantDiag, tt.Texts())
	}
	click(t, tt, l10n.TR("speed.action.back_history"))
	tt.Frame()
	if s.speed.opened != nil {
		t.Fatal("expected back_history to return to speed history table")
	}

	assertPreviewHomeClean(t, home)
}

func TestPreviewCancelConfirmationHoldsBenchmarkCompletion(t *testing.T) {
	home := isolatePreviewHome(t)
	p := newPreviewSession(context.Background())
	tt := previewTester(p, 1240, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.task_ready")))
	tt.Frame()
	click(t, tt, l10n.TR("dashboard.candidate.start"))
	p.advance(2 * time.Second)
	tt.Frame()
	if p.state.running() == nil {
		t.Fatal("expected active preview run before opening cancel confirmation")
	}

	click(t, tt, l10n.TR("common.confirm.cancel_run.label"))
	tt.Frame()
	settleMotion(tt)
	p.advance(12 * time.Second)
	tt.Frame()
	if p.state.running() == nil {
		t.Fatal("preview benchmark completed while cancel confirmation dialog was open")
	}
	click(t, tt, l10n.TR("common.confirm.cancel_run.confirm"))
	p.advance(time.Second)
	tt.Frame()
	if p.state.running() != nil {
		t.Fatalf("expected run cancelled after confirming, got %+v", p.state.running())
	}
	if !tt.HasText(l10n.TR("dashboard.candidate.start")) {
		t.Fatal("expected Start Benchmark button restored after cancelling run")
	}

	assertPreviewHomeClean(t, home)
}
