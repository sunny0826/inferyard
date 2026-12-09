package pages

import (
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	remixicon "inferyard/studio/internal/icons/kubai"
)

type workspaceModeOption struct {
	id, label, aria string
	icon            func() *ui.SVG
	showDot         bool
	dotKind         stateKind
	dotPulse        bool
}

type workspaceModeItemStyle struct {
	minH, itemR float32
	inSettings  bool
}

func (s *viewState) workspaceModeOptions(c *ui.Context, activeWS string, inSettings bool) []workspaceModeOption {
	return []workspaceModeOption{
		{
			id: workspaceInference, label: tr(c, "workspace.inference"), aria: tr(c, "workspace.inference.aria"),
			icon: remixicon.Layers, showDot: (activeWS != workspaceInference || inSettings) && s.inferenceWorkspaceActive(),
			dotKind: stateSuccess, dotPulse: false,
		},
		{
			id: workspaceBenchmark, label: tr(c, "workspace.benchmark"), aria: tr(c, "workspace.benchmark.aria"),
			icon: remixicon.Gauge, showDot: (activeWS != workspaceBenchmark || inSettings) && s.benchmarkWorkspaceActive(),
			dotKind: stateActive, dotPulse: true,
		},
	}
}

func styleWorkspaceModeItem(c *ui.Context, item ui.Element, selected bool) ui.Color {
	t := tokens(c)
	fg := pick(selected, t.Color.FgPrimary, t.Color.FgSecondary)
	if selected {
		activeBorder := pick(c.Preferences().HighContrast, t.Color.Accent, t.Color.BorderSubtle)
		applyShadow(item.Background(t.Color.Surface).Border(1, activeBorder), t.Elevation.XS)
		return fg
	}
	item.Border(1, ui.Transparent)
	if item.Pressed() {
		item.Background(t.Color.SurfacePressed)
		return t.Color.FgPrimary
	}
	if item.Hovered() {
		item.Background(t.Color.SurfaceHover)
		return t.Color.FgPrimary
	}
	return fg
}

func renderWorkspaceModeDot(c *ui.Context, mode workspaceModeOption) {
	t := tokens(c)
	dot := ui.Box(c).Size(6, 6).Shrink(0).Radius(t.Radius.Full)
	if !mode.showDot {
		return
	}
	dot.Background(stateColor(c, mode.dotKind))
	if mode.dotPulse && motionAnimated(c) {
		phase := dot.Loop("ws-dot-"+mode.id, motionDuration(c, statusDotPulseDuration), ui.Linear)
		dot.Opacity(.5 + .5*float32((math.Sin(float64(phase)*2*math.Pi)+1)/2))
	}
}

func (s *viewState) renderWorkspaceModeItem(c *ui.Context, chosenWS *string, mode workspaceModeOption, style workspaceModeItemStyle) bool {
	t := tokens(c)
	selected := !style.inSettings && *chosenWS == mode.id
	item := ui.RadioBase(c, chosenWS, mode.id).Grow(1).Basis(0).MinWidth(0).MinHeight(style.minH).
		AlignItems(ui.Center).Justify(ui.Center).Padding(2, t.Density.Tight).Radius(style.itemR).Label(mode.aria)
	fg := styleWorkspaceModeItem(c, item, selected)
	itemW := item.LayoutBounds().W
	iconOnly := itemW > 0 && itemW < 72
	reserveDotSlot := mode.showDot || itemW == 0 || itemW >= 96
	var txt ui.Element
	item.Children(func() {
		hCenter(c, 3, func() {
			components.Icon(c, mode.icon).Size(13, 13).Shrink(0).TextColor(pick(selected, t.Color.Accent, fg)).Role(ui.RoleNone)
			if !iconOnly {
				ui.Box(c).Basis(boldStableWidth(c, mode.label, t.Type.Caption)).Shrink(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
					txt = ui.Text(c, mode.label).FontSize(t.Type.Caption).TextColor(fg).MinWidth(0).SingleLine()
					if selected {
						txt.Bold()
					}
				})
			}
			if reserveDotSlot {
				renderWorkspaceModeDot(c, mode)
			}
		}).MaxWidthPercent(100).MinWidth(0).Justify(ui.Center)
	})
	if iconOnly {
		studioTooltip(c, item, mode.label)
	} else {
		tooltipOnParentIfTruncated(c, item, txt, mode.label, t.Type.Caption, pick(selected, 700, 400))
	}
	if !item.Clicked() {
		return false
	}
	s.closeSidebarPopoversExcept(nil)
	s.switchWorkspace(mode.id)
	return true
}
