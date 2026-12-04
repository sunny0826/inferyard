package pages

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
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

func TestDotProgressRingLiveBadgeAndMultiStageIntegrations(t *testing.T) {
	s := testState()
	s.updateDialogOpen = false
	s.updateState = core.UpdateState{
		State:          core.UpdateChecking,
		CurrentVersion: "0.0.34",
	}
	r := &speedTask{id: "spd-1", stage: speedMeasuring, completed: 1}
	resTask := core.RunTask{TaskId: "run-wait", State: "running"}
	toastData := toastRenderData{ID: "prog-1", Kind: toastKindProgress, Phase: 0}

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			dotProgressRing(c, "ring-indet", -1, 16, tokens(c).Color.Active.Solid, "Indeterminate")
			dotProgressRing(c, "ring-det", 0.45, 16, tokens(c).Color.Active.Solid, "Determinate")
			inlineBadge(c, "Running", stateActive, badgeOptions{Size: sizeSM, Style: badgeDot, Live: true})
			inlineBadge(c, "Done", stateSuccess, badgeOptions{Size: sizeSM, Style: badgeDot})
			speedSampleSlots(c, r)
			s.resourceViewForTask(c, resTask, nil)
			studioToastIcon(c, ui.Box(c).Size(24, 24), toastData, false, false)
			s.updateDialog(c)
		})
	}, 720, 640)
	tt.Frame()

	if _, ok := tt.AccessByRole(ui.RoleProgress, "Indeterminate"); !ok {
		t.Fatal("expected indeterminate dotProgressRing to expose RoleProgress")
	}
	if _, ok := tt.AccessByRole(ui.RoleProgress, "Determinate"); !ok {
		t.Fatal("expected determinate dotProgressRing to expose RoleProgress")
	}

	// Open update dialog and drive multi-stage morphs plus speed, resource, and toast transitions.
	s.updateDialogOpen = true
	tt.Frame()
	tt.Advance(120 * time.Millisecond)

	total := int64(1000)
	s.updateState = core.UpdateState{
		State:           core.UpdateDownloading,
		CurrentVersion:  "0.0.34",
		DownloadedBytes: 400,
		TotalBytes:      &total,
	}
	r.completed = 2
	toastData = toastRenderData{ID: "prog-1", Kind: toastKindDanger, Phase: 1, FromProgress: true}
	tt.Frame()
	tt.Advance(120 * time.Millisecond)

	s.updateState.State = core.UpdateVerifying
	tt.Frame()
	tt.Advance(120 * time.Millisecond)

	s.updateState.State = core.UpdateReadyToApply
	tt.Frame()
	tt.Advance(120 * time.Millisecond)

	s.updateState.State = core.UpdateError
	s.updateState.ErrorMessage = "checksum mismatch"
	resTask.State = "completed"
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
}
