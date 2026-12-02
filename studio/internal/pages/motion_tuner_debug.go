//go:build ui_debug && !release

package pages

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/icons/remixicon"
)

// The panel shows only when the debug build starts with
// INFERYARD_MOTION_TUNER=1, so it never covers controls otherwise.
func init() {
	if os.Getenv("INFERYARD_MOTION_TUNER") == "1" {
		motionTuner = renderMotionTuner
	}
}

// tunerRow is one tunable number of a motion kind, as a slider.
type tunerRow struct {
	label  string
	lo, hi float64
	get    func(*motionTokenSet) float64
	set    func(*motionTokenSet, float64)
	show   func(*motionTokenSet) string
}

var motionTunerState struct {
	open    bool
	tab     int
	slow    bool
	pressed map[string]bool
}

var tunerKindLabels = [motionKindCount]string{
	"preview.motion.kind.menu", "preview.motion.kind.submenu", "preview.motion.kind.panel",
	"preview.motion.kind.preview", "preview.motion.kind.tooltip", "preview.motion.kind.accordion",
	"preview.motion.kind.list", "preview.motion.kind.toast", "preview.motion.kind.page",
	"preview.motion.kind.sheet",
}

func msRow(label string, lo, hi float64, field func(*motionTokenSet) *time.Duration) tunerRow {
	return tunerRow{label: label, lo: lo, hi: hi,
		get:  func(m *motionTokenSet) float64 { return float64(*field(m)) / float64(time.Millisecond) },
		set:  func(m *motionTokenSet, v float64) { *field(m) = time.Duration(v+0.5) * time.Millisecond },
		show: func(m *motionTokenSet) string { return fmt.Sprintf("%d ms", field(m).Milliseconds()) },
	}
}

func numRow(label string, lo, hi float64, unit string, digits int, field func(*motionTokenSet) *float64) tunerRow {
	return tunerRow{label: label, lo: lo, hi: hi,
		get:  func(m *motionTokenSet) float64 { return *field(m) },
		set:  func(m *motionTokenSet, v float64) { *field(m) = v },
		show: func(m *motionTokenSet) string { return fmt.Sprintf("%.*f%s", digits, *field(m), unit) },
	}
}

func tunerRows(k motionKind) []tunerRow {
	squash := numRow("preview.motion.row.squash", 0.5, 1, "", 2, func(m *motionTokenSet) *float64 { return &m.Squash })
	offset := numRow("preview.motion.row.offset", 0, 24, " px", 0, func(m *motionTokenSet) *float64 { return &m.Offset })
	bounce := tunerRow{label: "preview.motion.row.bounce", lo: 1, hi: 2.2,
		get: func(m *motionTokenSet) float64 { return m.BounceY1 },
		set: func(m *motionTokenSet, v float64) { m.BounceY1 = v },
		show: func(m *motionTokenSet) string {
			peak, _ := bezierPeak(0.2, m.BounceY1, 0.35)
			return fmt.Sprintf("+%.1f%%", (peak-1)*100)
		},
	}
	start := numRow("preview.motion.row.start_scale", 0.5, 1, "", 2, func(m *motionTokenSet) *float64 { return &m.StartScale })
	duration := msRow("preview.motion.row.duration", 60, 600, func(m *motionTokenSet) *time.Duration { return &m.Duration })
	stagger := msRow("preview.motion.row.stagger", 0, 120, func(m *motionTokenSet) *time.Duration { return &m.Stagger })
	damping := numRow("preview.motion.row.damping", 16, 50, "", 0, func(m *motionTokenSet) *float64 { return &m.Damping })
	speed := numRow("preview.motion.row.speed", 0.5, 2, "×", 2, func(m *motionTokenSet) *float64 { return &m.Speed })
	switch k {
	case motionMenu, motionSubmenu:
		return []tunerRow{squash, offset, bounce, speed}
	case motionPanel:
		start.lo = 0.6
		ratio := numRow("preview.motion.row.damping_ratio", 0.35, 1, "", 2, func(m *motionTokenSet) *float64 { return &m.DampingRatio })
		return []tunerRow{start, ratio, speed}
	case motionPreview:
		return []tunerRow{start, damping, speed}
	case motionToast:
		return []tunerRow{offset, damping, speed}
	case motionList:
		return []tunerRow{duration, offset, stagger, speed}
	case motionSheet:
		return []tunerRow{duration, speed}
	default:
		return []tunerRow{duration, offset, speed}
	}
}

func setMotionPlayback(slow bool) {
	motionPlayback = 1
	if slow {
		motionPlayback = 0.25
	}
}

func replayMotion(k motionKind) { motionEpochs[k]++ }

func renderMotionTuner(c *ui.Context) {
	st := &motionTunerState
	if st.pressed == nil {
		st.pressed = map[string]bool{}
	}
	t := tokens(c)
	ui.Overlay(c, func() {
		host := ui.Column(c.Key("motion-tuner-host")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().
			AlignItems(ui.End).Justify(ui.End).Padding(t.Density.Section)
		host.Children(func() {
			if !st.open {
				btn := components.Button(c, tr(c, "preview.motion.open"), components.ButtonSecondary).Radius(t.Radius.Full)
				if btn.Clicked() {
					st.open = true
				}
				return
			}
			panel := applyMaterial(c, ui.Column(c.Key("motion-tuner")).Width(560).MaxWidthPercent(96).
				Padding(t.Density.Section).Gap(t.Density.Stack), materialFloating).Radius(t.Radius.Surface)
			panel = applyShadow(panel, t.Elevation.LG)
			panel.Children(func() { motionTunerBody(c) })
		})
	})
}

func motionTunerBody(c *ui.Context) {
	st := &motionTunerState
	t := tokens(c)
	st.tab = min(max(st.tab, 0), int(motionKindCount)-1)
	k := motionKind(st.tab)
	defaults := defaultMotionTokens()

	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		ui.Text(c, tr(c, "preview.motion.title")).Bold().Grow(1).MinWidth(0).SingleLine()
		slow := 0
		if st.slow {
			slow = 1
		}
		segmentedControl(c, tr(c, "preview.motion.speed_switch"), &slow, []components.NativeSelectOption[int]{
			{Value: 0, Label: "1x"}, {Value: 1, Label: "0.25x"},
		})
		if (slow == 1) != st.slow {
			st.slow = slow == 1
			setMotionPlayback(st.slow)
			replayMotion(k)
		}
		if button(c, tr(c, "preview.motion.replay")).Clicked() {
			replayMotion(k)
		}
		if motionTokens[k] != defaults[k] && button(c, tr(c, "preview.motion.reset")).Clicked() {
			motionTokens[k] = defaults[k]
			replayMotion(k)
		}
		closeBtn := outlineIconButton(c, remixicon.X, tr(c, "preview.motion.close"))
		if closeBtn.Clicked() {
			st.open = false
		}
	})

	labels := make([]string, motionKindCount)
	for i, key := range tunerKindLabels {
		labels[i] = tr(c, key)
	}
	studioUnderlineTabs(c, &st.tab, labels...)
	k = motionKind(min(max(st.tab, 0), int(motionKindCount)-1))

	for _, row := range tunerRows(k) {
		motionTunerRow(c, k, row, defaults[k])
	}
	motionTunerCurve(c, k)

	ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
		if button(c, tr(c, "preview.motion.copy")).Clicked() {
			c.WriteClipboardThen(motionTokensSource(), func(error) {})
		}
	})
}

func motionTunerRow(c *ui.Context, k motionKind, row tunerRow, def motionTokenSet) {
	st := &motionTunerState
	t := tokens(c)
	ui.Row(c.Key(row.label)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		ui.Text(c, tr(c, row.label)).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Width(104).Shrink(0).SingleLine()
		v := row.get(&motionTokens[k])
		sl := components.Slider(c, &v, row.lo, row.hi).Label(tr(c, row.label))
		mark := (row.get(&def) - row.lo) / (row.hi - row.lo)
		sl.Grow(1).MinWidth(0).DrawOver(func(p *ui.Painter, r ui.Rect) {
			inset := c.Theme().Space(2.5)
			x := r.X + inset + float32(mark)*(r.W-2*inset)
			p.Fill(ui.Rect{X: x - 1, Y: r.Y + r.H - 3, W: 2, H: 5}, t.Color.FgTertiary, 1)
		})
		if sl.Changed() {
			row.set(&motionTokens[k], v)
		}
		key := fmt.Sprint(k, row.label)
		pressed := sl.Pressed()
		if st.pressed[key] && !pressed {
			replayMotion(k)
		}
		st.pressed[key] = pressed
		ui.Box(c).Width(76).Shrink(0).Padding(t.Density.Hairline, t.Density.Tight).
			Radius(t.Radius.Control).Border(1, t.Color.BorderDefault).Background(t.Color.Sunken).
			AlignItems(ui.End).Children(func() {
			ui.Text(c, row.show(&motionTokens[k])).FontSize(t.Type.Caption).FontFeatures("tnum").SingleLine()
		})
	})
}

// motionCurve returns the progress of the kind's main transform over time,
// as the components run it at playback speed 1, and how long to plot it.
func motionCurve(k motionKind) (func(time.Duration) float64, time.Duration) {
	tk := k.tokens()
	scale := tk.Speed
	if scale <= 0 {
		scale = 1
	}
	at := func(d time.Duration) time.Duration { return time.Duration(float64(d) / scale) }
	spring := func(stiffness, damping float64) (func(time.Duration) float64, time.Duration) {
		o := ui.SpringOptions{Stiffness: stiffness * scale * scale, Damping: damping * scale}
		return func(d time.Duration) float64 { return o.Progress(d) }, min(o.SettleTime(), 1500*time.Millisecond)
	}
	ease := motionEaseOut
	switch k {
	case motionMenu, motionSubmenu:
		ease = motionBounceEase(tk.BounceY1)
	case motionPanel:
		return spring(springFromRatio(tk.DampingRatio, tk.Duration))
	case motionPreview, motionToast:
		return spring(tk.Stiffness, tk.Damping)
	}
	total := at(tk.Duration)
	return func(d time.Duration) float64 {
		if d >= total {
			return 1
		}
		return float64(ease(float32(float64(d) / float64(total))))
	}, total
}

func motionTunerCurve(c *ui.Context, k motionKind) {
	t := tokens(c)
	f, total := motionCurve(k)
	total = max(total, 60*time.Millisecond)
	peak, peakAt := 1.0, time.Duration(0)
	const steps = 120
	for i := 0; i <= steps; i++ {
		d := total * time.Duration(i) / steps
		if v := f(d); v > peak {
			peak, peakAt = v, d
		}
	}
	top := max(peak, 1.0) + 0.05
	ui.Box(c).FillWidth().Height(96).Radius(t.Radius.Control).Background(t.Color.Sunken).
		Draw(func(p *ui.Painter, r ui.Rect) {
			pad := float32(8)
			x0, y0, w, h := r.X+pad, r.Y+pad, r.W-2*pad, r.H-2*pad
			y := func(v float64) float32 { return y0 + h - float32(v/top)*h }
			p.Line(x0, y(1), x0+w, y(1), 1, t.Color.BorderDefault)
			var path ui.Path
			path.MoveTo(x0, y(0))
			for i := 1; i <= steps; i++ {
				d := total * time.Duration(i) / steps
				path.LineTo(x0+w*float32(i)/steps, y(f(d)))
			}
			p.StrokePath(&path, 1.75, t.Color.Accent)
			if peak > 1.0005 {
				mx := x0 + w*float32(float64(peakAt)/float64(total))
				p.Fill(ui.Rect{X: mx - 3, Y: y(peak) - 3, W: 6, H: 6}, t.Color.Accent, 3)
			}
		})
	label := trf(c, "preview.motion.no_peak", "time", total.Milliseconds())
	if peak > 1.0005 {
		label = trf(c, "preview.motion.peak", "value", fmt.Sprintf("+%.1f%%", (peak-1)*100), "time", peakAt.Milliseconds())
	}
	ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).FontFeatures("tnum")
}

var motionKindNames = [motionKindCount]string{
	"motionMenu", "motionSubmenu", "motionPanel", "motionPreview", "motionTooltip",
	"motionAccordion", "motionList", "motionToast", "motionPage", "motionSheet",
}

// motionTokensSource writes the current tokens in the form of
// defaultMotionTokens, to paste back into motion_tokens.go.
func motionTokensSource() string {
	var b strings.Builder
	num := func(name string, v float64) string {
		if v == 0 {
			return ""
		}
		return fmt.Sprintf("%s: %s, ", name, strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", v), "0"), "."))
	}
	ms := func(name string, d time.Duration) string {
		if d == 0 {
			return ""
		}
		return fmt.Sprintf("%s: %d * time.Millisecond, ", name, d.Milliseconds())
	}
	for i, m := range motionTokens {
		fields := num("Speed", m.Speed) + num("Squash", m.Squash) + num("Offset", m.Offset) +
			num("BounceY1", m.BounceY1) + num("StartScale", m.StartScale) + num("DampingRatio", m.DampingRatio) +
			num("Stiffness", m.Stiffness) + num("Damping", m.Damping) +
			ms("Duration", m.Duration) + ms("Fade", m.Fade) + ms("Exit", m.Exit) + ms("Lag", m.Lag) + ms("Stagger", m.Stagger)
		fmt.Fprintf(&b, "m[%s] = motionTokenSet{%s}\n", motionKindNames[i], strings.TrimSuffix(fields, ", "))
	}
	return b.String()
}
