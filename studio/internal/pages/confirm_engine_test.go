package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

func engineStopState() *viewState {
	s := testState()
	s.task.stage = "bind"
	s.engineState = core.EngineState{State: "running", Pid: 42, StartTicks: 111, Endpoint: "http://127.0.0.1:48857"}
	return &s
}

func TestStopConfirmationDoesNotStopReplacement(t *testing.T) {
	s := engineStopState()
	stops := 0
	s.stopEngineAPI = func() (core.EngineState, *core.ApiError) {
		s.engineState.State = "stopping"
		stops++
		return s.engineState, nil
	}
	tt := ui.NewTester(func(c *ui.Context) { ui.Column(c).Children(func() { s.serviceView(c) }) }, 1120, 1200)
	click(t, tt, "停止服务")
	tt.Frame()
	s.engineState = core.EngineState{State: "running", Pid: 43, StartTicks: 222}
	tt.Frame()
	tt.Click("确认停止服务")
	tt.Frame()
	if stops != 0 {
		t.Fatalf("replacement engine was stopped %d times", stops)
	}
}

func TestRemoteTaskCancelAndRemoteServiceStopConfirmation(t *testing.T) {
	s := readyState("benchmarks")
	s.nodes.activeID = "node-remote-1"
	s.nodes.snapshots = []core.NodeSnapshot{{
		Record: core.NodeRecord{NodeID: "node-remote-1", DisplayName: "GPU Box"},
		Online: true,
		Services: []core.EngineState{{
			ServiceID: "svc-remote-1",
			State:     "running",
			ModelName: "Qwen3-8B",
		}},
		Jobs: []core.RemoteNodeJob{{
			Task: core.RunTask{TaskId: "job-remote-1", State: "running"},
		}},
	}}
	// Local benchmark running must NOT block stopping a service on an idle remote node.
	s.tasks = []core.RunTask{{TaskId: "local-run-1", State: "running"}}

	if !s.destructiveTargetValid(destructiveRequest{kind: string(destructiveCancelRun), id: "job-remote-1"}) {
		t.Fatal("expected running remote benchmark task to be valid for cancel confirmation")
	}
	if s.destructiveTargetValid(destructiveRequest{kind: string(destructiveStopService), id: "svc-remote-1"}) {
		t.Fatal("expected remote service stop to be blocked while remote job is running")
	}
	// Once remote job finishes, stopping the remote service must succeed even with a local run active.
	s.nodes.snapshots[0].Jobs[0].Task.State = "done"
	if s.destructiveTargetValid(destructiveRequest{kind: string(destructiveCancelRun), id: "job-remote-1"}) {
		t.Fatal("expected completed remote benchmark task to be invalid for cancel confirmation")
	}
	if !s.destructiveTargetValid(destructiveRequest{kind: string(destructiveStopService), id: "svc-remote-1"}) {
		t.Fatal("expected remote service stop to be allowed while only local benchmark is active")
	}
	// Offline remote node must reject both remote cancel and remote service stop.
	s.nodes.snapshots[0].Jobs[0].Task.State = "running"
	s.nodes.snapshots[0].Online = false
	if s.destructiveTargetValid(destructiveRequest{kind: string(destructiveCancelRun), id: "job-remote-1"}) {
		t.Fatal("expected offline remote node cancel to be invalid")
	}
	if s.destructiveTargetValid(destructiveRequest{kind: string(destructiveStopService), id: "svc-remote-1"}) {
		t.Fatal("expected offline remote node service stop to be invalid")
	}
}
