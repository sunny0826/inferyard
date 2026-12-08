//go:build ui_debug && !release

package pages

import (
	"testing"
	"time"

	"inferyard/studio/internal/inferyard"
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
	pausedTask := s.running()
	if pausedTask == nil || s.runProgress == nil {
		t.Fatalf("expected active run when cancel confirmation opened: task=%+v progress=%+v", pausedTask, s.runProgress)
	}
	pausedTaskID, pausedDone := pausedTask.TaskId, s.runProgress.Done
	p.advance(20 * time.Second)
	tt.Frame()
	if active := s.running(); active == nil || active.TaskId != pausedTaskID || s.runProgress == nil || s.runProgress.Done != pausedDone {
		t.Fatalf("preview benchmark advanced or completed while cancel confirmation dialog was open: active=%+v wantTask=%q progress=%+v wantDone=%d", active, pausedTaskID, s.runProgress, pausedDone)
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

func TestPreviewBenchmarkTwoBundleInspectionWindow(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1240, 2200)

	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.task_ready")))
	tt.Frame()
	s := p.state
	if got := s.checkedBundles(); len(got) != 1 || got[0] != inferyard.DefaultBundleCore {
		t.Fatalf("expected default checked bundles [%s], got %v", inferyard.DefaultBundleCore, got)
	}
	requireTexts(t, tt, inferyard.DefaultBundleCore, inferyard.DefaultBundlePelican)
	click(t, tt, inferyard.DefaultBundlePelican)
	tt.Frame()
	click(t, tt, l10n.TR("dashboard.candidate.start"))
	p.advance(1200 * time.Millisecond)
	tt.Frame()
	queueWaitingLabel := l10n.TRf("sidebar.status.queue_running_waiting", "running", 1, "waiting", 1)
	if active := s.running(); active == nil || emptyText(active.Bundle) != inferyard.DefaultBundleCore {
		t.Fatalf("expected %s running after startup, got %+v", inferyard.DefaultBundleCore, active)
	}
	if q := s.queueActivity(); q != (queueActivity{running: 1, waiting: 1}) {
		t.Fatalf("expected 1 running + 1 waiting after startup, got %+v", q)
	}
	requireFind(t, tt, queueWaitingLabel)

	// Stay on zh-core across 10s virtual (5s wall clock at 2x) so native UI engine/queue
	// popover inspection never races bundle promotion.
	p.advance(10 * time.Second)
	tt.Frame()
	if active := s.running(); active == nil || emptyText(active.Bundle) != inferyard.DefaultBundleCore {
		t.Fatalf("expected %s still running after 10s virtual inspection window, got %+v", inferyard.DefaultBundleCore, active)
	}
	if q := s.queueActivity(); q != (queueActivity{running: 1, waiting: 1}) {
		t.Fatalf("expected queued pelican preserved during inspection window, got %+v", q)
	}
	requireFind(t, tt, queueWaitingLabel)

	// After zh-core finishes at 15s virtual, zh-svg-pelican remains active across a 2s virtual
	// (1s wall clock at 2x) observation window before completing and producing the report.
	p.advance(7 * time.Second)
	tt.Frame()
	if active := s.running(); active == nil || emptyText(active.Bundle) != inferyard.DefaultBundlePelican {
		t.Fatalf("expected %s running after %s completes, got %+v", inferyard.DefaultBundlePelican, inferyard.DefaultBundleCore, active)
	}
	if q := s.queueActivity(); q != (queueActivity{running: 1, waiting: 0}) {
		t.Fatalf("expected pelican sole active task, got %+v", q)
	}

	p.advance(3 * time.Second)
	tt.Frame()
	if s.running() != nil || s.busy || s.task.report == "" {
		t.Fatalf("expected benchmark completed with report, got running=%+v busy=%v report=%q", s.running(), s.busy, s.task.report)
	}
	assertPreviewHomeClean(t, home)
}
