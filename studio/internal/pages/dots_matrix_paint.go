package pages

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/l10n"
)

type dotPaintConfig struct {
	state        *dotMatrixState
	dotSpec      dots.DotSpec
	shape        dots.DotShape
	pitch        float64
	box          dots.Box
	color        ui.Color
	palette      []ui.Color
	glow         float64
	floorScale   float64
	speed        float64
	input        float64
	paused       bool
	reduced      bool
	highContrast bool
	dark         bool
}

func paintDotMatrix(p *ui.Painter, r ui.Rect, cfg dotPaintConfig) {
	if r.W <= 0 || r.H <= 0 || cfg.state == nil || cfg.state.display == nil {
		return
	}
	st := cfg.state
	nowMs := dotTimeMs(p.Now())
	if st.morphing && nowMs >= st.morphEndMs && !st.target.Once {
		st.display = st.target
		st.morphing = false
		st.hasStart = false
		st.fromColor = ui.Color{}
	}
	tr := st.display
	lat := tr.Lattice

	var prog float64
	ticking := false
	switch {
	case cfg.reduced:
		if tr.Once {
			prog = 1.0
		} else {
			prog = reducedMotionLoopPos
		}
	case cfg.paused:
		prog = st.pausedAt
	default:
		prog = dotTrackProgress(tr, st.hasStart, st.startMs, nowMs, cfg.speed)
		if !tr.Once || prog < 1.0 {
			ticking = true
		}
	}
	if ticking {
		p.AnimationFrame()
	}

	floorAlpha := float32(dots.FloorOf(cfg.pitch, cfg.dark) * cfg.floorScale)
	if cfg.highContrast && cfg.floorScale > 0 && floorAlpha < 0.20 {
		floorAlpha = 0.20
	}
	floorColor := cfg.color.Alpha(floorAlpha)
	baseSide := float32(cfg.pitch * cfg.dotSpec.Fill)

	for dot := 0; dot < lat.Count; dot++ {
		px, py := dots.PlaceOf(lat, dot)
		cx := r.X + float32(px)*r.W
		cy := r.Y + float32(py)*r.H

		if floorAlpha > 0.004 {
			paintDotShape(p, cfg.dotSpec.Form, cx, cy, baseSide, floorColor)
		}

		light := dots.LevelAt(tr, dot, prog, cfg.input)
		if light <= 0.005 {
			continue
		}
		grow := 1.0
		if tr.Scale != nil {
			grow = dots.ValueAt(tr, dots.ChannelScale, dot, prog, cfg.input) * dots.ScaleMax
			if grow <= 0.01 {
				continue
			}
		}
		side := baseSide * float32(grow)
		turn := float32(0)
		if tr.Angle != nil {
			turn = float32(dots.ValueAt(tr, dots.ChannelAngle, dot, prog, cfg.input) * 360)
		}

		dotCol := cfg.color
		if tr.Tint != nil && len(cfg.palette) > 1 {
			tint := dots.ValueAt(tr, dots.ChannelTint, dot, prog, cfg.input)
			dotCol = sampleDotPalette(cfg.palette, tint)
		}
		if tr.Hue != nil && st.fromColor.A > 0 {
			hue := dots.ValueAt(tr, dots.ChannelHue, dot, prog, cfg.input)
			dotCol = st.fromColor.MixOklab(dotCol, float32(hue))
		}

		drawLit := func() {
			if cfg.glow > 0 && !cfg.highContrast && light > 0.08 {
				paintDotGlow(p, cfg.dotSpec.Form, cx, cy, side, cfg.pitch, cfg.glow, light, cfg.dark, dotCol)
			}
			paintDotShape(p, cfg.dotSpec.Form, cx, cy, side, dotCol.Alpha(float32(light)))
			if core := dots.CoreOf(light); core > 0.01 {
				coreCol := dotCoreColor(dotCol, cfg.dark).Alpha(float32(core))
				paintDotShape(p, cfg.dotSpec.Form, cx, cy, side, coreCol)
			}
		}
		if turn != 0 {
			p.Transform(ui.Rotation(turn), cx, cy, drawLit)
		} else {
			drawLit()
		}
	}
}

func sampleDotPalette(palette []ui.Color, tint float64) ui.Color {
	n := len(palette)
	if n == 0 {
		return ui.Color{}
	}
	if n == 1 {
		return palette[0]
	}
	pos := dots.Clamp01(tint) * float64(n-1)
	lo := int(math.Floor(pos))
	hi := min(lo+1, n-1)
	if lo == hi {
		return palette[lo]
	}
	return palette[lo].MixOklab(palette[hi], float32(pos-float64(lo)))
}

func dotCoreColor(color ui.Color, dark bool) ui.Color {
	if dark {
		return color.MixOklab(ui.RGB(255, 255, 255), float32(1-dots.CoreColorDark))
	}
	return color.MixOklab(ui.RGB(0, 0, 0), float32(1-dots.CoreColorLight))
}

func paintDotGlow(p *ui.Painter, form dots.DotForm, cx, cy, side float32, pitch, glow, light float64, dark bool, color ui.Color) {
	tightAlpha := dots.HaloTightLight
	wideAlpha := dots.HaloWideLight
	if dark {
		tightAlpha = dots.HaloTightDark
		wideAlpha = dots.HaloWideDark
	}
	ta := float32(min(1.0, tightAlpha*glow*light))
	wa := float32(min(1.0, wideAlpha*glow*light))
	tightBlur := float32(pitch * dots.HaloTightReach * glow)
	wideBlur := float32(pitch * dots.HaloWideReach * glow)

	if form.Kind == dots.DotFormBox {
		rect := ui.Rect{X: cx - side/2, Y: cy - side/2, W: side, H: side}
		corner := side * float32(form.Corner)
		if wideBlur > 0.25 && wa > 0.01 {
			p.Shadow(rect, corner, 0, 0, wideBlur, 0, color.Alpha(wa*0.55))
		}
		if tightBlur > 0.2 && ta > 0.01 {
			p.Shadow(rect, corner, 0, 0, tightBlur, 0, color.Alpha(ta*0.75))
		}
		return
	}
	rad := side/2 + wideBlur
	if rad <= side/2 || wa <= 0.01 {
		return
	}
	haloRect := ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}
	p.FillRadialGradient(haloRect, ui.RadialGradient{
		Stops: []ui.GradientStop{
			{Color: color.Alpha(ta * 0.45), At: 0},
			{Color: color.Alpha(wa * 0.22), At: 0.45},
			{Color: color.Alpha(0), At: 1},
		},
		Radius: rad,
	}, rad)
}

func paintDotShape(p *ui.Painter, form dots.DotForm, cx, cy, side float32, color ui.Color) {
	if side <= 0 || color.A == 0 {
		return
	}
	half := side / 2
	switch form.Kind {
	case dots.DotFormRing:
		stroke := max(float32(0.75), side*float32(form.Width))
		d := max(float32(0.5), side-stroke)
		rect := ui.Rect{X: cx - d/2, Y: cy - d/2, W: d, H: d}
		p.Stroke(rect, color, d/2, stroke)
	case dots.DotFormPolygon:
		if len(form.Points) < 3 {
			return
		}
		left, top := cx-half, cy-half
		path := &ui.Path{}
		for i, pt := range form.Points {
			x := left + float32(pt[0])*side
			y := top + float32(pt[1])*side
			if i == 0 {
				path.MoveTo(x, y)
			} else {
				path.LineTo(x, y)
			}
		}
		path.Close()
		p.FillPath(path, color)
	default:
		rect := ui.Rect{X: cx - half, Y: cy - half, W: side, H: side}
		p.Fill(rect, color, side*float32(form.Corner))
	}
}

const (
	loadingDelay         = 300 * time.Millisecond
	loadingMinShow       = 500 * time.Millisecond
	loadingSlowThreshold = 10 * time.Second
)

type delayedLoadingState struct {
	startedAt time.Time
	shownAt   time.Time
	showing   bool
}

func delayedElapsed(c *ui.Context, host ui.Element, key string, active bool) (bool, time.Duration) {
	state := ui.Local(host, "delayed-"+key, func() delayedLoadingState { return delayedLoadingState{} })
	now := c.Now()
	if active {
		if state.startedAt.IsZero() {
			state.startedAt = now
		}
		elapsed := now.Sub(state.startedAt)
		if elapsed >= loadingDelay {
			if !state.showing {
				state.showing, state.shownAt = true, now
			}
		} else {
			c.After(loadingDelay - elapsed)
		}
		if elapsed < loadingSlowThreshold {
			c.After(loadingSlowThreshold - elapsed)
		}
		return state.showing, elapsed
	}
	state.startedAt = time.Time{}
	if state.showing {
		if shownFor := now.Sub(state.shownAt); shownFor < loadingMinShow {
			c.After(loadingMinShow - shownFor)
			return true, 0
		}
		state.showing, state.shownAt = false, time.Time{}
	}
	return false, 0
}

func delayedVisible(c *ui.Context, host ui.Element, key string, active bool) bool {
	visible, _ := delayedElapsed(c, host, key, active)
	return visible
}

type spinIconState struct {
	spinning  bool
	startedAt time.Time
	angle     float64
	stopAt    float64
}

func actionButton(c *ui.Context, variant components.ButtonVariant, label string, active bool) ui.Element {
	return busyHoldButton(c, variant, label, active)
}
func primaryActionButton(c *ui.Context, label string, active bool) ui.Element {
	return actionButton(c, components.ButtonPrimary, label, active)
}
func secondaryActionButton(c *ui.Context, label string, active bool) ui.Element {
	return actionButton(c, components.ButtonSecondary, label, active)
}

func skeletonCard(c *ui.Context, title string, lines int, label string) {
	t := tokens(c)
	minH := float32(lines*28 + 44)
	if title != "" {
		minH += 28
	}
	applyMaterial(c, ui.Column(c).MinWidth(0).MinHeight(minH).Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).
		Children(func() {
			if title != "" {
				heading(c, title, 2)
			}
			components.Skeleton(c, components.SkeletonOptions{Lines: lines, Label: label})
		})
}

func pageLoadingSkeleton(c *ui.Context) { pageLoadingSkeletonFor(c, "") }

func pageLoadingSkeletonFor(c *ui.Context, page string) {
	t := tokens(c)
	switch page {
	case "overview":
		skeletonCard(c, "", 2, tr(c, "common.loading.primary_content"))
		for i := range 3 {
			ui.Box(c.Key("ov-skel-" + string(rune('0'+i)))).FillWidth().Children(func() {
				skeletonCard(c, "", 2, tr(c, "common.loading.detail_content"))
			})
		}
	case "services":
		cols := 3
		if w, _ := c.Size(); w > 0 && w < 760 {
			cols = 1
		}
		ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.CardGap).Children(func() {
			for range 3 {
				skeletonCard(c, "", 2, tr(c, "common.loading.primary_content"))
			}
		})
		skeletonCard(c, "", 4, tr(c, "common.loading.detail_content"))
	case "models":
		cols := modelCardGridColumns(c, 4)
		ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.CardGap).Children(func() {
			for range cols * 2 {
				skeletonCard(c, "", 3, tr(c, "common.loading.primary_content"))
			}
		})
	default:
		skeletonCard(c, "", 4, tr(c, "common.loading.primary_content"))
		skeletonCard(c, "", 5, tr(c, "common.loading.detail_content"))
	}
}

func detailLoadingSkeleton(c *ui.Context) {
	skeletonCard(c, tr(c, "common.loading.task_summary_title"), 4, tr(c, "common.loading.task_summary_label"))
	skeletonCard(c, tr(c, "common.loading.live_progress_title"), 6, tr(c, "common.loading.case_progress_label"))
	skeletonCard(c, tr(c, "common.loading.resource_chart_title"), 5, tr(c, "common.loading.resource_samples_label"))
}

func (s *viewState) currentClock(c *ui.Context) time.Time {
	if s != nil && s.preview != nil {
		if pm, ok := s.preview.(previewClockMode); ok {
			return pm.now()
		}
	}
	return c.Now()
}

func (s *viewState) formatTaskElapsed(c *ui.Context, startedAt string) string {
	raw := strings.TrimSpace(startedAt)
	if raw == "" {
		return ""
	}
	started, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return ""
	}
	elapsed := max(time.Duration(0), s.currentClock(c).Sub(started))
	c.After(time.Second - (elapsed % time.Second))
	return trf(c, "common.elapsed.running", "duration", formatElapsedDurationFor(contextLocale(c), elapsed))
}

func formatElapsedDurationFor(locale string, d time.Duration) string {
	if d < time.Second {
		return l10n.T(locale, "common.duration.under_second")
	}
	secs := int64(d / time.Second)
	if secs < 60 {
		return l10n.Tf(locale, "common.duration.seconds", "seconds", secs)
	}
	mins := secs / 60
	if mins < 60 {
		return l10n.Tf(locale, "common.duration.minutes_seconds", "minutes", mins, "seconds", secs%60)
	}
	return l10n.Tf(locale, "common.duration.hours_minutes", "hours", mins/60, "minutes", mins%60)
}
