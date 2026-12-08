package pages

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/design"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

type fakeEv struct {
	id           uint64
	node, resync string
	rel          bool
}

type fakeAPI struct {
	cap    int
	cursor uint64
	ring   []fakeEv
	nodes  map[string]core.NodeRuntimeSlice
}

func newFakeAPI(ringCap int) *fakeAPI {
	return &fakeAPI{cap: max(ringCap, 1), cursor: 100, nodes: map[string]core.NodeRuntimeSlice{}}
}

func cloneSlice(s core.NodeRuntimeSlice) core.NodeRuntimeSlice {
	s.Services = append([]core.EngineState(nil), s.Services...)
	s.ExitNotices = append([]core.ServiceExitNotice(nil), s.ExitNotices...)
	s.Tasks = append([]core.RunTask(nil), s.Tasks...)
	return s
}

func (f *fakeAPI) set(s core.NodeRuntimeSlice) {
	f.nodes[core.CanonicalNodeID(s.NodeID)] = cloneSlice(s)
}

func (f *fakeAPI) push(node string, rel bool, resync string) {
	f.cursor++
	f.ring = append(f.ring, fakeEv{id: f.cursor, node: node, rel: rel, resync: resync})
	if len(f.ring) > f.cap {
		f.ring = f.ring[len(f.ring)-f.cap:]
	}
}

func (f *fakeAPI) ReadNodeRuntime(nodeID string) (core.NodeRuntimeSlice, uint64, error) {
	if snap, ok := f.nodes[core.CanonicalNodeID(nodeID)]; ok {
		return cloneSlice(snap), f.cursor, nil
	}
	return core.NodeRuntimeSlice{}, f.cursor, core.Err("not_found")
}

func (f *fakeAPI) SubscribeRuntime() (<-chan struct{}, func(), uint64) {
	return make(chan struct{}, 1), func() {}, 0
}

func (f *fakeAPI) PollRuntimeDelta(nodeID string, after uint64) (core.RuntimeDelta, error) {
	id := core.CanonicalNodeID(nodeID)
	snap, ok := f.nodes[id]
	if !ok {
		return core.RuntimeDelta{NodeID: id, NextCursor: f.cursor, ResyncRequired: true}, core.Err("not_found")
	}
	resync := func(reason string) (core.RuntimeDelta, error) {
		cp := cloneSlice(snap)
		return core.RuntimeDelta{NodeID: id, Changed: true, NextCursor: f.cursor, ResyncRequired: reason != "", ResyncReason: reason, Snapshot: &cp}, nil
	}
	if after == 0 || after > f.cursor || (len(f.ring) > 0 && after+1 < f.ring[0].id) || (len(f.ring) == 0 && after != f.cursor) {
		return resync("cursor_expired")
	}
	rel, reason := false, ""
	for _, ev := range f.ring {
		if ev.id > after && ev.rel && (ev.node == "" || ev.node == id) {
			rel = true
			if ev.resync != "" {
				reason = ev.resync
			}
		}
	}
	if !rel {
		return core.RuntimeDelta{NodeID: id, NextCursor: f.cursor}, nil
	}
	return resync(reason)
}

type stubPeer struct{ info remote.NodePeerInfo }

func (p *stubPeer) NodeID() string                               { return p.info.NodeID }
func (p *stubPeer) Info() remote.NodePeerInfo                    { return p.info }
func (p *stubPeer) Connected() bool                              { return true }
func (p *stubPeer) Close() error                                 { return nil }
func (p *stubPeer) Call(context.Context, string, any, any) error { return nil }

type stubHub struct {
	remote.Hub
	peer   *stubPeer
	events chan remote.HubEvent
}

func (h *stubHub) Start(context.Context) error { return nil }
func (h *stubHub) Close() error                { return nil }
func (h *stubHub) ActivePairingSession() (remote.PairingSession, bool) {
	return remote.PairingSession{}, false
}
func (h *stubHub) PendingPairingRequests() []remote.PairingRequest   { return nil }
func (h *stubHub) Tunnels() []remote.TunnelInfo                      { return nil }
func (h *stubHub) SubscribeEvents() (<-chan remote.HubEvent, func()) { return h.events, func() {} }
func (h *stubHub) Peers() []remote.NodePeer                          { return []remote.NodePeer{h.peer} }
func (h *stubHub) Peer(id string) (remote.NodePeer, bool) {
	return h.peer, h.peer != nil && h.peer.info.NodeID == id
}
func (h *stubHub) emit(nodeID, name string, payload any) {
	raw, _ := json.Marshal(payload)
	h.events <- remote.HubEvent{Type: remote.HubEventPeerEvent, NodeID: nodeID, EventName: name, Payload: raw}
}

func testSvc(id, model string, port int) core.EngineState {
	return runningStandaloneSvc(id, model, "llama-cpp", "llama-cpp", 16384, port)
}

func testTask(id, state, bundle string) core.RunTask {
	t := core.RunTask{TaskId: id, Kind: "run", State: state, Queued: state == "queued"}
	if bundle != "" {
		t.Bundle = ptr(bundle)
	}
	return t
}

func svcs(list ...core.EngineState) []core.EngineState { return list }
func tasks(list ...core.RunTask) []core.RunTask        { return list }

func remoteSlice(id string, online bool, s []core.EngineState, tk []core.RunTask) core.NodeRuntimeSlice {
	return core.NodeRuntimeSlice{NodeID: id, DisplayName: id, IsRemote: true, Online: online, Services: s, Tasks: tk}
}

func localSlice(s []core.EngineState, primary core.EngineState, tk []core.RunTask) core.NodeRuntimeSlice {
	return core.ProjectLocalRuntimeSlice("local", s, primary, nil, tk)
}

func queueLabel(running, waiting int) string {
	if waiting > 0 {
		return l10n.TRf("sidebar.status.queue_running_waiting", "running", running, "waiting", waiting)
	}
	return l10n.TRf("sidebar.status.queue_running", "running", running)
}

func requireQueuePopover(t *testing.T, tt *ui.Tester, running, waiting int, taskText string) {
	t.Helper()
	want := queueLabel(running, waiting)
	requireRole(t, tt, ui.RoleButton, want)
	click(t, tt, want)
	tt.Frame()
	requireTexts(t, tt, l10n.TR("shell.header.task_queue"), taskText)
}

func mustRefreshNode(t *testing.T, s *viewState, nodeID string) {
	t.Helper()
	if err := s.refreshRuntimeSlice(nodeID); err != nil {
		t.Fatalf("refresh %q: %v", nodeID, err)
	}
}

func mustPollNode(t *testing.T, s *viewState) core.RuntimeDelta {
	t.Helper()
	d, ok, err := s.pollRuntimeSlice()
	if err != nil || !ok {
		t.Fatalf("poll failed: ok=%v err=%v delta=%+v", ok, err, d)
	}
	return d
}

func newNodeReadTester(s *viewState) *ui.Tester {
	return ui.NewTesterWith(func(c *ui.Context) {
		design.SetMotionInstant(c, true)
		ui.Themed(c, studioThemeFor(c, false)).Fill().Children(func() {
			ui.Column(c).Lang(uiLang(c)).Fill().Padding(12).Gap(12).Children(func() {
				ui.Row(c.Key("stage-a-queue")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() { s.sidebarQueueRow(c) })
				s.servicesView(c)
			})
		})
	}, 960, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
}

func mountNodeRead(t *testing.T, api core.NodeReadAPI, nodeID string) (*viewState, *ui.Tester) {
	t.Helper()
	s := readyState("services")
	s.serveSupported = true
	s.bindNodeReadAPI(api)
	mustRefreshNode(t, s, nodeID)
	tt := newNodeReadTester(s)
	tt.Frame()
	return s, tt
}

func waitRealNode(t *testing.T, svc *core.Service, nodeID string, check func(core.NodeSnapshot) bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if snap, err := svc.Node(nodeID); err == nil && check(snap) {
			return
		}
	}
	t.Fatalf("timeout waiting for %q", nodeID)
}

func TestStageANodeReadProductionWiringRealService(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "settings.json")
	raw, _ := json.Marshal(core.UserSettings{WorkspaceRoot: &dir})
	writeTestFile(t, cfg, raw)
	hub := &stubHub{
		peer:   &stubPeer{info: remote.NodePeerInfo{NodeID: "node-prod", Hostname: "prod-gpu", Platform: "linux/amd64"}},
		events: make(chan remote.HubEvent, 64),
	}
	ctx, cancel := context.WithCancel(context.Background())
	svc, err := core.New(ctx, core.Options{
		SettingsPath: cfg, RemoteHub: hub,
		Execute: func(context.Context, string, ...string) (inferyard.Execution, error) {
			return inferyard.Execution{}, nil
		},
	})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = svc.Shutdown(context.Background()) })
	waitRealNode(t, svc, "node-prod", func(n core.NodeSnapshot) bool { return n.Online })

	s := &viewState{ctx: ctx, service: svc, navigationViewState: navigationViewState{selected: "services"}, benchmarksViewState: benchmarksViewState{denied: map[string]bool{}}}
	s.bootstrap()
	if s.nodeReadAPI() != svc || s.nodes.setActiveNodeFn == nil {
		t.Fatal("bootstrap did not wire NodeReadAPI")
	}

	s.selectViewNode("node-prod")
	hub.emit("node-prod", remote.EventServiceUpdated, map[string]any{"service": testSvc("svc-1", "Qwen3-32B-Live", 18400)})
	hub.emit("node-prod", remote.EventJobUpdated, map[string]any{"job": testTask("job-1", "starting", "zh-core")})
	waitRealNode(t, svc, "node-prod", func(n core.NodeSnapshot) bool { return len(n.Services) == 1 && len(n.Jobs) == 1 })

	s.refreshMask(refreshCore)
	tt := newNodeReadTester(s)
	tt.Frame()
	requireTexts(t, tt, "Qwen3-32B-Live")
	requireNoTexts(t, tt, l10n.TR("services.section.discovered"), l10n.TR("nodes.lib.offline_strip"))
	requireRole(t, tt, ui.RoleButton, queueLabel(1, 0))

	hub.emit("node-prod", remote.EventJobProgress, map[string]any{
		"job_id": "job-1", "run_id": "run-prod-77", "progress": core.RunProgress{Done: 1, Total: ptr(int64(4)), CurrentCaseId: ptr("c1")},
	})
	hub.emit("node-prod", remote.EventServiceUpdated, map[string]any{"service": testSvc("svc-2", "Llama-70B-Live", 18401)})
	hub.emit("node-prod", remote.EventJobUpdated, map[string]any{"job": testTask("job-2", "queued", "zh-svg-pelican")})
	waitRealNode(t, svc, "node-prod", func(n core.NodeSnapshot) bool {
		return len(n.Services) == 2 && len(n.Jobs) == 2 && n.Jobs[1].Task.State == "running" && n.Jobs[1].Task.RunId != nil
	})

	s.pollRuntimeSliceSerialized()
	tt.Frame()
	requireTexts(t, tt, "Qwen3-32B-Live", "Llama-70B-Live")
	requireQueuePopover(t, tt, 1, 1, "zh-core")
}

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
