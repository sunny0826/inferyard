//go:build ui_debug && !release

package pages

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/dots"
)

type dsDotsDemoState struct {
	statusIdx int
	morphIdx  int
	progIdx   int
}

func (p *previewSession) dsDotsEngineCard(c *ui.Context) {
	t := tokens(c)
	chart := t.Color.Chart
	cardBox := applyMaterial(c, ui.Column(c.Key("ds-dots-card")).FillWidth().Gap(t.Density.Stack).Padding(t.Card.Padding), materialCard)
	st := ui.Local(cardBox, "ds-dots-demo", func() dsDotsDemoState {
		return dsDotsDemoState{progIdx: 1}
	})

	progressSteps := [3]float64{0.25, 0.68, 1.0}
	progVal := progressSteps[max(0, min(st.progIdx, len(progressSteps)-1))]

	morphChoices := []dots.MorphName{dots.MorphFly, dots.MorphWave, dots.MorphSweep, dots.MorphDissolve}
	morphKind := morphChoices[max(0, min(st.morphIdx, len(morphChoices)-1))]

	statusPattern := dots.PatternSpinner
	statusColor := t.Color.Active.Solid
	statusLabel := tr(c, "preview.ds.dots.state_running")
	switch st.statusIdx {
	case 1:
		statusPattern = dots.PatternCheck
		statusColor = t.Color.Success.Solid
		statusLabel = tr(c, "preview.ds.dots.state_done")
	case 2:
		statusPattern = dots.PatternCross
		statusColor = t.Color.Danger.Solid
		statusLabel = tr(c, "preview.ds.dots.state_failed")
	}

	cardBox.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
				heading(c, tr(c, "preview.ds.section.dots"), 2)
				ui.Text(c, tr(c, "preview.ds.section.dots_desc")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			})
			segmentedControl(c, tr(c, "preview.ds.dots.state_label"), &st.statusIdx, []components.NativeSelectOption[int]{
				{Value: 0, Label: tr(c, "preview.ds.dots.state_running")},
				{Value: 1, Label: tr(c, "preview.ds.dots.state_done")},
				{Value: 2, Label: tr(c, "preview.ds.dots.state_failed")},
			})
			segmentedControl(c, tr(c, "preview.ds.dots.morph_label"), &st.morphIdx, []components.NativeSelectOption[int]{
				{Value: 0, Label: "fly"},
				{Value: 1, Label: "wave"},
				{Value: 2, Label: "sweep"},
				{Value: 3, Label: "dissolve"},
			})
		})

		// Interactive stateful morph + progress + palette tiles.
		tileCols := 4
		if compactLayout(c) {
			tileCols = 2
		}
		ui.Grid(c).Columns(tileCols).Gap(t.Density.Row).Children(func() {
			applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).Padding(t.Density.Stack), materialSunken).Children(func() {
				dotMatrix(c, dotMatrixOptions{
					Key:        "ds-dots-live-morph",
					Pattern:    statusPattern,
					Lattice:    dots.LatticeCircle,
					Size:       28,
					Grid:       7,
					Color:      statusColor,
					Morph:      morphKind,
					Decorative: true,
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tr(c, "preview.ds.dots.tile_morph")).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
					ui.Text(c, fmt.Sprintf("%s · %s", statusLabel, string(morphKind))).FontSize(t.Type.ShellDetail).TextColor(t.Color.FgSecondary).SingleLine()
				})
			})

			applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).Padding(t.Density.Stack), materialSunken).Children(func() {
				dotMatrix(c, dotMatrixOptions{
					Key:        "ds-dots-progress-ring",
					Pattern:    dots.PatternProgressRing,
					Lattice:    dots.LatticeCircle,
					Size:       26,
					Grid:       7,
					Value:      progVal,
					Color:      t.Color.Active.Solid,
					Decorative: true,
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, "progressRing").Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
					ui.Text(c, fmt.Sprintf("%.0f%%", progVal*100)).FontSize(t.Type.ShellDetail).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
				})
				if inlineButton(c, components.ButtonGhost, tr(c, "preview.ds.dots.step_progress")).Clicked() {
					st.progIdx = (st.progIdx + 1) % len(progressSteps)
				}
			})

			applyMaterial(c, ui.Column(c).FillWidth().Justify(ui.Center).Gap(t.Density.Tight).Padding(t.Density.Stack), materialSunken).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, "progress · bar").Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
					ui.Text(c, fmt.Sprintf("%.0f%%", progVal*100)).FontSize(t.Type.ShellDetail).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
				})
				dotMatrix(c, dotMatrixOptions{
					Key:        "ds-dots-progress-bar",
					Pattern:    dots.PatternProgress,
					Lattice:    dots.LatticeBar,
					Size:       20,
					Grid:       5,
					Value:      progVal,
					Color:      t.Color.Accent,
					Decorative: true,
				})
			})

			applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).Padding(t.Density.Stack), materialSunken).Children(func() {
				dotMatrix(c, dotMatrixOptions{
					Key:        "ds-dots-spectrum",
					Pattern:    dots.PatternSpectrum,
					Lattice:    dots.LatticeHex,
					Size:       24,
					Palette:    chart[:4],
					Decorative: true,
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, "spectrum · hex").Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
					ui.Text(c, tr(c, "preview.ds.dots.tile_palette")).FontSize(t.Type.ShellDetail).TextColor(t.Color.FgSecondary).SingleLine()
				})
			})
		})

		// Built-in loader & activity patterns gallery.
		showcasePatterns := []struct {
			pat dots.PatternName
			lat dots.LatticeName
			col ui.Color
		}{
			{dots.PatternOrbit, dots.LatticeCircle, t.Color.Accent},
			{dots.PatternSpinner, dots.LatticeCircle, t.Color.Active.Solid},
			{dots.PatternRadar, dots.LatticeCircle, chart[1]},
			{dots.PatternPulse, dots.LatticeCircle, chart[0]},
			{dots.PatternEqualizer, dots.LatticeRounded, chart[4]},
			{dots.PatternTyping, dots.LatticeCapsule, chart[2]},
			{dots.PatternScan, dots.LatticeSquare, t.Color.FgPrimary},
			{dots.PatternBreathe, dots.LatticeCircle, chart[3]},
			{dots.PatternHelix, dots.LatticeRounded, chart[5]},
			{dots.PatternHeartbeat, dots.LatticeBar, t.Color.Danger.Solid},
		}
		patCols := 5
		if compactLayout(c) {
			patCols = 2
		}
		ui.Grid(c).Columns(patCols).Gap(t.Density.Row).Children(func() {
			for _, item := range showcasePatterns {
				applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
					dotMatrix(c, dotMatrixOptions{
						Pattern:    item.pat,
						Lattice:    item.lat,
						Size:       22,
						Grid:       5,
						Color:      item.col,
						Decorative: true,
					})
					ui.Column(c).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, string(item.pat)).Bold().FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
						ui.Text(c, string(item.lat)).FontSize(t.Type.ShellDetail).TextColor(t.Color.FgTertiary).SingleLine()
					})
				})
			}
		})

		// Dot shapes strip (all 9 shapes).
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Text(c, tr(c, "preview.ds.dots.shapes_label")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			for _, shape := range dots.AllDotShapes {
				applyMaterial(c, ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Padding(t.Density.Tight, t.Density.Row), materialSunken).Children(func() {
					dotMatrix(c, dotMatrixOptions{
						Pattern:    dots.PatternPulse,
						Lattice:    dots.LatticeSquare,
						Size:       22,
						Grid:       5,
						Dot:        shape,
						Color:      t.Color.Accent,
						Decorative: true,
					})
					ui.Text(c, string(shape)).FontSize(t.Type.ShellDetail).TextColor(t.Color.FgSecondary).SingleLine()
				})
			}
		})
	})
}
