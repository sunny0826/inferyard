package pages

import (
	"encoding/json"
	"math"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

const testOverviewHardwareSnapshot = `{
	"hardware": {
		"platform": "Darwin",
		"cpu_model": "Apple M5 Pro",
		"logical_cpus": 15,
		"physical_cpus": 15,
		"architecture": "arm64",
		"apple_silicon": true,
		"memory_total_bytes": 68719476736,
		"memory_available_bytes": 46922517708,
		"disk_free_bytes": 148605870080,
		"ac_online": true,
		"gpu": {
			"status": "observed",
			"devices": [
				{
					"name": "Apple M5 Pro",
					"vendor": "apple",
					"cores": 16,
					"metal_supported": true,
					"memory_kind": "shared_host"
				}
			]
		}
	}
}`

func readyOverviewHardwareState() *viewState {
	s := readyState("overview")
	s.device.Snapshot = json.RawMessage(testOverviewHardwareSnapshot)
	s.registry = core.Registry{
		Engines: []core.EngineAsset{{
			Name:   "mlx-lm",
			Family: "mlx-lm",
			Path:   "/engines/mlx-lm",
		}},
		Models: []core.ModelAsset{{
			Name:      "Qwen3.6-35B-A3B-8bit",
			Path:      "/models/qwen",
			Format:    "mlx",
			Available: true,
		}},
	}
	return s
}

func TestOverviewHardwareStripExpandsInlineWithoutSidebarPopover(t *testing.T) {
	s := readyOverviewHardwareState()
	tt := testUI(s.view, 1280, 900)
	tt.Frame()

	if s.overviewHwExpanded || s.libraryHwExpanded {
		t.Fatalf("expected hardware details collapsed initially: overview=%v sidebar=%v", s.overviewHwExpanded, s.libraryHwExpanded)
	}
	if tt.HasText(l10n.TR("device.hardware.gpu_vram")) {
		t.Fatal("expected detailed hardware grid hidden while collapsed")
	}

	click(t, tt, l10n.TR("downloads.starter.device_details"))
	tt.Frame()

	if !s.overviewHwExpanded {
		t.Fatal("expected clicking Hardware Details on overview to expand inline card")
	}
	if s.libraryHwExpanded {
		t.Fatal("expected clicking Hardware Details on overview NOT to open bottom-left sidebar popover")
	}
	for _, want := range []string{
		l10n.TR("device.hardware.cpu"),
		l10n.TR("common.memory"),
		l10n.TR("device.hardware.disk_free"),
		l10n.TR("device.hardware.architecture"),
		l10n.TR("device.hardware.power_ac"),
		"Apple M5 Pro · 16",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected expanded inline hardware details to render %q", want)
		}
	}

	click(t, tt, l10n.TR("downloads.starter.device_details"))
	tt.Frame()
	if s.overviewHwExpanded {
		t.Fatal("expected clicking Hardware Details a second time to collapse inline card")
	}
}

func TestOverviewHardwareReadyBadgeStaysAdjacentToTitleAndOpticallyAligned(t *testing.T) {
	s := readyOverviewHardwareState()
	tt := testUI(s.view, 1280, 900)
	tt.Frame()

	readyNode, ok := tt.Access(l10n.TR("library.hw.ready"))
	if !ok {
		t.Fatal("expected ready status badge on overview hardware strip")
	}
	btnNode, ok := tt.Access(l10n.TR("downloads.starter.device_details"))
	if !ok {
		t.Fatal("expected hardware details toggle button on overview hardware strip")
	}

	// Badge must stay near the title on the left half of the card rather than
	// being pushed across empty space right next to the trailing toggle button.
	gapToBtn := btnNode.Bounds.X - (readyNode.Bounds.X + readyNode.Bounds.W)
	if gapToBtn < 80 {
		t.Fatalf("expected ready badge adjacent to title instead of pushed against trailing button: badge=%+v btn=%+v gap=%.1f",
			readyNode.Bounds, btnNode.Bounds, gapToBtn)
	}

	// Verify the badge does not overlap the trailing button at narrower desktop width either.
	narrow := testUI(s.view, 860, 760)
	narrow.Frame()
	nReady, ok := narrow.Access(l10n.TR("library.hw.ready"))
	if !ok {
		t.Fatal("expected ready badge visible at 860px width")
	}
	nBtn, ok := narrow.Access(l10n.TR("downloads.starter.device_details"))
	if !ok {
		t.Fatal("expected hardware details button visible at 860px width")
	}
	if nReady.Bounds.X+nReady.Bounds.W > nBtn.Bounds.X {
		t.Fatalf("ready badge overlaps hardware details button at 860px width: badge=%+v btn=%+v", nReady.Bounds, nBtn.Bounds)
	}
	// Toggle button width must remain stable between collapsed and expanded states.
	collapsedW := btnNode.Bounds.W
	click(t, tt, l10n.TR("downloads.starter.device_details"))
	tt.Frame()
	expandedBtn, ok := tt.Access(l10n.TR("downloads.starter.device_details"))
	if !ok {
		t.Fatal("expected hardware details button visible after expand")
	}
	if math.Abs(float64(expandedBtn.Bounds.W-collapsedW)) > 1.0 {
		t.Fatalf("hardware details button width shifted on toggle: collapsed=%.1f expanded=%.1f", collapsedW, expandedBtn.Bounds.W)
	}
}

func TestOverviewHardwareDetailsSupportsRemoteNodeAndResetsOnSwitch(t *testing.T) {
	s := remoteFormTestState("overview", true)
	s.nodes.snapshots[0].DeviceSnapshot = core.DeviceResponse{
		Snapshot: json.RawMessage(testOverviewHardwareSnapshot),
	}
	tt := testUI(s.view, 1280, 900)
	tt.Frame()

	if _, ok := tt.Access(l10n.TR("nodes.action.config")); !ok {
		t.Fatal("expected remote node config action visible on overview hardware strip")
	}
	click(t, tt, l10n.TR("downloads.starter.device_details"))
	tt.Frame()
	if !s.overviewHwExpanded {
		t.Fatal("expected remote overview hardware card to expand inline")
	}
	if !tt.HasText(l10n.TR("device.hardware.architecture")) {
		t.Fatal("expected remote hardware architecture visible in expanded grid")
	}

	s.resetTargetTransientSelections()
	if s.overviewHwExpanded {
		t.Fatal("expected switching target node to collapse inline overview hardware details")
	}
}

func TestOpenOverviewHardwareDetailsPrefersInlineAndFallsBackWhenServiceActive(t *testing.T) {
	s := readyOverviewHardwareState()
	s.openOverviewHardwareDetails()
	if !s.overviewHwExpanded || s.libraryHwExpanded {
		t.Fatalf("expected inline expansion when idle: overview=%v sidebar=%v", s.overviewHwExpanded, s.libraryHwExpanded)
	}

	s.overviewHwExpanded = false
	s.managedServices = []core.EngineState{{ServiceID: "svc-1", State: "running"}}
	s.openOverviewHardwareDetails()
	if s.overviewHwExpanded || !s.libraryHwExpanded {
		t.Fatalf("expected fallback to sidebar popover when live service replaces hardware strip: overview=%v sidebar=%v",
			s.overviewHwExpanded, s.libraryHwExpanded)
	}
}
