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

	// 1. task_running: live run progress advances on tick, then cancel resets task cleanly.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.task_running")))
	tt.Frame()
	s := p.state
	beforeDone := s.runProgress.Done
	p.advance(2 * time.Second)
	tt.Frame()
	if s.runProgress == nil || s.runProgress.Done <= beforeDone {
		t.Fatalf("expected live run progress to advance from %d, got %+v", beforeDone, s.runProgress)
	}
	p.dispatch(previewCancelRun{id: "preview-run"})
	p.advance(2 * time.Second)
	tt.Frame()
	if s.running() != nil {
		t.Fatalf("expected running benchmark cancelled in memory, got %+v", s.running())
	}

	// 2. task_failed: engine_start_failed recovery -> retryBenchmark starts engine and queues run.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.task_failed")))
	tt.Frame()
	s = p.state
	if s.engineState.State != "failed" {
		t.Fatalf("expected failed engine state in task_failed, got %q", s.engineState.State)
	}
	s.retryBenchmark()
	p.advance(3 * time.Second)
	tt.Frame()
	if s.engineState.State != "running" || len(s.tasks) == 0 {
		t.Fatalf("expected retryBenchmark to start engine and queue run: state=%q tasks=%d", s.engineState.State, len(s.tasks))
	}

	// 3. speed_running: cancel active 64K measurement cleanly via cancelSpeed.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.speed_running")))
	tt.Frame()
	s = p.state
	if s.speed == nil || s.speed.current == nil || !s.speed.current.active() {
		t.Fatalf("expected active speed task in speed_running, got %+v", s.speed)
	}
	s.cancelSpeed()
	p.advance(2 * time.Second)
	tt.Frame()
	if s.speed.current != nil && s.speed.current.active() {
		t.Fatalf("expected speed task cancelled in memory, got %+v", s.speed.current)
	}

	// 4. speed_history_results: open incomplete 128K speed result, expand diagnostics fold, and return to history.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.speed_history_results")))
	tt.Frame()
	s = p.state
	s.openSpeed("preview-speed-128k-gap")
	p.advance(time.Second)
	tt.Frame()
	if s.speed.opened == nil || s.speed.opened.id != "preview-speed-128k-gap" {
		t.Fatalf("expected preview-speed-128k-gap opened, got %+v", s.speed.opened)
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
