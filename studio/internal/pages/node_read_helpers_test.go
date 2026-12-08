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

func waitRealNode(t *testing.T, svc *core.Service, nodeID string, check func(core.NodeSnapshot) bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if snap, err := svc.Node(nodeID); err == nil && check(snap) {
			return
		}
	}
	t.Fatalf("timeout waiting for %q", nodeID)
}

func newStageARealService(t *testing.T, nodeID, hostname string) (context.Context, *core.Service, *stubHub) {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "settings.json")
	raw, _ := json.Marshal(core.UserSettings{WorkspaceRoot: &dir})
	writeTestFile(t, cfg, raw)
	hub := &stubHub{
		peer:   &stubPeer{info: remote.NodePeerInfo{NodeID: nodeID, Hostname: hostname, Platform: "linux/amd64"}},
		events: make(chan remote.HubEvent, 256),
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
	waitRealNode(t, svc, nodeID, func(n core.NodeSnapshot) bool { return n.Online })
	return ctx, svc, hub
}

func newStageARealViewState(ctx context.Context, svc *core.Service) *viewState {
	s := &viewState{
		ctx:                 ctx,
		service:             svc,
		navigationViewState: navigationViewState{selected: "services"},
		benchmarksViewState: benchmarksViewState{denied: map[string]bool{}},
	}
	s.bindNodeReadAPI(svc)
	return s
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

func drainQueuedUI(ch chan func()) int {
	n := 0
	for {
		select {
		case fn := <-ch:
			fn()
			n++
		default:
			return n
		}
	}
}
