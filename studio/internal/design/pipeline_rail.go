package design

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/dots"
	remixicon "inferyard/studio/internal/icons/kubai"
)

type WorkflowStepItem struct {
	Label   string
	Summary string
}

type WorkflowProgressInfo struct {
	Active       bool
	Static       bool
	Value        float64
	PercentLabel string
	AriaLabel    string
}

type PipelineCardOptions struct {
	Key        string
	ModeSwitch func()
	Header     func()
	Steps      []WorkflowStepItem
	Current    int
	Failed     bool
	RowLabel   string
	StepCount  string
	StepKind   StateKind
	StepBadge  func()
	Progress   WorkflowProgressInfo
	SubHeader  func()
	Body       func(embedBar bool)
}

type pipelineAnimState struct {
	initialized bool
	lastN       int
	weights     []float32
	fillValue   float32
	pointerX    float32
	hasPointer  bool
	lastAt      time.Time
}

func PipelineTargetWeights(n, current int) []float32 {
	weights := make([]float32, n)
	for i := range n {
		if i == current {
			weights[i] = 2.6
		} else {
			weights[i] = 1.0
		}
	}
	return weights
}

func PipelineStepScale(c *ui.Context, failed bool) StateColorScale {
	if failed {
		return TokensOf(c).Color.Danger
	}
	return TokensOf(c).Color.Active
}

func renderDefaultStepBadge(c *ui.Context, label string, kind StateKind) {
	t := TokensOf(c)
	scale := StateScale(c, kind)
	el := ui.Box(c).Shrink(0).AlignSelf(ui.Start).AlignItems(ui.Center).Justify(ui.Center).
		Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.Full).Label(label)
	if c.Preferences().HighContrast {
		el.Background(t.Color.Surface).Border(1, scale.Border)
	} else {
		el.Background(scale.SubtleBg).Border(1, ui.Color{})
	}
	el.Children(func() {
		ui.Text(c, label).FontSize(c.Theme().Rem(.86)).FontFeatures("tnum").TextColor(scale.Fg).SingleLine()
	})
}

func PipelineCard(c *ui.Context, spec PipelineCardOptions) {
	t := TokensOf(c)
	outer := ui.Column(c)
	if spec.Key != "" {
		outer = ui.Column(c.Key(spec.Key))
	}
	outer.FillWidth().MinWidth(0).Gap(t.Density.Section).Children(func() {
		CollapseReveal(c, "pipeline-mode-wrap-"+spec.Key, spec.ModeSwitch != nil, 0, func() {
			if spec.ModeSwitch != nil {
				spec.ModeSwitch()
			}
		})
		ApplyMaterial(c, ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.CardGap).Padding(t.Card.PaddingY, t.Card.PaddingX), MaterialCard).Children(func() {
			if spec.Header != nil {
				spec.Header()
			}
			CollapseReveal(c, "pipeline-stepcount-"+spec.Key, spec.StepCount != "" && spec.Header == nil && len(spec.Steps) > 0, 0, func() {
				ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					rowEl := ui.Text(c, spec.RowLabel).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).SingleLine()
					TooltipIfTruncated(c, rowEl, spec.RowLabel, spec.RowLabel, t.Type.Caption, false)
					if spec.StepBadge != nil {
						spec.StepBadge()
					} else {
						renderDefaultStepBadge(c, spec.StepCount, spec.StepKind)
					}
				})
			})
			CollapseReveal(c, "pipeline-rail-wrap-"+spec.Key, len(spec.Steps) > 0, 0, func() {
				PipelineRail(c, spec)
			})
			CollapseReveal(c, "pipeline-subheader-wrap-"+spec.Key, spec.SubHeader != nil, 0, func() {
				InsetWell(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Section).
					Padding(t.Density.Row, t.Density.Stack)).Children(spec.SubHeader)
			})
			if spec.Body != nil {
				embedBar := !spec.Progress.Active || len(spec.Steps) == 0
				ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.CardGap).Transition(SizeHeightTransition(c)).Children(func() {
					spec.Body(embedBar)
				})
			}
		})
	})
}

func StaticStatusDot(c *ui.Context, color ui.Color) {
	ui.Box(c).Size(6, 6).Shrink(0).Radius(TokensOf(c).Radius.Full).Background(color)
}

func PipelineRail(c *ui.Context, spec PipelineCardOptions) {
	t := TokensOf(c)
	n := len(spec.Steps)
	if n == 0 {
		return
	}
	targetWeights := PipelineTargetWeights(n, spec.Current)
	activeScale := PipelineStepScale(c, spec.Failed)
	reduced := c.Preferences().ReduceMotion
	dark := c.Theme().Dark
	highContrast := c.Preferences().HighContrast

	hostKey := spec.Key
	if hostKey == "" {
		hostKey = spec.RowLabel
	}
	host := ui.Column(c.Key("pipeline-rail-" + hostKey)).FillWidth().MinWidth(0).Gap(t.Density.Tight).Label(spec.RowLabel)
	anim := ui.Local(host, "anim", func() pipelineAnimState {
		return pipelineAnimState{
			initialized: true,
			lastN:       n,
			weights:     append([]float32(nil), targetWeights...),
			fillValue:   float32(max(0, min(1, spec.Progress.Value))),
		}
	})
	if !anim.initialized || anim.lastN != n || len(anim.weights) != n {
		anim.initialized = true
		anim.lastN = n
		anim.weights = append([]float32(nil), targetWeights...)
		anim.fillValue = float32(max(0, min(1, spec.Progress.Value)))
		anim.hasPointer = false
	}

	if reduced {
		copy(anim.weights, targetWeights)
	}

	host.Children(func() {
		hostW := ContainerWidth(c, host, 0)
		// Give way on narrow containers: fold inactive step labels to compact icons
		// (preserving full label + summary in tooltip & accessible name) before cutting text.
		compactSteps := hostW > 0 && hostW/float32(max(1, n)+2) < 88*FontScaleFactor(c)
		pctMinW := TabularSampleWidth(c, "100%", t.Type.Caption, 700)
		TooltipGroup(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4), func() {
			for i, st := range spec.Steps {
				w := anim.weights[i]
				if w <= 0 {
					w = targetWeights[i]
				}
				tipText := st.Label
				if st.Summary != "" && st.Summary != st.Label {
					tipText = st.Label + " · " + st.Summary
				}
				stepRow := ui.Row(c).Grow(w).MinWidth(0).AlignItems(ui.Center).Gap(4).Label(tipText)
				var labelEl ui.Element
				stepRow.Children(func() {
					ui.Box(c).Size(12, 12).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						switch {
						case i < spec.Current:
							components.Icon(c, remixicon.Check).Size(12, 12).TextColor(t.Color.Success.Fg)
						case i == spec.Current:
							if spec.Progress.Active && !spec.Progress.Static && !spec.Failed {
								DotLoader(c, dots.PatternPulse, 12, activeScale.Solid, "")
							} else {
								StaticStatusDot(c, activeScale.Solid)
							}
						default:
							ui.Text(c, fmt.Sprintf("%d", i+1)).FontSize(t.Type.ShellDetail).FontFeatures("tnum").TextColor(t.Color.FgTertiary).SingleLine()
						}
					})
					switch {
					case i < spec.Current:
						if !compactSteps {
							labelEl = ui.Text(c, st.Label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
						}
					case i == spec.Current:
						labelEl = ui.Text(c, st.Label).Bold().FontSize(t.Type.Caption).TextColor(activeScale.Fg).MinWidth(0).SingleLine()
						if spec.Progress.Active || spec.Progress.PercentLabel != "" {
							ui.Row(c).MinWidth(pctMinW).Justify(ui.End).Shrink(0).Children(func() {
								if spec.Progress.PercentLabel != "" {
									ui.Text(c, spec.Progress.PercentLabel).Bold().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(activeScale.Fg).SingleLine()
								}
							})
						}
					default:
						if !compactSteps {
							labelEl = ui.Text(c, st.Label).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary).MinWidth(0).SingleLine()
						}
					}
				})
				if compactSteps && i != spec.Current {
					stepRow.Focusable()
					Tooltip(c, stepRow, tipText)
				} else if labelEl.Valid() {
					weight := 400
					if i == spec.Current {
						weight = 700
					}
					TooltipIfTruncatedStyled(c, labelEl, st.Label, tipText, TooltipStyleOptions{
						FontSize:   t.Type.Caption,
						FontWeight: weight,
						AlignStart: true,
						ShowArrow:  true,
					})
				}
			}
		})

		barVal := float64(min(n, max(0, spec.Current))) / float64(max(1, n))
		barLabel := spec.RowLabel
		if spec.Progress.Active {
			barVal = spec.Progress.Value
			if spec.Progress.AriaLabel != "" {
				barLabel = spec.Progress.AriaLabel
			}
		}
		rail := ui.Box(c).FillWidth().Height(24)
		if spec.Progress.Active {
			rail.Role(ui.RoleProgress).Range(0, 1, barVal).Label(barLabel)
		}

		insetRing := ui.RGBA(255, 255, 255, .18)
		if dark {
			insetRing = ui.RGBA(255, 255, 255, .12)
		}
		sheenColor := activeScale.Solid.Mix(ui.RGB(255, 255, 255), .26)
		if dark {
			sheenColor = activeScale.Solid.Mix(ui.RGB(255, 255, 255), .20)
		}

		rail.Draw(func(p *ui.Painter, r ui.Rect) {
			if r.W <= 0 || r.H <= 0 || n == 0 {
				return
			}
			now := p.Now()
			dt := float32(0.016)
			if !anim.lastAt.IsZero() {
				if elapsed := float32(now.Sub(anim.lastAt).Seconds()); elapsed > 0 && elapsed < 0.2 {
					dt = elapsed
				}
			}
			anim.lastAt = now
			alpha := float32(1 - math.Exp(float64(-12*dt)))
			if reduced {
				alpha = 1
			}
			stillMoving := false
			for i := range n {
				diff := targetWeights[i] - anim.weights[i]
				if float32(math.Abs(float64(diff))) > 0.005 {
					anim.weights[i] += diff * alpha
					stillMoving = true
				} else {
					anim.weights[i] = targetWeights[i]
				}
			}

			val := spec.Progress.Value
			if math.IsNaN(val) || math.IsInf(val, 0) || val > 1 {
				val = -1
			}
			if spec.Progress.Active && val >= 0 {
				targetFill := float32(val)
				diff := targetFill - anim.fillValue
				if float32(math.Abs(float64(diff))) > 0.002 {
					anim.fillValue += diff * alpha
					stillMoving = true
				} else {
					anim.fillValue = targetFill
				}
			} else if !spec.Progress.Active {
				anim.fillValue = 0
			}

			const gap float32 = 4
			const barH float32 = 12
			barY := r.Y + 1
			rad := barH / 2
			totalW := float32(0)
			for _, w := range anim.weights {
				totalW += w
			}
			avail := max(0, r.W-gap*float32(n-1))
			x := r.X
			targetPtrX := float32(-1)

			for i := range n {
				segW := avail * (anim.weights[i] / totalW)
				seg := ui.Rect{X: x, Y: barY, W: max(6, segW), H: barH}
				inner := ui.Rect{X: seg.X + 1, Y: seg.Y + 1, W: max(0, seg.W-2), H: max(0, seg.H-2)}
				innerR := inner.H / 2

				switch {
				case i < spec.Current:
					p.Fill(seg, t.Color.Success.Solid, rad)
					if !highContrast {
						p.Stroke(inner, insetRing, innerR, 1)
					}
				case i == spec.Current:
					targetPtrX = seg.X + seg.W/2
					borderCol := activeScale.Border
					if highContrast {
						borderCol = activeScale.Solid
					}
					p.Fill(seg, borderCol, rad)
					p.Fill(inner, t.Color.Sunken, innerR)

					if spec.Failed {
						p.Fill(inner, t.Color.Danger.Solid, innerR)
					} else if spec.Progress.Active {
						if val < 0 {
							phase := 0.25
							if !reduced && !spec.Progress.Static {
								p.AnimationFrame()
								phase = float64(now.UnixMilli()%1400) / 1400
							}
							fillW := inner.W * 0.34
							fx := inner.X + (inner.W-fillW)*float32((1-math.Cos(phase*2*math.Pi))/2)
							p.Clip(inner, innerR, func() {
								p.Fill(ui.Rect{X: fx, Y: inner.Y, W: fillW, H: inner.H}, activeScale.Solid, innerR)
							})
						} else if anim.fillValue > 0 {
							fillW := min(inner.W, max(inner.H, inner.W*anim.fillValue))
							fillRect := ui.Rect{X: inner.X, Y: inner.Y, W: fillW, H: inner.H}
							p.Clip(inner, innerR, func() {
								p.Fill(fillRect, activeScale.Solid, innerR)
								if !highContrast {
									p.Stroke(fillRect, insetRing, innerR, 1)
								}
								if anim.fillValue < 0.995 && !reduced && !spec.Progress.Static && fillW >= 24 {
									p.AnimationFrame()
									phase := float32(now.UnixMilli()%1800) / 1800
									bandW := max(18, fillW*0.35)
									bandX := inner.X - bandW + (fillW+bandW*2)*phase
									p.Clip(fillRect, innerR, func() {
										p.Fill(ui.Rect{X: bandX, Y: inner.Y, W: bandW, H: inner.H}, sheenColor, innerR)
									})
								}
							})
						}
					} else {
						p.Fill(inner, activeScale.SubtleBg, innerR)
						anchorW := min(inner.W*0.26, 40)
						p.Fill(ui.Rect{X: inner.X, Y: inner.Y, W: max(inner.H, anchorW), H: inner.H}, activeScale.Solid, innerR)
					}
				default:
					trackBorder := t.Color.BorderSubtle
					if highContrast {
						trackBorder = t.Color.BorderDefault
					}
					p.Fill(seg, trackBorder, rad)
					p.Fill(inner, t.Color.Sunken, innerR)
				}
				x += segW + gap
			}

			lineY := r.Y + r.H - 1
			p.Fill(ui.Rect{X: r.X, Y: lineY, W: r.W, H: 1}, t.Color.BorderSubtle, 0)

			if targetPtrX >= 0 {
				if !anim.hasPointer || reduced {
					anim.pointerX = targetPtrX
					anim.hasPointer = true
				} else {
					diff := targetPtrX - anim.pointerX
					if float32(math.Abs(float64(diff))) > 0.5 {
						anim.pointerX += diff * alpha
						stillMoving = true
					} else {
						anim.pointerX = targetPtrX
					}
				}
				cx := anim.pointerX
				neckTop := barY + barH + 1
				neckH := max(2, lineY-neckTop)
				p.Fill(ui.Rect{X: cx - 1, Y: neckTop, W: 2, H: neckH}, activeScale.Solid.Alpha(.45), 1)
				footW := float32(28)
				if highContrast {
					footW = 36
				}
				p.Fill(ui.Rect{X: cx - footW/2, Y: lineY - 1, W: footW, H: 2.5}, activeScale.Solid, 1.25)
			}

			if stillMoving && !reduced {
				p.AnimationFrame()
			}
		})
	})
}
