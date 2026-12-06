package pages

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

const (
	workspaceInference = "inference"
	workspaceBenchmark = "benchmark"
)

type navItem struct {
	id, labelKey string
	icon         func() *ui.SVG
}

var inferenceNavigation = []navItem{
	{"overview", "nav.overview", remixicon.Star},
	{"services", "nav.services", remixicon.Server},
	{"models", "nav.models", remixicon.Box},
	{"engines", "nav.engines", remixicon.Cpu},
}

var benchmarkNavigation = []navItem{
	{"benchmarks", "nav.benchmarks", remixicon.Play},
	{"reports", "nav.reports", remixicon.FileText},
}

var navigation = []navItem{
	{"overview", "nav.overview", remixicon.Star},
	{"services", "nav.services", remixicon.Server},
	{"models", "nav.models", remixicon.Box},
	{"engines", "nav.engines", remixicon.Cpu},
	{"benchmarks", "nav.benchmarks", remixicon.Play},
	{"reports", "nav.reports", remixicon.FileText},
}

func workspaceForPage(page string) string {
	switch canonicalPageID(page) {
	case "benchmarks", "reports":
		return workspaceBenchmark
	default:
		return workspaceInference
	}
}

func navigationForWorkspace(ws string) []navItem {
	if ws == workspaceBenchmark {
		return benchmarkNavigation
	}
	return inferenceNavigation
}

func (s *viewState) activeWorkspace() string {
	page := canonicalPageID(s.selected)
	if page == "settings" {
		if s.uiWorkspace == workspaceBenchmark {
			return workspaceBenchmark
		}
		return workspaceInference
	}
	return workspaceForPage(page)
}

func (s *viewState) rememberPageForWorkspace(page string) {
	resolved := canonicalPageID(page)
	if resolved == "settings" {
		return
	}
	ws := workspaceForPage(resolved)
	s.uiWorkspace = ws
	if ws == workspaceBenchmark {
		s.lastBenchmarkPage = resolved
	} else {
		s.lastInferencePage = resolved
	}
}

func (s *viewState) defaultPageForWorkspace(ws string) string {
	if ws == workspaceBenchmark {
		switch canonicalPageID(s.lastBenchmarkPage) {
		case "benchmarks", "reports":
			return canonicalPageID(s.lastBenchmarkPage)
		default:
			return "benchmarks"
		}
	}
	switch canonicalPageID(s.lastInferencePage) {
	case "overview", "services", "models", "engines":
		return canonicalPageID(s.lastInferencePage)
	default:
		return "overview"
	}
}

func (s *viewState) switchWorkspace(ws string) {
	if ws != workspaceBenchmark {
		ws = workspaceInference
	}
	target := s.defaultPageForWorkspace(ws)
	if canonicalPageID(s.selected) != "settings" && s.activeWorkspace() == ws {
		s.resetActivePage(canonicalPageID(s.selected))
		return
	}
	s.uiWorkspace = ws
	s.selectPage(target)
}

func (s *viewState) inferenceWorkspaceActive() bool {
	if len(s.activeManagedServices()) > 0 || len(s.pendingStandalonePreparations()) > 0 {
		return true
	}
	return s.activeDownloadCount() > 0
}

func (s *viewState) benchmarkWorkspaceActive() bool {
	if s.activeQueueActivity().active() || s.activeSweepID() != "" {
		return true
	}
	if cur := s.activeSpeedCurrent(); cur != nil && cur.active() {
		return true
	}
	return !s.remoteView() && s.binding
}

func (s *viewState) sidebarNavCount(id string) (text string, live bool) {
	switch id {
	case "services":
		if n := len(s.activeManagedServices()); n > 0 {
			return fmt.Sprintf("%d", n), true
		}
	case "models":
		if n := len(s.activeRegistry().Models); n > 0 {
			return fmt.Sprintf("%d", n), false
		}
	case "engines":
		if n := len(s.activeRegistry().Engines); n > 0 {
			return fmt.Sprintf("%d", n), false
		}
	case "reports":
		if n := len(s.reportSummaries()); n > 0 {
			return fmt.Sprintf("%d", n), false
		}
	}
	return "", false
}

func (s *viewState) workspaceModeSwitcher(c *ui.Context) {
	t := tokens(c)
	activeWS := s.activeWorkspace()
	inSettings := canonicalPageID(s.selected) == "settings"
	idx := 0
	if activeWS == workspaceBenchmark {
		idx = 1
	}

	modes := []struct {
		id       string
		label    string
		aria     string
		icon     func() *ui.SVG
		showDot  bool
		dotKind  stateKind
		dotPulse bool
	}{
		{
			id:      workspaceInference,
			label:   tr(c, "workspace.inference"),
			aria:    tr(c, "workspace.inference.aria"),
			icon:    remixicon.Layers,
			showDot: (activeWS != workspaceInference || inSettings) && s.inferenceWorkspaceActive(),
			dotKind: stateSuccess,
		},
		{
			id:       workspaceBenchmark,
			label:    tr(c, "workspace.benchmark"),
			aria:     tr(c, "workspace.benchmark.aria"),
			icon:     remixicon.Gauge,
			showDot:  (activeWS != workspaceBenchmark || inSettings) && s.benchmarkWorkspaceActive(),
			dotKind:  stateActive,
			dotPulse: true,
		},
	}

	trackR := t.Radius.Control + 1
	trackPad := float32(3)
	itemR := concentricRadius(trackR, trackPad)
	switched := false
	seg := ui.SegmentedBase(c.Key("workspace-mode-switcher"), &idx, len(modes))
	seg.Track.FillWidth().AlignItems(ui.Center).Gap(3).
		Padding(trackPad).Radius(trackR).
		Background(t.Color.Canvas).Border(1, t.Color.BorderDefault).
		Label(tr(c, "workspace.switcher.aria")).
		Children(func() {
			for i, mode := range modes {
				selected := !inSettings && i == idx
				fg := t.Color.FgSecondary
				if selected {
					fg = t.Color.FgPrimary
				}
				item := seg.Segment(i).Grow(1).Basis(0).MinWidth(0).Height(28).
					AlignItems(ui.Center).Justify(ui.Center).
					Padding(0, t.Density.Row).Radius(itemR).
					Label(mode.aria)
				if selected {
					activeBorder := t.Color.BorderSubtle
					if c.Preferences().HighContrast {
						activeBorder = t.Color.Accent
					}
					applyShadow(item.Background(t.Color.Surface).Border(1, activeBorder), t.Elevation.XS)
				} else {
					item.Border(1, ui.Transparent)
					if item.Pressed() {
						item.Background(t.Color.SurfacePressed)
						fg = t.Color.FgPrimary
					} else if item.Hovered() {
						item.Background(t.Color.SurfaceHover)
						fg = t.Color.FgPrimary
					}
				}
				item.Children(func() {
					ui.Row(c).AlignItems(ui.Center).Justify(ui.Center).Gap(5).Children(func() {
						iconColor := fg
						if selected {
							iconColor = t.Color.Accent
						}
						components.Icon(c, mode.icon).Size(13, 13).Shrink(0).TextColor(iconColor).Role(ui.RoleNone)
						ui.Box(c).MinWidth(boldStableWidth(c, mode.label, t.Type.Caption)).AlignItems(ui.Center).Children(func() {
							txt := ui.Text(c, mode.label).FontSize(t.Type.Caption).TextColor(fg).SingleLine()
							if selected {
								txt.Bold()
							}
						})
					})
					if mode.showDot {
						dot := ui.Box(c).Absolute().Top(4).Right(5).Size(6, 6).Radius(t.Radius.Full).Background(stateColor(c, mode.dotKind)).PassThrough()
						if mode.dotPulse && !c.Preferences().ReduceMotion {
							phase := dot.Loop("ws-dot-"+mode.id, 1400*time.Millisecond, ui.Linear)
							dot.Opacity(.5 + .5*float32((math.Sin(float64(phase)*2*math.Pi)+1)/2))
						}
					}
				})
				if item.Clicked() {
					switched = true
					s.closeSidebarPopoversExcept(nil)
					s.switchWorkspace(mode.id)
				}
			}
		})
	if !switched && seg.Track.Changed() && idx >= 0 && idx < len(modes) {
		targetWS := modes[idx].id
		if inSettings || targetWS != activeWS {
			s.closeSidebarPopoversExcept(nil)
			s.switchWorkspace(targetWS)
		}
	}
}

func (s *viewState) isStarterRecommendedEngineFamily(familyID string) bool {
	rec := s.activeStarterRecommendation()
	for _, opt := range starterOptions(rec) {
		if opt.Engine == familyID {
			return true
		}
	}
	return false
}

func (s *viewState) openServiceParamsFromSweepItem(rec core.SweepRecord, it core.SweepItem) {
	if rec.NodeID != "" && rec.NodeID != s.activeNodeID() {
		s.selectViewNode(rec.NodeID)
	}
	preset := core.ServicePreset{
		Model:       it.Request.Model,
		Engine:      it.Request.Engine,
		ContextSize: it.Request.ContextSize,
		GPULayers:   cloneIntPtrUI(it.Request.GPULayers),
		Threads:     cloneIntPtrUI(it.Request.Threads),
		ExtraArgs:   append([]string(nil), it.Request.ExtraArgs...),
	}
	if preset.ContextSize <= 0 {
		preset.ContextSize = 8192
	}
	s.navigateTo("services", "")
	s.openServiceParamsDrawerForPreset(preset)
}
