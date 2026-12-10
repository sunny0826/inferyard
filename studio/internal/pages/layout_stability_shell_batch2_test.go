package pages

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func b2Btn(t *testing.T, tt *ui.Tester, key string) ui.Rect {
	t.Helper()
	return requireRole(t, tt, ui.RoleButton, l10n.TR(key)).Bounds
}

func b2Dlg(t *testing.T, tt *ui.Tester, title string) ui.Rect {
	t.Helper()
	return requireRole(t, tt, ui.RoleDialog, title).Bounds
}

func b2Settle(tt *ui.Tester) {
	tt.Frame()
	settleMotion(tt)
}

func TestBatch2WorkspaceSwitcherAndSidebarNavStability(t *testing.T) {
	infLbl, benchLbl := l10n.TR("workspace.inference"), l10n.TR("workspace.benchmark")
	for _, w := range []float32{204, 214} {
		s := readyState("overview")
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Box(c).Width(w - 16).Children(func() { s.workspaceModeSwitcher(c) })
		}, int(w), 80)
		tt.Frame()
		i1, b1 := requireFind(t, tt, infLbl), requireFind(t, tt, benchLbl)
		tt.Frame()
		i2, b2 := requireFind(t, tt, infLbl), requireFind(t, tt, benchLbl)
		if !almostEq(i1.X, i2.X, 0.5) || !almostEq(b1.X, b2.X, 0.5) {
			t.Fatalf("w=%.0f F1->2 jump: inf %.1f->%.1f bench %.1f->%.1f", w, i1.X, i2.X, b1.X, b2.X)
		}
		s.selected = "benchmarks"
		s.managedServices = []core.EngineState{{ServiceID: "svc-1", State: "running"}}
		tt.Frame()
		iD, bD := requireFind(t, tt, infLbl), requireFind(t, tt, benchLbl)
		if !almostEq(i2.X, iD.X, 0.5) || !almostEq(b2.X, bD.X, 0.5) {
			t.Fatalf("w=%.0f showDot shift: inf %.1f->%.1f bench %.1f->%.1f", w, i2.X, iD.X, b2.X, bD.X)
		}
	}

	sQ := readyState("overview")
	var bellX float32
	ttQ := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Width(220).AlignItems(ui.Center).Gap(4).Children(func() {
			sQ.sidebarQueueRow(c)
			bellX = ui.Box(c).Size(30, 30).LayoutBounds().X
		})
	}, 260, 80)
	ttQ.Frame()
	x0 := bellX
	sQ.busy = true
	ttQ.Frame()
	ttQ.Advance(100 * time.Millisecond)
	ttQ.Frame()
	if !almostEq(x0, bellX, 0.5) {
		t.Fatalf("brief busy shifted footer: %.1f -> %.1f", x0, bellX)
	}
	if _, ok := ttQ.AccessByRole(ui.RoleButton, l10n.TR("sidebar.status.queue_preparing")); ok {
		t.Fatal("brief busy (<300ms) flashed queue icon")
	}
	ttQ.Advance(250 * time.Millisecond)
	ttQ.Frame()
	b2Btn(t, ttQ, "sidebar.status.queue_preparing")

	sNav := readyState("overview")
	ttNav := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Width(232).FillHeight().Children(func() { sNav.renderLeftNav(c, false) })
	}, 260, 480)
	b2Settle(ttNav)
	y0 := b2Btn(t, ttNav, "nav.models").Y
	sNav.managedServices = []core.EngineState{{ServiceID: "s1", State: "running", Endpoint: "http://127.0.0.1:8080/v1", ModelName: "qwen3"}}
	ttNav.Frame()
	ttNav.Advance(80 * time.Millisecond)
	ttNav.Frame()
	yMid := b2Btn(t, ttNav, "nav.models").Y
	settleMotion(ttNav)
	y1 := b2Btn(t, ttNav, "nav.models").Y
	if !(y1 > y0+20) || !(yMid > y0 && yMid < y1) {
		t.Fatalf("sidebarNavRow did not glide: %.1f -> %.1f -> %.1f", y0, yMid, y1)
	}
}

func TestBatch2PageHeaderAndUpdateBadgeStability(t *testing.T) {
	s, rel := readyState("overview"), &core.UpdateRelease{Version: "0.0.46"}
	var badgeW float32
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Width(600).AlignItems(ui.Center).Children(func() { s.updateHeaderBadgeCompact(c, false) })
	}, 640, 80)
	for i, st := range []core.UpdateState{
		{State: core.UpdateDownloading, CurrentVersion: "0.0.17", Release: rel},
		{State: core.UpdateDownloading, CurrentVersion: "0.0.17", Release: rel, DownloadedBytes: 50, TotalBytes: ptr(int64(100))},
		{State: core.UpdateVerifying, CurrentVersion: "0.0.17", Release: rel},
		{State: core.UpdateApplying, CurrentVersion: "0.0.17", Release: rel},
		{State: core.UpdateReadyToApply, CurrentVersion: "0.0.17", Release: rel},
	} {
		s.updateState = st
		b2Settle(tt)
		lbl, _, _, _ := updateBadgePresentationFor("", st)
		w := requireRole(t, tt, ui.RoleButton, lbl).Bounds.W
		if i == 0 {
			badgeW = w
		} else if !almostEq(badgeW, w, 1.0) {
			t.Fatalf("update badge shifted on %q: %.1f -> %.1f", st.State, badgeW, w)
		}
	}

	sSw := readyState("benchmarks")
	sSw.sweeps = []core.SweepRecord{{
		ID: "sw-1", State: core.SweepStateRunning,
		Base:  core.StandaloneStartRequest{Model: "qwen3-8b", Engine: "llama-cpp"},
		Items: []core.SweepItem{{SweepPlanItem: core.SweepPlanItem{Status: core.SweepItemDone}, Metrics: &core.ReportCompareMetrics{}}},
	}}
	sSw.sweepResult = &sweepResultState{openedID: "sw-1"}
	ttSw := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Width(900).Height(48).Children(func() { sSw.renderShellContentTitle(c, sSw.sweepResultPageHeader(c), nil) })
	}, 960, 80)
	b2Settle(ttSw)
	badge0 := requireFind(t, ttSw, sweepStateLabelFor(nil, core.SweepStateRunning))
	share0 := b2Btn(t, ttSw, "share_card.action.export").X
	sSw.sweeps[0].State = core.SweepStateInterrupted
	ttSw.Frame()
	ttSw.Advance(80 * time.Millisecond)
	ttSw.Frame()
	shareMid := b2Btn(t, ttSw, "share_card.action.export").X
	settleMotion(ttSw)
	share1 := b2Btn(t, ttSw, "share_card.action.export").X
	badge1 := requireFind(t, ttSw, sweepStateLabelFor(nil, core.SweepStateInterrupted))
	if !almostEq(badge0.X, badge1.X, 1.0) || !(share0 > share1+20) || !(shareMid < share0 && shareMid > share1) {
		t.Fatalf("sweep header badge/Share shift: badge %.1f->%.1f share %.1f->%.1f->%.1f", badge0.X, badge1.X, share0, shareMid, share1)
	}
}

func TestBatch2EnvironmentStripStability(t *testing.T) {
	s := readyState("overview")
	s.ready.CLI.Status, s.settingsLoaded, s.workspace = "not_found", true, "/tmp/ws"
	s.settings.Effective.WorkspaceRoot = ptr("/tmp/ws")
	s.envState = core.EnvironmentState{
		Phase: core.EnvPhaseIdle,
		Steps: []core.SetupStep{
			{ID: core.StepDirectories, Status: core.StepPending},
			{ID: core.StepCLI, Status: core.StepPending},
			{ID: core.StepWorkspace, Status: core.StepPending},
			{ID: core.StepDeviceScan, Status: core.StepPending},
		},
	}
	var below ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(860).Gap(12).Children(func() {
			s.environmentStrip(c)
			below = ui.Box(c).FillWidth().Height(20).LayoutBounds()
		})
	}, 920, 640)
	b2Settle(tt)
	title0, cli0, cta0 := requireFind(t, tt, l10n.TR("env.strip.idle_title")), requireFind(t, tt, l10n.TR("env.step.cli")), b2Btn(t, tt, "env.action.start_setup").W

	s.envState.Phase, s.envState.Cancelable, s.envState.Steps[0].Status = core.EnvPhaseRunning, true, core.StepRunning
	tt.Frame()
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	ctaMid := b2Btn(t, tt, "common.cancel").W
	settleMotion(tt)
	cta1 := b2Btn(t, tt, "common.cancel").W
	title1 := requireFind(t, tt, l10n.TRf("env.strip.running_title", "current", 1, "total", 4))
	cli1 := requireFind(t, tt, l10n.TR("env.step.cli"))
	if !almostEq(title0.X, title1.X, 0.5) || !almostEq(cli0.X, cli1.X, 1.0) {
		t.Fatalf("env strip icon/step shifted: title %.1f->%.1f cli %.1f->%.1f", title0.X, title1.X, cli0.X, cli1.X)
	}
	if !(cta0 > cta1+20) || !(ctaMid < cta0 && ctaMid > cta1) {
		t.Fatalf("env strip CTA did not morph: %.1f -> %.1f -> %.1f", cta0, ctaMid, cta1)
	}

	s.envConfigOpen = true
	b2Settle(tt)
	y0 := below.Y
	s.workspace = "relative/invalid/path"
	b2Settle(tt)
	if !almostEq(y0, below.Y, 1.0) {
		t.Fatalf("env inline config error shifted below: %.1f -> %.1f", y0, below.Y)
	}
}

func TestBatch2NodesSwitcherPairingAndLogStability(t *testing.T) {
	lat, s := 14, readyState("overview")
	s.nodes.activeID, s.nodes.switcherOpen = core.LocalNodeID, true
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: core.LocalNodeID, OS: "darwin", Platform: "darwin/arm64", HardwareSummary: "Apple M4 · 16GB RAM"}, Online: true},
		{Record: core.NodeRecord{NodeID: "node-1", DisplayName: "linux-gpu-workstation-01", OS: "linux", Platform: "linux/amd64", HardwareSummary: "RTX 4090 · 24GB", CLIVersion: core.Version}, Online: true, LatencyMS: &lat},
	}
	ttSw := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Width(420).Children(func() { s.renderNodeSwitcherPopoverBody(c, s.nodes.snapshots, s.nodes.activeID) })
	}, 460, 420)
	b2Settle(ttSw)
	rowLbl, latTxt := l10n.TR("nodes.action.switch")+" · linux-gpu-workstation-01", l10n.TRf("nodes.status.latency_short", "ms", lat)
	row0, lat0 := requireRole(t, ttSw, ui.RoleButton, rowLbl).Bounds, requireFind(t, ttSw, latTxt)

	s.nodes.checking = map[string]bool{"node-1": true}
	b2Settle(ttSw)
	if row1 := requireRole(t, ttSw, ui.RoleButton, rowLbl).Bounds; !almostEq(row0.H, row1.H, 1.0) {
		t.Fatalf("node switcher row wrapped on Check: H %.1f -> %.1f", row0.H, row1.H)
	}
	s.nodes.checking, s.nodes.activeID = nil, "node-1"
	b2Settle(ttSw)
	if lat1 := requireFind(t, ttSw, latTxt); !almostEq(lat0.X, lat1.X, 1.0) {
		t.Fatalf("node switcher selection shifted status X: %.1f -> %.1f", lat0.X, lat1.X)
	}

	sPair := readyState("overview")
	sPair.nodes.addOpen, sPair.nodes.pairingLoading = true, true
	ttPair := ui.NewTester(func(c *ui.Context) { sPair.addNodeDialog(c) }, 820, 640)
	b2Settle(ttPair)
	if ttPair.HasText(l10n.TR("nodes.pairing.expired")) {
		t.Fatal("pairing dialog flashed expired while pairingLoading=true")
	}
	requireTexts(t, ttPair, l10n.TR("common.dots.loading"))
	refreshLoadY := b2Btn(t, ttPair, "nodes.pairing.refresh").Y

	sPair.nodes.pairingLoading = false
	sPair.nodes.pairing = &remote.PairingSession{
		FormattedCode: "123 456", ExpiresAt: time.Now().Add(5 * time.Minute),
		Candidates: []remote.PairingCandidate{
			{Network: "LAN", Host: "10.0.0.5", CLICommand: "inferyardd node join 123456 --hub 10.0.0.5"},
			{Network: "DNS", Host: "very-long-studio-hub-hostname.internal.example.com", CLICommand: "inferyardd node join 123456 --hub very-long-studio-hub-hostname.internal.example.com"},
		},
	}
	b2Settle(ttPair)
	instr0 := requireFind(t, ttPair, l10n.TR("nodes.pairing.cli_instructions"))
	pick0 := requireRole(t, ttPair, ui.RolePopUpButton, l10n.TR("nodes.pairing.network_label")).Bounds
	sPair.nodes.pairCandidateIdx = 1
	b2Settle(ttPair)
	instr1 := requireFind(t, ttPair, l10n.TR("nodes.pairing.cli_instructions"))
	pick1 := requireRole(t, ttPair, ui.RolePopUpButton, l10n.TR("nodes.pairing.network_label")).Bounds
	if !almostEq(pick0.W, pick1.W, 0.5) || !almostEq(instr0.H, instr1.H, 1.0) {
		t.Fatalf("pairingNetworkPicker shifted: w %.1f->%.1f instrH %.1f->%.1f", pick0.W, pick1.W, instr0.H, instr1.H)
	}
	sPair.nodes.pairing = nil
	b2Settle(ttPair)
	if refreshExpY := b2Btn(t, ttPair, "nodes.pairing.refresh").Y; !almostEq(refreshLoadY, refreshExpY, 1.5) {
		t.Fatalf("pairing strip shifted loading->expired: %.1f -> %.1f", refreshLoadY, refreshExpY)
	}

	sLog := readyState("services")
	sLog.nodes.logOpen, sLog.nodes.logTitle = true, "Remote Service Log"
	ttLog := ui.NewTester(func(c *ui.Context) { sLog.remoteLogDialog(c) }, 960, 760)
	b2Settle(ttLog)
	dlg0 := b2Dlg(t, ttLog, "Remote Service Log")
	var lines []string
	for i := 0; i < 120; i++ {
		lines = append(lines, fmt.Sprintf("2026-12-10T00:00:%02dZ INFO shard %d", i%60, i))
	}
	sLog.nodes.logText = strings.Join(lines, "\n")
	b2Settle(ttLog)
	dlg1 := b2Dlg(t, ttLog, "Remote Service Log")
	if !almostEq(dlg0.Y, dlg1.Y, 1.5) || !almostEq(dlg0.H, dlg1.H, 1.5) {
		t.Fatalf("remoteLogDialog jumped on load: %+v -> %+v", dlg0, dlg1)
	}
}

func TestBatch2UpdateDialogAndSettingsStability(t *testing.T) {
	s := readyState("settings")
	s.updateState = core.UpdateState{State: core.UpdateIdle, CurrentVersion: "0.0.17"}
	var afterRow ui.Rect
	ttRow := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(720).Gap(12).Children(func() {
			s.updateSettingRow(c)
			afterRow = ui.Box(c).FillWidth().Height(16).LayoutBounds()
		})
	}, 780, 260)
	ttRow.Frame()
	yIdle := afterRow.Y
	rel := &core.UpdateRelease{Version: "0.0.46", ReleaseURL: "https://example.com/r", AssetURL: "https://example.com/a", ChecksumsURL: "https://example.com/c"}
	for _, st := range []core.UpdateState{
		{State: core.UpdateChecking, CurrentVersion: "0.0.17"},
		{State: core.UpdateDownloading, CurrentVersion: "0.0.17", Release: rel, DownloadedBytes: 42 << 20, TotalBytes: ptr(int64(100 << 20))},
		{State: core.UpdateReadyToApply, CurrentVersion: "0.0.17", Release: rel},
	} {
		s.updateState = st
		b2Settle(ttRow)
		if !almostEq(yIdle, afterRow.Y, 1.0) {
			t.Fatalf("updateSettingRow shifted on %q: %.1f -> %.1f", st.State, yIdle, afterRow.Y)
		}
	}

	s.updateDialogOpen = true
	s.updateState = core.UpdateState{State: core.UpdateIdle, CurrentVersion: "0.0.17", CanSelfUpdate: true}
	ttDlg := ui.NewTester(func(c *ui.Context) { s.updateDialog(c) }, 840, 640)
	b2Settle(ttDlg)
	close0, updTitle := b2Btn(t, ttDlg, "common.close").X, l10n.TR("update.title")
	for _, st := range []core.UpdateState{
		{State: core.UpdateChecking, CurrentVersion: "0.0.17", CanSelfUpdate: true},
		{State: core.UpdateAvailable, CurrentVersion: "0.0.17", Release: rel, CanSelfUpdate: true},
		{State: core.UpdateDownloading, CurrentVersion: "0.0.17", Release: rel, CanSelfUpdate: true, DownloadedBytes: 10 << 20, TotalBytes: ptr(int64(40 << 20))},
		{State: core.UpdateError, CurrentVersion: "0.0.17", Release: rel, CanSelfUpdate: true, ErrorMessage: "Network timeout"},
	} {
		s.updateState = st
		b2Settle(ttDlg)
		if closeX := b2Btn(t, ttDlg, "common.close").X; !almostEq(close0, closeX, 1.0) {
			t.Fatalf("updateDialog Close jumped on %q: %.1f -> %.1f", st.State, close0, closeX)
		}
	}
	s.updateState = core.UpdateState{State: core.UpdateReadyToApply, CurrentVersion: "0.0.17", Release: rel, CanSelfUpdate: true}
	b2Settle(ttDlg)
	hReady := b2Dlg(t, ttDlg, updTitle).H
	s.updateState = core.UpdateState{State: core.UpdateApplying, CurrentVersion: "0.0.17", Release: rel, CanSelfUpdate: true}
	b2Settle(ttDlg)
	if hApply := b2Dlg(t, ttDlg, updTitle).H; !almostEq(hReady, hApply, 2.0) {
		t.Fatalf("updateDialog footer collapsed on Applying: %.1f -> %.1f", hReady, hApply)
	}

	sSet := readyState("settings")
	sSet.settingsLoaded, sSet.languageMode, sSet.workspace = true, core.LanguageSystem, "/tmp/inferyard-ws"
	sSet.settings.Effective.WorkspaceRoot = ptr("/tmp/inferyard-ws")
	var afterLang, afterWS ui.Rect
	ttSet := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(360).Gap(12).Children(func() {
			sSet.languageSettingRow(c)
			afterLang = ui.Box(c).FillWidth().Height(12).LayoutBounds()
			sSet.workspaceStorageSection(c)
			afterWS = ui.Box(c).FillWidth().Height(12).LayoutBounds()
		})
	}, 400, 520)
	ttSet.Frame()
	ly0, wy0 := afterLang.Y, afterWS.Y
	sSet.languageMode, sSet.workspace = core.LanguageEn, "/tmp/inferyard-ws-edited"
	ttSet.Frame()
	if !almostEq(ly0, afterLang.Y, 1.0) || !almostEq(wy0, afterWS.Y, 1.0) {
		t.Fatalf("narrow settings rows wrapped: lang %.1f->%.1f ws %.1f->%.1f", ly0, afterLang.Y, wy0, afterWS.Y)
	}
}
