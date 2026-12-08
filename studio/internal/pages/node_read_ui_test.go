package pages

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func TestStageANodeReadLocalFallbacksAndSpeedDedup(t *testing.T) {
	api := newFakeAPI(8)
	api.set(localSlice(svcs(testSvc("svc-1", "Qwen3-8B-Local", 18080)), core.EngineState{}, tasks(
		testTask("run-1", "running", "zh-core"), testTask("run-2", "queued", "zh-svg-pelican"),
		core.RunTask{TaskId: "speed-1", Kind: "context_speed", State: "running"},
	)))
	s, tt := mountNodeRead(t, api, core.LocalNodeID)
	s.speed = &speedWorkspace{current: &speedTask{id: "speed-1", stage: speedMeasuring}}
	tt.Frame()
	requireTexts(t, tt, "Qwen3-8B-Local", l10n.TR("services.section.discovered"))
	requireNoTexts(t, tt, l10n.TR("nodes.lib.offline_strip"))
	requireRole(t, tt, ui.RoleButton, queueLabel(2, 1))

	s.speed.current.id = "speed-unlisted"
	tt.Frame()
	requireQueuePopover(t, tt, 3, 1, "zh-core")
	s.sidebarQueueOpen = false
	reloadLocal := func(primary core.EngineState) {
		api.set(localSlice(nil, primary, nil))
		mustRefreshNode(t, s, core.LocalNodeID)
		tt.Frame()
	}

	s.speed, s.busy = nil, true
	reloadLocal(core.EngineState{})
	requireRole(t, tt, ui.RoleButton, l10n.TR("sidebar.status.queue_preparing"))
	s.busy = false

	reloadLocal(core.EngineState{State: "running", Origin: core.EngineOriginBenchmark, ModelName: "Primary-Fallback-4B", EngineName: "llama-cpp", Port: 18081})
	requireTexts(t, tt, "Primary-Fallback-4B")

	reloadLocal(core.EngineState{State: "failed", Error: core.Err("engine_start_failed")})
	requireTexts(t, tt, l10n.TR("services.failed.title"))
}

func TestStageANodeReadRemoteOnlineUnifiedPath(t *testing.T) {
	api := newFakeAPI(8)
	api.set(remoteSlice("node-gpu", true, svcs(testSvc("svc-rem-1", "Qwen3-32B-Remote", 18090)), tasks(testTask("r1", "running", "zh-core"), testTask("r2", "queued", "zh-svg-pelican"))))
	s, tt := mountNodeRead(t, api, "node-gpu")
	s.nodes.tunnels = []remote.TunnelInfo{{TunnelID: "tun-1", NodeID: "node-gpu", ServiceID: "svc-rem-1", RemotePort: 18090, LocalURL: "http://127.0.0.1:29090"}}
	tt.Frame()
	requireTexts(t, tt, "Qwen3-32B-Remote", "http://127.0.0.1:29090")
	requireNoTexts(t, tt, l10n.TR("services.section.discovered"), l10n.TR("nodes.lib.offline_strip"))
	requireQueuePopover(t, tt, 1, 1, "zh-core")
}

func TestStageANodeReadRemoteOfflineCachedSnapshot(t *testing.T) {
	api := newFakeAPI(8)
	api.set(remoteSlice("node-off", false, svcs(testSvc("svc-off", "DeepSeek-Cached-14B", 18091)), tasks(testTask("off-1", "queued", "zh-core"))))
	_, tt := mountNodeRead(t, api, "node-off")
	requireTexts(t, tt, "DeepSeek-Cached-14B", l10n.TR("nodes.lib.offline_strip"))
	requireRole(t, tt, ui.RoleButton, queueLabel(0, 1))
	for _, label := range []string{l10n.TR("services.card.action.benchmark"), l10n.TR("services.card.action.params"), l10n.TR("common.stop")} {
		if !requireRole(t, tt, ui.RoleButton, label).Disabled {
			t.Fatalf("offline %q should be disabled", label)
		}
	}
}

func TestStageANodeReadDisconnectReconnectResync(t *testing.T) {
	offlineStrip, benchLabel := l10n.TR("nodes.lib.offline_strip"), l10n.TR("services.card.action.benchmark")
	api := newFakeAPI(8)
	alpha := remoteSlice("node-flaky", true, svcs(testSvc("svc-1", "Alpha-Online-8B", 18100)), tasks(testTask("j1", "running", "zh-core")))
	api.set(alpha)
	s, tt := mountNodeRead(t, api, "node-flaky")
	requireTexts(t, tt, "Alpha-Online-8B")
	requireNoTexts(t, tt, offlineStrip)

	alpha.Online = false
	api.set(alpha)
	api.push("node-flaky", true, "node_connectivity")
	if d := mustPollNode(t, s); !d.ResyncRequired || d.Snapshot == nil || d.Snapshot.Online {
		t.Fatalf("offline resync: %+v", d)
	}
	tt.Frame()
	requireTexts(t, tt, "Alpha-Online-8B", offlineStrip)
	if !requireRole(t, tt, ui.RoleButton, benchLabel).Disabled {
		t.Fatal("disconnected benchmark enabled")
	}

	api.set(remoteSlice("node-flaky", true, svcs(testSvc("svc-2", "Beta-Reconnected-32B", 18101)), tasks(testTask("j2", "running", "zh-core"), testTask("j3", "running", "zh-svg-pelican"))))
	api.push("node-flaky", true, "node_connectivity")
	if d := mustPollNode(t, s); !d.ResyncRequired || d.Snapshot == nil || !d.Snapshot.Online {
		t.Fatalf("reconnect resync: %+v", d)
	}
	tt.Frame()
	requireTexts(t, tt, "Beta-Reconnected-32B")
	requireNoTexts(t, tt, offlineStrip, "Alpha-Online-8B")
	requireRole(t, tt, ui.RoleButton, queueLabel(2, 0))
	if requireRole(t, tt, ui.RoleButton, benchLabel).Disabled {
		t.Fatal("reconnected benchmark disabled")
	}
}

func TestStageANodeReadCursorExpiryRecovery(t *testing.T) {
	api := newFakeAPI(4)
	api.set(remoteSlice("node-wrap", true, svcs(testSvc("svc-old", "Old-Model-4B", 18200)), tasks(testTask("old-1", "queued", ""))))
	s, tt := mountNodeRead(t, api, "node-wrap")
	c0 := s.runtimeRead.guard.Cursor()
	requireTexts(t, tt, "Old-Model-4B")

	for range 10 {
		api.push("", false, "")
	}
	fresh := testSvc("svc-fresh", "Fresh-After-Wrap-14B", 18201)
	api.set(remoteSlice("node-wrap", true, svcs(fresh), tasks(testTask("f1", "running", ""), testTask("f2", "running", ""))))
	if d := mustPollNode(t, s); !d.ResyncRequired || d.ResyncReason != "cursor_expired" || d.NextCursor <= c0 {
		t.Fatalf("expected cursor_expired resync: %+v", d)
	}
	tt.Frame()
	requireTexts(t, tt, "Fresh-After-Wrap-14B")
	requireNoTexts(t, tt, "Old-Model-4B")
	requireRole(t, tt, ui.RoleButton, queueLabel(2, 0))

	api.set(remoteSlice("node-wrap", true, svcs(fresh), tasks(testTask("f1", "running", ""), testTask("f2", "running", ""), testTask("f3", "queued", ""))))
	api.push("node-wrap", true, "")
	if inc := mustPollNode(t, s); !inc.Changed || inc.ResyncRequired || inc.Snapshot == nil {
		t.Fatalf("expected re-projected delta after recovery: %+v", inc)
	}
	tt.Frame()
	requireRole(t, tt, ui.RoleButton, queueLabel(2, 1))
}

func TestStageANodeReadNodeSwitchLateArrivalDiscarded(t *testing.T) {
	api := newFakeAPI(8)
	api.set(remoteSlice("node-a", true, svcs(testSvc("svc-a", "Alpha-7B", 18300)), tasks(testTask("a1", "running", ""))))
	api.set(remoteSlice("node-b", true, svcs(testSvc("svc-b", "Beta-14B", 18301)), tasks(testTask("b1", "queued", ""))))

	s, tt := mountNodeRead(t, api, "node-a")
	genA, curA := s.runtimeRead.guard.Generation(), s.runtimeRead.guard.Cursor()
	requireTexts(t, tt, "Alpha-7B")

	staleA := remoteSlice("node-a", true, svcs(testSvc("svc-s", "Alpha-Stale-Late-7B", 18302)), tasks(testTask("s1", "running", ""), testTask("s2", "running", "")))
	s.switchRuntimeNode("node-b")
	mustRefreshNode(t, s, "node-b")
	tt.Frame()
	wantBeta := queueLabel(0, 1)
	requireTexts(t, tt, "Beta-14B")
	requireRole(t, tt, ui.RoleButton, wantBeta)

	if s.commitRuntimeSnapshot("node-a", genA, staleA, curA+10) ||
		s.commitRuntimeDelta("node-a", genA, core.RuntimeDelta{NodeID: "node-a", Changed: true, NextCursor: curA + 11, ResyncRequired: true, Snapshot: &staleA}) {
		t.Fatal("stale node-a accepted after switch")
	}
	tt.Frame()
	requireTexts(t, tt, "Beta-14B")
	requireNoTexts(t, tt, "Alpha-Stale-Late-7B", "Alpha-7B")
	requireRole(t, tt, ui.RoleButton, wantBeta)
}
