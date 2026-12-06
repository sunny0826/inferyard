//go:build ui_debug && !release

package pages

import (
	"testing"
	"time"

	"inferyard/studio/internal/l10n"
)

func TestPreviewBenchmarkRunningFailedSpeedAndResources(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1240, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.task_ready")))
	tt.Frame()
	s := p.state
	// Cancel confirmation holds benchmark completion until confirmed.
	click(t, tt, l10n.TR("dashboard.candidate.start"))
	p.advance(2 * time.Second)
	tt.Frame()
	if s.running() == nil {
		t.Fatalf("expected active preview run on task_ready, got tasks=%+v", s.tasks)
	}
	beforeDone := s.runProgress.Done
	p.advance(2 * time.Second)
	tt.Frame()
	if s.runProgress == nil || s.runProgress.Done <= beforeDone {
		t.Fatalf("expected live run progress to advance from %d, got %+v", beforeDone, s.runProgress)
	}
	click(t, tt, l10n.TR("common.confirm.cancel_run.label"))
	tt.Frame()
	settleMotion(tt)
	p.advance(12 * time.Second)
	tt.Frame()
	if s.running() == nil {
		t.Fatal("preview benchmark completed while cancel confirmation dialog was open")
	}
	click(t, tt, l10n.TR("common.confirm.cancel_run.confirm"))
	p.advance(time.Second)
	tt.Frame()
	if s.running() != nil || !tt.HasText(l10n.TR("dashboard.candidate.start")) {
		t.Fatalf("expected run cancelled and Start Benchmark restored, got %+v", s.running())
	}

	// Failed start recovers on retry.
	p.failNext = true
	click(t, tt, l10n.TR("dashboard.candidate.start"))
	p.advance(2 * time.Second)
	tt.Frame()
	if s.engineState.State != "failed" {
		t.Fatalf("expected failed engine state, got %q", s.engineState.State)
	}
	click(t, tt, l10n.TR("common.action.start_service"))
	p.advance(3 * time.Second)
	tt.Frame()
	if s.engineState.State != "running" || len(s.tasks) == 0 {
		t.Fatalf("expected retry to start engine and queue run: state=%q tasks=%d", s.engineState.State, len(s.tasks))
	}

	// Speed test history + missing timing diagnostics via task_completed -> Reports -> Speed.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.task_completed")))
	p.state.selected, p.state.reportsTab = "reports", reportsTabSpeed
	tt.Frame()
	s = p.state
	click(t, tt, "preview-speed-128k-gap")
	tt.Frame()
	click(t, tt, l10n.TR("speed.history.open_result"))
	p.advance(time.Second)
	tt.Frame()
	if s.speed.opened == nil || s.speed.opened.id != "preview-speed-128k-gap" {
		t.Fatalf("expected preview-speed-128k-gap opened, got %+v", s.speed.opened)
	}
	click(t, tt, l10n.TR("speed.result.diagnostics_fold"))
	tt.Frame()
	if want := speedReasonsLabel(l10n.LanguageZhHans, s.speed.opened.result.Measurement.Reasons); want == "" || !tt.HasText(want) {
		t.Fatalf("expected missing timing diagnostic %q: %v", want, tt.Texts())
	}
	click(t, tt, l10n.TR("speed.action.back_history"))
	tt.Frame()
	if s.speed.opened != nil {
		t.Fatal("expected back_history to return to speed history table")
	}

	assertPreviewHomeClean(t, home)
}
