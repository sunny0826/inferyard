package pages

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/l10n"
)

func TestDotMatrixSizingAccessibilityAndReduceMotion(t *testing.T) {
	var circleBounds, barBounds ui.Rect
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ui.Row(c).Gap(8).Children(func() {
			circle := dotMatrix(c, dotMatrixOptions{
				Key:     "loader-orbit",
				Pattern: dots.PatternOrbit,
				Lattice: dots.LatticeCircle,
				Size:    24,
				Grid:    7,
				Label:   "Loading test",
			})
			circleBounds = circle.LayoutBounds()
			bar := dotMatrix(c, dotMatrixOptions{
				Key:        "loader-bar",
				Pattern:    dots.PatternProgress,
				Lattice:    dots.LatticeBar,
				Size:       16,
				Grid:       5,
				Value:      0.65,
				Decorative: true,
			})
			barBounds = bar.LayoutBounds()
		})
	}, 400, 120, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	if circleBounds.W < 23 || circleBounds.W > 25 || circleBounds.H < 23 || circleBounds.H > 25 {
		t.Fatalf("unexpected circle dotMatrix bounds: %+v", circleBounds)
	}
	if barBounds.W <= barBounds.H*2 || barBounds.H < 15 || barBounds.H > 17 {
		t.Fatalf("unexpected bar dotMatrix bounds: %+v", barBounds)
	}
	if _, ok := tt.AccessByRole(ui.RoleProgress, "Loading test"); !ok {
		t.Fatal("expected labeled dotMatrix loader to expose RoleProgress")
	}
}

func TestDotMatrixStateMorphAndAllShapesRenderCleanly(t *testing.T) {
	pattern := dots.PatternSpinner
	color := ui.Hex("#2563eb")
	var statusBounds ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		chart := tokens(c).Color.Chart
		ui.Column(c).Gap(8).Children(func() {
			st := dotMatrix(c, dotMatrixOptions{
				Key:     "morph-status",
				Pattern: pattern,
				Lattice: dots.LatticeCircle,
				Size:    20,
				Grid:    7,
				Color:   color,
				Morph:   dots.MorphFly,
				Label:   "Status indicator",
			})
			statusBounds = st.LayoutBounds()
			ui.Row(c).Gap(4).Children(func() {
				for _, shape := range dots.AllDotShapes {
					dotMatrix(c, dotMatrixOptions{
						Pattern:    dots.PatternSpectrum,
						Lattice:    dots.LatticeHex,
						Size:       18,
						Dot:        shape,
						Palette:    chart[:4],
						Decorative: true,
					})
				}
			})
		})
	}, 480, 160)
	tt.Frame()

	if statusBounds.W < 19 || statusBounds.W > 21 {
		t.Fatalf("unexpected initial morph dotMatrix bounds: %+v", statusBounds)
	}
	tt.Advance(100 * time.Millisecond)

	// Switch spinner -> check (triggers fly morph + color transition + success outcome).
	pattern = dots.PatternCheck
	color = ui.Hex("#16a34a")
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Advance(900 * time.Millisecond)

	// Switch check -> cross (triggers failure outcome).
	pattern = dots.PatternCross
	color = ui.Hex("#dc2626")
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleStatus, "Status indicator"); !ok {
		t.Fatal("expected outcome dotMatrix (cross) to expose RoleStatus")
	}
	tt.Advance(1000 * time.Millisecond)
}

func TestUsageConnectivitySectionExposesStatusLiveRegion(t *testing.T) {
	s := testState()
	s.serviceUsage = serviceUsageDrawerState{
		open:    true,
		baseURL: "http://127.0.0.1:8080/v1",
		testing: true,
		testSeq: 1,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		s.usageConnectivitySection(c)
	}, 520, 220)
	tt.Frame()

	s.serviceUsage.testing = false
	s.serviceUsage.testResult = &core.ServiceTestResult{OK: true, StatusCode: 200, LatencyMs: 42, Reply: "pong"}
	tt.Frame()

	foundStatus := false
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleStatus && acc.Name != "" {
			foundStatus = true
			break
		}
	}
	if !foundStatus {
		t.Fatal("expected connectivity probe result to expose RoleStatus live region")
	}
}

func TestDotProgressRingZeroAndUpdateDialogSpec(t *testing.T) {
	total := int64(1000)
	s := testState()
	s.updateDialogOpen = false
	s.updateState = core.UpdateState{
		State:           core.UpdateDownloading,
		CurrentVersion:  "0.0.34",
		DownloadedBytes: 0,
		TotalBytes:      &total,
	}

	var zeroPat, indetPat, verifyPat, errPat dots.PatternName
	var zeroVal float64
	tt := ui.NewTester(func(c *ui.Context) {
		zeroPat, zeroVal, _, _ = updateDotSpec(c, s.updateState)
		indetPat, _, _, _ = updateDotSpec(c, core.UpdateState{State: core.UpdateDownloading})
		verifyPat, _, _, _ = updateDotSpec(c, core.UpdateState{State: core.UpdateVerifying})
		errPat, _, _, _ = updateDotSpec(c, core.UpdateState{State: core.UpdateError})
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			dotProgressRing(c, "ring-indet", -1, 16, tokens(c).Color.Active.Solid, "Indeterminate")
			dotProgressRing(c, "ring-zero", 0, 16, tokens(c).Color.Active.Solid, "ZeroProgress")
			dotProgressRing(c, "ring-det", 0.45, 16, tokens(c).Color.Active.Solid, "Determinate")
			s.updateDialog(c)
		})
	}, 720, 640)
	tt.Frame()

	if zeroPat != dots.PatternProgressRing || zeroVal != 0 {
		t.Fatalf("expected known-total 0%% download to use PatternProgressRing(0), got pat=%q val=%v", zeroPat, zeroVal)
	}
	if indetPat != dots.PatternOrbit {
		t.Fatalf("expected unknown-total download to fall back to PatternOrbit, got %q", indetPat)
	}
	if verifyPat != dots.PatternScan || errPat != dots.PatternCross {
		t.Fatalf("unexpected verify/error patterns: verify=%q err=%q", verifyPat, errPat)
	}
	for _, name := range []string{"Indeterminate", "ZeroProgress", "Determinate"} {
		if _, ok := tt.AccessByRole(ui.RoleProgress, name); !ok {
			t.Fatalf("expected dotProgressRing %q to expose RoleProgress", name)
		}
	}

	s.updateDialogOpen = true
	tt.Frame()
	s.updateState.State = core.UpdateVerifying
	tt.Frame()
	s.updateState.State = core.UpdateReadyToApply
	tt.Frame()
	s.updateState.State = core.UpdateError
	s.updateState.ErrorMessage = "checksum mismatch"
	tt.Frame()
	tt.Advance(2 * time.Second)
}

func TestProgressToastFailureMorphWiring(t *testing.T) {
	s := testState()
	const toastID = "start-managed-engine"
	s.engineStartToastID = toastID
	s.enqueueProgressToast(toastID, l10n.TR("engine.toast.starting"))
	s.pendingToasts = nil

	s.ingestCoreEvent(core.Event{
		Type: "engine.state",
		Data: json.RawMessage(`{"engine":{"state":"failed","origin":"managed"}}`),
	})

	if s.engineStartToastID != "" {
		t.Fatalf("expected engineStartToastID to clear after failure, got %q", s.engineStartToastID)
	}
	if len(s.pendingToasts) != 1 {
		t.Fatalf("expected 1 failure toast spec, got %d", len(s.pendingToasts))
	}
	spec := s.pendingToasts[0]
	if spec.ID != toastID || spec.Kind != toastKindDanger || !spec.FromProgress || spec.Title != l10n.TR("engine.toast.start_failed") {
		t.Fatalf("unexpected failure progress toast spec: %+v", spec)
	}

	toastData := toastRenderData{ID: toastID, Kind: toastKindProgress, Phase: 0}
	tt := ui.NewTester(func(c *ui.Context) {
		studioToastIcon(c, ui.Box(c).Size(24, 24), toastData, false, false)
	}, 120, 80)
	tt.Frame()
	if !tt.FramePending() {
		t.Fatal("expected progress toast Orbit to request animation frames")
	}

	toastData = toastRenderData{ID: toastID, Kind: toastKindDanger, Phase: 1, FromProgress: true}
	tt.Frame()
	tt.Advance(2 * time.Second)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected terminal Cross morph to stop requesting frames after completion")
	}
}

func TestStoppedAndOfflineViewsStopRequestingAnimationFrames(t *testing.T) {
	t.Run("interrupted sweep stops live badge", func(t *testing.T) {
		rec := core.SweepRecord{ID: "sw-1", State: core.SweepStateInterrupted}
		item := core.SweepItem{Index: 0, Status: core.SweepItemRunning}
		tt := ui.NewTester(func(c *ui.Context) {
			renderSweepRowStatusCell(c, rec, item, 120, false)
		}, 240, 80)
		tt.Frame()
		if tt.FramePending() {
			t.Fatal("expected interrupted sweep with running item snapshot to stay static")
		}
		rec.State = core.SweepStateRunning
		tt.Frame()
		if !tt.FramePending() {
			t.Fatal("expected active running sweep item to animate")
		}
	})

	t.Run("cancelled run cases table stops live badge", func(t *testing.T) {
		s := testState()
		running := false
		prog := &core.RunProgress{
			Done:  1,
			Cases: []core.CaseProgress{{CaseId: "c1", State: "running"}},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			s.detailCasesTable(c, prog, running)
		}, 720, 200)
		tt.Frame()
		if tt.FramePending() {
			t.Fatal("expected non-running task cases table to stay static")
		}
		running = true
		tt.Frame()
		if !tt.FramePending() {
			t.Fatal("expected running task cases table to animate active case")
		}
	})

	t.Run("cancelled context speed stops pipeline rail animation", func(t *testing.T) {
		s := testState()
		s.speed = &speedWorkspace{
			current: &speedTask{
				id:        "spd-cancel",
				model:     "Qwen3",
				engine:    "llama.cpp",
				context:   65536,
				stage:     speedCancelled,
				completed: 2,
			},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			s.speedTaskView(c)
		}, 900, 500)
		tt.Frame()
		tt.Advance(2 * time.Second)
		tt.Frame()
		if tt.FramePending() {
			t.Fatal("expected cancelled speed task view to stop requesting frames")
		}
	})

	t.Run("offline remote node stops download and queue animation", func(t *testing.T) {
		s := testState()
		node := core.NodeSnapshot{
			Record: core.NodeRecord{NodeID: "node-1", DisplayName: "Remote"},
			Online: false,
			Jobs: []core.RemoteNodeJob{
				{Task: core.RunTask{TaskId: "job-1", State: "running"}},
			},
			Downloads: []core.RemoteDownloadTask{
				{TaskID: "dl-1", Title: "Model.gguf", State: "downloading", DownloadedBytes: 0, TotalBytes: 1000},
			},
		}
		s.nodes.snapshots = []core.NodeSnapshot{node}
		s.nodes.activeID = "node-1"
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				s.renderRemoteDownloadsCard(c, node, node.Downloads)
				s.sidebarRemoteQueueRow(c)
			})
		}, 720, 320)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if tt.FramePending() {
			t.Fatal("expected offline remote node views to stop requesting frames")
		}
	})

	t.Run("resource waiting stops animation on done terminal state", func(t *testing.T) {
		s := testState()
		task := core.RunTask{TaskId: "run-res", State: "running"}
		tt := ui.NewTester(func(c *ui.Context) {
			s.resourceViewForTask(c, task, nil)
		}, 640, 300)
		tt.Frame()
		if !tt.FramePending() {
			t.Fatal("expected running task awaiting samples to animate Heartbeat")
		}
		task.State = "done"
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if tt.FramePending() {
			t.Fatal("expected done task with no samples to stop requesting frames")
		}
	})
}
