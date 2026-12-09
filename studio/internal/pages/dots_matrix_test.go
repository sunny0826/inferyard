package pages

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/l10n"
)

func TestDotMatrixSizingAccessibilityMorphAndShapes(t *testing.T) {
	var circleBounds, barBounds ui.Rect
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ui.Row(c).Gap(8).Children(func() {
			circleBounds = dotMatrix(c, dotMatrixOptions{Key: "loader-orbit", Pattern: dots.PatternOrbit, Lattice: dots.LatticeCircle, Size: 24, Grid: 7, Label: "Loading test"}).LayoutBounds()
			barBounds = dotMatrix(c, dotMatrixOptions{Key: "loader-bar", Pattern: dots.PatternProgress, Lattice: dots.LatticeBar, Size: 16, Grid: 5, Value: 0.65, Decorative: true}).LayoutBounds()
		})
	}, 400, 120, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	if circleBounds.W < 23 || circleBounds.W > 25 || circleBounds.H < 23 || circleBounds.H > 25 {
		t.Fatalf("unexpected circle dotMatrix bounds: %+v", circleBounds)
	}
	if barBounds.W <= barBounds.H*2 || barBounds.H < 15 || barBounds.H > 17 {
		t.Fatalf("unexpected bar dotMatrix bounds: %+v", barBounds)
	}
	requireRole(t, tt, ui.RoleProgress, "Loading test")

	pattern, color, dark := dots.PatternSpinner, ui.Hex("#2563eb"), false
	var statusBounds ui.Rect
	ttM := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(studioThemeFor(c, dark))
		chart := tokens(c).Color.Chart
		ui.Column(c).Gap(8).Children(func() {
			statusBounds = dotMatrix(c, dotMatrixOptions{Key: "morph-status", Pattern: pattern, Lattice: dots.LatticeCircle, Size: 20, Grid: 7, Color: color, Morph: dots.MorphFly, Label: "Status indicator"}).LayoutBounds()
			ui.Row(c).Gap(4).Children(func() {
				for _, shape := range dots.AllDotShapes {
					dotMatrix(c, dotMatrixOptions{Pattern: dots.PatternSpectrum, Lattice: dots.LatticeHex, Size: 18, Dot: shape, Palette: chart[:4], Decorative: true})
				}
			})
		})
	}, 480, 160)
	ttM.Frame()
	if statusBounds.W < 19 || statusBounds.W > 21 {
		t.Fatalf("unexpected morph dotMatrix bounds: %+v", statusBounds)
	}
	ttM.Advance(100 * time.Millisecond)
	dark = true
	pattern, color = dots.PatternCheck, ui.Hex("#16a34a")
	ttM.Frame()
	ttM.Advance(1150 * time.Millisecond)
	pattern, color = dots.PatternCross, ui.Hex("#dc2626")
	ttM.Frame()
	requireRole(t, ttM, ui.RoleStatus, "Status indicator")
	ttM.Advance(time.Second)
}

func TestUsageConnectivityStatusAndDotProgressRing(t *testing.T) {
	s := testState()
	s.serviceUsage = serviceUsageDrawerState{open: true, baseURL: "http://127.0.0.1:8080/v1", testing: true, testSeq: 1}
	tt := ui.NewTester(func(c *ui.Context) { s.usageConnectivitySection(c) }, 520, 220)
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

	s2 := testState()
	s2.updateState = core.UpdateState{State: core.UpdateDownloading, CurrentVersion: "0.0.34", TotalBytes: ptr(int64(1000))}
	var zeroPat, indetPat, verifyPat, errPat dots.PatternName
	var zeroVal float64
	tt2 := ui.NewTester(func(c *ui.Context) {
		zeroPat, zeroVal, _, _ = updateDotSpec(c, s2.updateState)
		indetPat, _, _, _ = updateDotSpec(c, core.UpdateState{State: core.UpdateDownloading})
		verifyPat, _, _, _ = updateDotSpec(c, core.UpdateState{State: core.UpdateVerifying})
		errPat, _, _, _ = updateDotSpec(c, core.UpdateState{State: core.UpdateError})
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			dotProgressRing(c, "ring-indet", -1, 16, tokens(c).Color.Active.Solid, "Indeterminate")
			dotProgressRing(c, "ring-zero", 0, 16, tokens(c).Color.Active.Solid, "ZeroProgress")
			dotProgressRing(c, "ring-det", 0.45, 16, tokens(c).Color.Active.Solid, "Determinate")
			s2.updateDialog(c)
		})
	}, 720, 640)
	tt2.Frame()
	if zeroPat != dots.PatternProgressRing || zeroVal != 0 || indetPat != dots.PatternOrbit || verifyPat != dots.PatternScan || errPat != dots.PatternCross {
		t.Fatalf("unexpected updateDotSpec: zero=(%q,%v) indet=%q verify=%q err=%q", zeroPat, zeroVal, indetPat, verifyPat, errPat)
	}
	for _, name := range []string{"Indeterminate", "ZeroProgress", "Determinate"} {
		requireRole(t, tt2, ui.RoleProgress, name)
	}
	s2.updateDialogOpen = true
	for _, st := range []string{core.UpdateDownloading, core.UpdateVerifying, core.UpdateReadyToApply, core.UpdateError} {
		s2.updateState.State = st
		if st == core.UpdateError {
			s2.updateState.ErrorMessage = "checksum mismatch"
		}
		tt2.Frame()
	}
	tt2.Advance(2 * time.Second)
}

func TestProgressToastFailureMorphAndAnimationStopGuards(t *testing.T) {
	s := testState()
	const toastID = "start-managed-engine"
	s.engineStartToastID = toastID
	s.enqueueProgressToast(toastID, l10n.TR("engine.toast.starting"))
	s.pendingToasts = nil
	s.ingestCoreEvent(core.Event{Type: "engine.state", Data: json.RawMessage(`{"engine":{"state":"failed","origin":"managed"}}`)})
	if s.engineStartToastID != "" || len(s.pendingToasts) != 1 {
		t.Fatalf("unexpected engineStartToastID=%q toasts=%+v", s.engineStartToastID, s.pendingToasts)
	}
	if spec := s.pendingToasts[0]; spec.ID != toastID || spec.Kind != toastKindDanger || !spec.FromProgress || spec.Title != l10n.TR("engine.toast.start_failed") {
		t.Fatalf("unexpected failure progress toast spec: %+v", spec)
	}

	toastData := toastRenderData{ID: toastID, Kind: toastKindProgress, Phase: 0}
	ttToast := ui.NewTester(func(c *ui.Context) { studioToastIcon(c, ui.Box(c).Size(24, 24), toastData, false, false) }, 120, 80)
	ttToast.Frame()
	if !ttToast.FramePending() {
		t.Fatal("expected progress toast Orbit to request animation frames")
	}
	toastData = toastRenderData{ID: toastID, Kind: toastKindDanger, Phase: 1, FromProgress: true}
	ttToast.Frame()
	ttToast.Advance(2 * time.Second)
	ttToast.Frame()
	if ttToast.FramePending() {
		t.Fatal("expected terminal Cross morph to stop requesting frames")
	}

	t.Run("interrupted sweep stops live badge", func(t *testing.T) {
		rec := core.SweepRecord{ID: "sw-1", State: core.SweepStateInterrupted}
		item := core.SweepItem{SweepPlanItem: core.SweepPlanItem{Index: 0, Status: core.SweepItemRunning}}
		tt := ui.NewTester(func(c *ui.Context) { renderSweepRowStatusCell(c, rec, item, 120, false) }, 240, 80)
		tt.Frame()
		if tt.FramePending() {
			t.Fatal("interrupted sweep should stay static")
		}
		rec.State = core.SweepStateRunning
		tt.Frame()
		if !tt.FramePending() {
			t.Fatal("running sweep should animate")
		}
	})

	t.Run("cancelled run cases table stops live badge", func(t *testing.T) {
		st, running := testState(), false
		prog := &core.RunProgress{Done: 1, Cases: []core.CaseProgress{{CaseId: "c1", State: "running"}}}
		tt := ui.NewTester(func(c *ui.Context) { st.detailCasesTable(c, prog, running) }, 720, 200)
		tt.Frame()
		if tt.FramePending() {
			t.Fatal("non-running cases table should stay static")
		}
		running = true
		tt.Frame()
		if !tt.FramePending() {
			t.Fatal("running cases table should animate")
		}
	})

	t.Run("cancelled context speed stops pipeline rail animation", func(t *testing.T) {
		st := testState()
		st.speed = &speedWorkspace{current: &speedTask{id: "spd-cancel", model: "Qwen3", engine: "llama.cpp", context: 65536, stage: speedCancelled, completed: 2}}
		tt := ui.NewTester(func(c *ui.Context) { st.speedTaskView(c) }, 900, 500)
		tt.Frame()
		tt.Advance(2 * time.Second)
		tt.Frame()
		if tt.FramePending() {
			t.Fatal("cancelled speed view should stop requesting frames")
		}
	})

	t.Run("offline remote node stops download and queue animation", func(t *testing.T) {
		st := testState()
		node := core.NodeSnapshot{
			Record:    core.NodeRecord{NodeID: "node-1", DisplayName: "Remote"},
			Jobs:      []core.RemoteNodeJob{{Task: core.RunTask{TaskId: "job-1", State: "running"}}},
			Downloads: []core.RemoteDownloadTask{{TaskID: "dl-1", Title: "Model.gguf", State: "downloading", TotalBytes: 1000}},
		}
		st.nodes.snapshots, st.nodes.activeID = []core.NodeSnapshot{node}, "node-1"
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).FillWidth().Gap(8).Children(func() { st.renderRemoteDownloadsCard(c, node, node.Downloads); st.sidebarQueueRow(c) })
		}, 720, 320)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if tt.FramePending() {
			t.Fatal("offline remote node views should stop requesting frames")
		}
	})

	t.Run("resource waiting stops animation on done terminal state", func(t *testing.T) {
		st := testState()
		task := core.RunTask{TaskId: "run-res", State: "running"}
		tt := ui.NewTester(func(c *ui.Context) { st.resourceViewForTask(c, task, nil) }, 640, 300)
		tt.Frame()
		if !tt.FramePending() {
			t.Fatal("running task awaiting samples should animate")
		}
		task.State = "done"
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if tt.FramePending() {
			t.Fatal("done task with no samples should stop requesting frames")
		}
	})
}

func chartSample(seq int64, metric, source string, seconds int, value *float64) core.ResourceSample {
	unit := "bytes"
	if metric == "service_cpu_percent" {
		unit = "%"
	} else if metric == "temperature" {
		unit = "celsius"
	}
	sample := core.ResourceSample{
		Source: core.ResourceSource{Metric: metric, Name: source, Unit: unit, ClockID: "clock", Collector: "fixture"},
		Utc:    time.Date(2026, 10, 14, 1, 0, seconds, 0, time.UTC).Format(time.RFC3339Nano),
		Seq:    seq, ReadStartedNs: int64(seconds+1) * 1e9, ReadFinishedNs: int64(seconds+1)*1e9 + 1e6, Value: value,
	}
	if value == nil {
		sample.MissingReason = ptr("sensor_unavailable")
	}
	return sample
}

func TestResourceLineDataAndWindowsWDDMGaps(t *testing.T) {
	var samples []core.ResourceSample
	for i, seconds := range []int{0, 1, 9} {
		for j, item := range []struct {
			metric, source string
			value          float64
		}{
			{"system_mem_available", "fixture:available", float64(1+i/2) * 1073741824},
			{"service_rss", "fixture:rss", 536870912},
			{"service_cpu_percent", "fixture:cpu", float64(120 + i*10)},
			{"temperature", "AppleSMC:Tg0C", float64(40 + i*5)},
			{"temperature", "AppleSMC:Tp0C", float64(60 + i*5)},
		} {
			val := ptr(item.value)
			if i == 1 {
				val = nil
			}
			samples = append(samples, chartSample(int64(i*5+j+1), item.metric, item.source, seconds, val))
		}
	}
	groups := resourceSeriesData(samples)
	if len(groups) != 5 {
		t.Fatal("sensor sources merged", groups)
	}
	for _, group := range groups {
		data := resourceLineData(group, ui.Hex("#123456"))
		values := data.Series[0].Values
		if len(values) != 3 || !math.IsNaN(values[1]) || data.Labels[2] != "00:09" {
			t.Fatal("lost source gap or elapsed time", data)
		}
		if group.source.Metric == "system_mem_available" && (values[0] != 1 || values[2] != 2) {
			t.Fatal("memory units", values)
		}
		if group.source.Name == "AppleSMC:Tp0C" && values[2] != 70 {
			t.Fatal("mixed temperature sources", values)
		}
	}
	if finite(nil) || finite(ptr(math.NaN())) || finite(ptr(math.Inf(1))) {
		t.Fatal("missing / non-finite point accepted")
	}

	wddm0 := chartSample(1, "service_gpu_memory", "nvidia-smi:query-compute-apps:used_memory", 0, ptr(0.0))
	wddm1 := chartSample(2, "service_gpu_memory", "nvidia-smi:query-compute-apps:used_memory", 1, nil)
	wddm1.MissingReason = ptr("per_process_memory_unavailable")
	rss := chartSample(3, "service_rss", "psutil:Process.memory_info:rss", 1, ptr(float64(2<<30)))
	avail := chartSample(4, "system_mem_available", "psutil:virtual_memory:available", 1, ptr(float64(8<<30)))
	series, selected := (&viewState{}).cachedResourceSeries("win-task", []core.ResourceSample{wddm0, wddm1, rss, avail})
	if hasResourceMetric(series, "service_gpu_memory") || hasResourceMetric(series, "service_cpu_percent") || hasResourceMetric(series, "temperature") || !hasResourceMetric(series, "service_rss") || !hasResourceMetric(series, "system_mem_available") || len(selected) != 2 {
		t.Fatalf("unexpected Windows filtered series=%+v selected=%+v", series, selected)
	}

	pending := core.CaseProgress{CaseId: "c1", State: "pending"}
	if caseQuality(pending) != "—" || optionalText(pending.Category) != "—" || formatDurationMs(nil) != "—" {
		t.Fatal("pending/nil placeholders did not render em-dash")
	}
	if got := deviceLabel("windows_wmi_32bit_cap"); got == "windows_wmi_32bit_cap" || got == "" {
		t.Fatalf("windows_wmi_32bit_cap not localized: %q", got)
	}
	for _, code := range []string{"permission_denied", "smc_read_unavailable", "invalid_memory_value", "invalid_sensor_value", "overlapping_counter_reads"} {
		if got := formatResourceMissingReason(nil, ptr(code)); got == code || got == "" {
			t.Fatalf("missing reason %q was not localized: %q", code, got)
		}
	}
	noSMI := emptyGPUReasonLabel(nil, deviceObject{"reason": "nvidia_smi_not_found", "vendor_reasons": map[string]any{"amd": "no_amd_devices"}})
	drvFail := emptyGPUReasonLabel(nil, deviceObject{"reason": "nvidia_driver_query_failed"})
	amdTimeout := emptyGPUReasonLabel(nil, deviceObject{"reason": "nvidia_smi_not_found", "vendor_reasons": map[string]any{"amd": "probe_timeout"}})
	if noSMI == "" || drvFail == "" || amdTimeout == "" || noSMI == drvFail || noSMI == amdTimeout {
		t.Fatalf("emptyGPUReasonLabel collapsed distinct GPU reasons: %q / %q / %q", noSMI, drvFail, amdTimeout)
	}
}
