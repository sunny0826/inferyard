package design

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	LabelOpenDelay    = 500 * time.Millisecond
	LabelWarmWindow   = 400 * time.Millisecond
	CardOpenDelay     = 700 * time.Millisecond
	CardCloseGrace    = 300 * time.Millisecond
	CardEnterDuration = 200 * time.Millisecond
	CardExitDuration  = 120 * time.Millisecond

	PointerVelocityWindow       = 90 * time.Millisecond
	PointerFastThresholdPxPerMs = 0.1
)

type pointerSample struct {
	x, y float32
	at   time.Time
}

type HoverCoordinator struct {
	samples           [32]pointerSample
	sampleCount       int
	px, py            float32
	inWin, hadPointer bool
	lastPointerMoveAt time.Time
	slowSince         time.Time

	initialized, frameCommitted    bool
	passShown                      bool
	passAnchorID, passGroupID      uint64
	passRect                       ui.Rect
	passText                       string
	anyHoverInPass, anyFocusInPass bool
	groupStack                     [8]uint64
	groupDepth                     int
	suppressed, prevSuppressed     [16]uint64
	suppressedCount                int
	prevSuppressedCount            int

	prevShown                 bool
	prevAnchorID, prevGroupID uint64
	prevRect                  ui.Rect
	prevText                  string
	lastShownAt               time.Time
	lastShownGroupID          uint64
	hoverID, hoverGroupID     uint64
	hoverSince, focusSince    time.Time
	focusID, dismissedID      uint64
	touchID                   uint64
}

func FrameNow(c *ui.Context) time.Time {
	if c != nil {
		if now := c.Now(); !now.IsZero() {
			return now
		}
	}
	return time.Now()
}

func PointInRect(x, y float32, r ui.Rect) bool {
	return r.W > 0 && r.H > 0 && x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H
}

func SyncHoverCoordinator(c *ui.Context) *HoverCoordinator {
	root := c.Root()
	if !root.Valid() {
		return &HoverCoordinator{}
	}
	coord := ui.Local(root, "studio-hover-coord", func() HoverCoordinator {
		return HoverCoordinator{frameCommitted: true}
	})
	if !root.Changed() {
		root.SetChanged()
		now := FrameNow(c)
		if coord.frameCommitted {
			if coord.initialized {
				if coord.passShown {
					coord.lastShownAt = now
					coord.lastShownGroupID = coord.passGroupID
				}
				coord.prevShown, coord.prevAnchorID, coord.prevGroupID = coord.passShown, coord.passAnchorID, coord.passGroupID
				coord.prevRect, coord.prevText = coord.passRect, coord.passText
				coord.prevSuppressed, coord.prevSuppressedCount = coord.suppressed, coord.suppressedCount
				if !coord.anyHoverInPass {
					coord.hoverID, coord.hoverGroupID = 0, 0
				}
				if !coord.anyFocusInPass {
					coord.focusID = 0
				}
				if coord.dismissedID != 0 && coord.dismissedID != coord.hoverID &&
					coord.dismissedID != coord.focusID && !coord.isSuppressed(coord.dismissedID) {
					coord.dismissedID = 0
				}
			}
			coord.initialized, coord.frameCommitted = true, false
			px, py, inWin := root.PointerPosition()
			coord.recordPointer(px, py, inWin, now)
			if coord.touchID != 0 && root.Pressed() {
				coord.touchID = 0
			}
		}
		coord.passShown, coord.passAnchorID, coord.passGroupID = false, 0, 0
		coord.passRect, coord.passText = ui.Rect{}, ""
		coord.anyHoverInPass, coord.anyFocusInPass = false, false
		coord.groupDepth, coord.suppressedCount = 0, 0

		ui.Overlay(c, func() {
			ui.Box(c.Key("studio-hover-frame-end")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().
				Draw(func(*ui.Painter, ui.Rect) {
					coord.frameCommitted = true
				})
		})
	}
	return coord
}

func (h *HoverCoordinator) recordPointer(px, py float32, inWin bool, now time.Time) {
	if !inWin {
		h.inWin = false
		h.hadPointer = false
		h.sampleCount = 0
		h.slowSince = time.Time{}
		return
	}
	moved := h.hadPointer && (px != h.px || py != h.py)
	h.px, h.py, h.inWin = px, py, true
	if !h.hadPointer {
		h.hadPointer = true
		h.samples[0] = pointerSample{x: px, y: py, at: now}
		h.sampleCount = 1
		h.slowSince = now
		return
	}
	if moved {
		h.lastPointerMoveAt = now
		if h.sampleCount == len(h.samples) {
			copy(h.samples[:], h.samples[1:])
			h.sampleCount--
		}
		h.samples[h.sampleCount] = pointerSample{x: px, y: py, at: now}
		h.sampleCount++
	}
	cutoff := now.Add(-PointerVelocityWindow)
	keepFrom := 0
	for keepFrom+1 < h.sampleCount && h.samples[keepFrom+1].at.Before(cutoff) {
		keepFrom++
	}
	if keepFrom > 0 {
		copy(h.samples[:], h.samples[keepFrom:h.sampleCount])
		h.sampleCount -= keepFrom
	}
	if h.speedPxPerMs(now) > PointerFastThresholdPxPerMs {
		h.slowSince = time.Time{}
	} else if h.slowSince.IsZero() {
		h.slowSince = now
	}
}

func (h *HoverCoordinator) speedPxPerMs(now time.Time) float64 {
	if !h.inWin || h.sampleCount == 0 {
		return 0
	}
	cutoff := now.Add(-PointerVelocityWindow)
	var dist float64
	prevX, prevY := h.samples[0].x, h.samples[0].y
	prevAt := h.samples[0].at
	for i := 1; i < h.sampleCount; i++ {
		cur := h.samples[i]
		if cur.at.After(cutoff) {
			dx := float64(cur.x - prevX)
			dy := float64(cur.y - prevY)
			seg := math.Hypot(dx, dy)
			if prevAt.Before(cutoff) && cur.at.After(prevAt) {
				frac := float64(cur.at.Sub(cutoff)) / float64(cur.at.Sub(prevAt))
				seg *= math.Max(0, math.Min(1, frac))
			}
			dist += seg
		}
		prevX, prevY, prevAt = cur.x, cur.y, cur.at
	}
	return dist / float64(PointerVelocityWindow.Milliseconds())
}

func (h *HoverCoordinator) Pointer() (x, y float32, inWin bool) {
	return h.px, h.py, h.inWin
}

func (h *HoverCoordinator) PointerInRect(r ui.Rect) bool {
	return h.inWin && PointInRect(h.px, h.py, r)
}

func (h *HoverCoordinator) IsFast(c *ui.Context, now time.Time) bool {
	if h.speedPxPerMs(now) <= PointerFastThresholdPxPerMs {
		return false
	}
	if !h.lastPointerMoveAt.IsZero() {
		if rem := PointerVelocityWindow - now.Sub(h.lastPointerMoveAt); rem > 0 {
			c.After(rem + time.Millisecond)
		} else {
			c.After(16 * time.Millisecond)
		}
	}
	return true
}

func (h *HoverCoordinator) currentGroup() uint64 {
	if h.groupDepth <= 0 {
		return 0
	}
	return h.groupStack[h.groupDepth-1]
}

func (h *HoverCoordinator) suppress(id uint64) {
	if id == 0 {
		return
	}
	h.dismissedID = id
	if h.suppressedCount < len(h.suppressed) {
		h.suppressed[h.suppressedCount] = id
		h.suppressedCount++
	}
}

func (h *HoverCoordinator) isSuppressed(id uint64) bool {
	for i := 0; i < h.suppressedCount; i++ {
		if h.suppressed[i] == id {
			return true
		}
	}
	for i := 0; i < h.prevSuppressedCount; i++ {
		if h.prevSuppressed[i] == id {
			return true
		}
	}
	return false
}

func SuppressTooltipFor(c *ui.Context, anchor ui.Element) {
	if !anchor.Valid() {
		return
	}
	SyncHoverCoordinator(c).suppress(anchor.ID())
}

func TooltipGroup(c *ui.Context, container ui.Element, children func()) ui.Element {
	if !container.Valid() {
		if children != nil {
			children()
		}
		return container
	}
	coord := SyncHoverCoordinator(c)
	groupID := container.ID()
	pushed := false
	if coord.groupDepth < len(coord.groupStack) {
		coord.groupStack[coord.groupDepth] = groupID
		coord.groupDepth++
		pushed = true
	}
	container.Children(children)
	if pushed {
		coord.groupDepth--
	}

	groupHovered := container.Hovered() || (coord.inWin && PointInRect(coord.px, coord.py, container.Bounds()))
	if !coord.passShown && groupHovered && coord.prevShown && coord.prevGroupID == groupID &&
		coord.dismissedID == 0 && coord.prevText != "" && coord.prevRect.W > 0 {
		r, txt := coord.prevRect, coord.prevText
		coord.passShown, coord.passAnchorID, coord.passGroupID = true, coord.prevAnchorID, groupID
		coord.passRect, coord.passText = r, txt
		ui.Overlay(c, func() {
			phantom := ui.Box(c.Key("studio-label-phantom")).Absolute().Left(r.X).Top(r.Y).Size(r.W, r.H).PassThrough()
			renderLabelTipOverlayNode(c, coord, phantom, coord.prevAnchorID, txt)
		})
	}
	return container
}

func Tooltip(c *ui.Context, anchor ui.Element, text string) ui.Element {
	if text == "" || !anchor.Valid() {
		return ui.Element{}
	}
	anchor.Description(text)
	return TooltipVisual(c, anchor, text)
}

func TooltipVisual(c *ui.Context, anchor ui.Element, text string) ui.Element {
	if text == "" || !anchor.Valid() {
		return ui.Element{}
	}
	coord := SyncHoverCoordinator(c)
	now := FrameNow(c)
	id := anchor.ID()
	groupID := coord.currentGroup()

	disabled := anchor.IsDisabled()
	hovered := anchor.Hovered()
	if !hovered && disabled && coord.inWin && coord.suppressedCount == 0 && coord.prevSuppressedCount == 0 {
		hovered = PointInRect(coord.px, coord.py, anchor.Bounds())
	}
	focused := anchor.FocusVisible()

	if !disabled && anchor.LongPressed() {
		coord.touchID = id
	}
	if anchor.Pressed() || anchor.Clicked() || coord.isSuppressed(id) {
		coord.dismissedID = id
		if coord.touchID == id {
			coord.touchID = 0
		}
	}

	if hovered {
		coord.anyHoverInPass = true
		if coord.hoverID != id {
			coord.hoverID = id
			coord.hoverGroupID = groupID
			coord.hoverSince = now
		}
	}
	if focused {
		coord.anyFocusInPass = true
		if coord.focusID != id {
			coord.focusID = id
			coord.focusSince = now
		}
	}

	if coord.passShown || coord.dismissedID == id {
		return ui.Element{}
	}

	showByTouch := coord.touchID == id
	showByFocus := focused && (coord.lastPointerMoveAt.IsZero() || !coord.lastPointerMoveAt.After(coord.focusSince))
	showByHover := false
	if hovered && coord.hoverID == id {
		warm := coord.prevShown || (!coord.lastShownAt.IsZero() && now.Sub(coord.lastShownAt) <= LabelWarmWindow)
		if warm {
			showByHover = true
		} else if wait := LabelOpenDelay - now.Sub(coord.hoverSince); wait > 0 {
			c.After(wait)
		} else if !coord.IsFast(c, now) {
			showByHover = true
		}
	}

	if !showByTouch && !showByFocus && !showByHover {
		return ui.Element{}
	}

	coord.passShown = true
	coord.passAnchorID = id
	coord.passGroupID = groupID
	coord.passRect = anchor.Bounds()
	coord.passText = text

	var tip ui.Element
	ui.Overlay(c, func() {
		tip = renderLabelTipOverlayNode(c, coord, anchor, id, text)
	})
	return tip
}

func renderLabelTipOverlayNode(c *ui.Context, coord *HoverCoordinator, target ui.Element, anchorID uint64, text string) ui.Element {
	t := TokensOf(c)
	theme := c.Theme()
	reduced := c.Preferences().ReduceMotion
	tr := TooltipTransition(c, reduced)
	tip := ui.Box(c.Key("studio-label-tip")).Lang(ContextLocale(c)).Absolute().PassThrough().Role(ui.RoleTooltip).
		MaxWidth(theme.Space(80)).
		Padding(theme.Space(1.25), theme.Space(2)).
		Radius(t.Radius.Control).
		Background(t.Color.FgPrimary).
		TextColor(t.Color.Surface).
		Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, .18)).
		AttachTo(target, ui.AnchorTop, ui.AnchorBottom).
		AttachEdgeMargin(t.Density.Row).
		Margin(0, 0, theme.Space(1.5), 0).
		Transition(tr)
	tip.Children(func() {
		ui.Text(c, text).FontSize(t.Type.Caption).TextColor(t.Color.Surface)
	})
	if tip.OverlayShortcut(0, ui.KeyEscape) {
		coord.dismissedID = anchorID
		coord.touchID = 0
	}
	TooltipEntrance(c, tip)
	return tip
}

func TooltipIfTruncated(c *ui.Context, el ui.Element, displayedText, fullText string, fontSize float32, bold bool) {
	if fullText == "" || !el.Valid() {
		return
	}
	cutOff := !strings.Contains(displayedText, fullText)
	if !cutOff {
		availW := el.LayoutBounds().W
		if availW <= 0 {
			availW = el.Bounds().W
		}
		if availW > 0 {
			span := ui.Span{Text: displayedText, Size: fontSize}
			if bold {
				span.Weight = 700
			}
			natW, _ := c.MeasureText(0, span)
			cutOff = natW > availW+1
		}
	}
	if !cutOff {
		return
	}
	el.Focusable().Label(fullText)
	if el.LongPressed() {
		SyncHoverCoordinator(c).touchID = el.ID()
	}
	Tooltip(c, el, fullText)
}

func WithDisabledTooltip(c *ui.Context, tip string, render func() ui.Element) ui.Element {
	if tip == "" {
		return render()
	}
	var ctrl ui.Element
	wrap := ui.Row(c)
	wrap.Children(func() {
		ctrl = render()
	})
	if ctrl.Valid() && ctrl.IsDisabled() {
		ctrl.Description(tip)
		wrap.Role(ui.RoleGroup).Radius(TokensOf(c).Radius.Control).Label(tip).Focusable()
		Tooltip(c, wrap, tip)
	} else {
		Tooltip(c, ctrl, tip)
	}
	return ctrl
}
