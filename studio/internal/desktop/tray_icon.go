package desktop

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"sync"

	"github.com/egoist/mygo"
)

const (
	trayIconSize          = 64
	trayMenuDotSize       = 32
	trayBadgeCenterX      = 52.0
	trayBadgeCenterY      = 52.0
	trayBadgeInnerRadius  = 8.5
	trayBadgeOuterRadius  = 12.5
	traySupersampleFactor = 4
)

// TrayBadge represents the semantic status dot rendered on the tray icon.
type TrayBadge uint8

const (
	TrayBadgeNone TrayBadge = iota
	TrayBadgeSuccess
	TrayBadgeWarning
	TrayBadgeDanger
	TrayBadgeActive
)

var (
	trayInkTemplate = color.RGBA{R: 0, G: 0, B: 0, A: 255}
	trayInkDarkBar  = color.RGBA{R: 248, G: 250, B: 252, A: 255}
	trayInkLightBar = color.RGBA{R: 17, G: 24, B: 39, A: 255}

	trayColorSuccess = color.RGBA{R: 34, G: 197, B: 94, A: 255}
	trayColorWarning = color.RGBA{R: 245, G: 158, B: 11, A: 255}
	trayColorDanger  = color.RGBA{R: 239, G: 68, B: 68, A: 255}
	trayColorActive  = color.RGBA{R: 59, G: 130, B: 246, A: 255}
)

type trayIconCacheKey struct {
	badge TrayBadge
	dark  bool
}

type trayIconSet struct {
	mu    sync.Mutex
	cache map[trayIconCacheKey][]byte
}

func newTrayIconSet() *trayIconSet {
	return &trayIconSet{cache: make(map[trayIconCacheKey][]byte)}
}

func trayBadgeForStatus(status TrayEngineStatus) TrayBadge {
	if status.ExitedCount > 0 {
		return TrayBadgeDanger
	}
	switch status.State {
	case TrayEngineFailed, TrayEngineOrphaned:
		return TrayBadgeDanger
	case TrayEngineStarting, TrayEngineStopping:
		return TrayBadgeWarning
	case TrayEngineRunning:
		return TrayBadgeSuccess
	}
	if status.HasActive() {
		return TrayBadgeActive
	}
	return TrayBadgeNone
}

func trayBadgeDotColor(badge TrayBadge) color.RGBA {
	switch badge {
	case TrayBadgeSuccess:
		return trayColorSuccess
	case TrayBadgeWarning:
		return trayColorWarning
	case TrayBadgeDanger:
		return trayColorDanger
	default:
		return trayColorActive
	}
}

func (s *trayIconSet) forStatus(status TrayEngineStatus, dark bool) ([]byte, bool) {
	badge := trayBadgeForStatus(status)
	if badge == TrayBadgeNone {
		return s.pngFor(TrayBadgeNone, false), true
	}
	return s.pngFor(badge, dark), false
}

func (s *trayIconSet) pngFor(badge TrayBadge, dark bool) []byte {
	if badge == TrayBadgeNone {
		dark = false
	}
	key := trayIconCacheKey{badge: badge, dark: dark}
	s.mu.Lock()
	defer s.mu.Unlock()
	if encoded, ok := s.cache[key]; ok {
		return encoded
	}
	encoded := renderTrayMarkPNG(badge, dark)
	s.cache[key] = encoded
	return encoded
}

func renderTrayMarkPNG(badge TrayBadge, dark bool) []byte {
	rgba := image.NewRGBA(image.Rect(0, 0, trayIconSize, trayIconSize))
	ink := trayInkTemplate
	if badge != TrayBadgeNone {
		if dark {
			ink = trayInkDarkBar
		} else {
			ink = trayInkLightBar
		}
	}
	drawTrayIYMark(rgba, ink)
	if badge != TrayBadgeNone {
		punchTrayCircle(rgba, trayBadgeCenterX, trayBadgeCenterY, trayBadgeOuterRadius)
		drawTrayCircle(rgba, trayBadgeCenterX, trayBadgeCenterY, trayBadgeInnerRadius, trayBadgeDotColor(badge))
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, rgba); err != nil {
		return nil
	}
	return buf.Bytes()
}

func drawTrayIYMark(dst *image.RGBA, ink color.RGBA) {
	const samples = traySupersampleFactor * traySupersampleFactor
	bounds := dst.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			covered := 0
			for sy := 0; sy < traySupersampleFactor; sy++ {
				py := float64(y) + (float64(sy)+0.5)/traySupersampleFactor
				for sx := 0; sx < traySupersampleFactor; sx++ {
					px := float64(x) + (float64(sx)+0.5)/traySupersampleFactor
					if sampleIYMark(px, py) {
						covered++
					}
				}
			}
			if covered == 0 {
				continue
			}
			dst.SetRGBA(x, y, premultiplyRGBA(ink, covered, samples))
		}
	}
}

func sampleIYMark(px, py float64) bool {
	if py < 8.0 || py > 56.0 || px < 7.0 || px > 60.0 {
		return false
	}
	// Left vertical ruler bar "I" with 2 crisp horizontal tick cutouts on its right edge.
	if sdRoundedBox(px, py, 7.0, 8.0, 20.0, 56.0, 2.4) <= 0 {
		inUpperTick := px >= 13.0 && py >= 20.5 && py <= 25.0
		inLowerTick := px >= 13.0 && py >= 37.0 && py <= 41.5
		if !inUpperTick && !inLowerTick {
			return true
		}
	}
	// Right geometric "Y" fork clipped cleanly to the top/bottom cap lines.
	if sdRoundedBox(px, py, 24.0, 8.0, 60.0, 56.0, 2.0) > 0 {
		return false
	}
	if sdRoundedBox(px, py, 36.5, 31.0, 48.5, 56.0, 2.4) <= 0 {
		return true
	}
	if sdSegment(px, py, 30.5, 11.5, 42.5, 33.5) <= 5.6 {
		return true
	}
	return sdSegment(px, py, 54.5, 11.5, 42.5, 33.5) <= 5.6
}

func sdRoundedBox(px, py, x0, y0, x1, y1, r float64) float64 {
	cx := (x0 + x1) * 0.5
	cy := (y0 + y1) * 0.5
	hx := (x1-x0)*0.5 - r
	hy := (y1-y0)*0.5 - r
	dx := math.Abs(px-cx) - hx
	dy := math.Abs(py-cy) - hy
	ox := math.Max(dx, 0)
	oy := math.Max(dy, 0)
	return math.Hypot(ox, oy) + math.Min(math.Max(dx, dy), 0) - r
}

func sdSegment(px, py, ax, ay, bx, by float64) float64 {
	vx, vy := bx-ax, by-ay
	wx, wy := px-ax, py-ay
	t := (wx*vx + wy*vy) / (vx*vx + vy*vy)
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return math.Hypot(px-(ax+t*vx), py-(ay+t*vy))
}

func punchTrayCircle(icon *image.RGBA, cx, cy, radius float64) {
	const samples = traySupersampleFactor * traySupersampleFactor
	bounds := circleBounds(icon.Bounds(), cx, cy, radius)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			covered := circleCoverage(x, y, cx, cy, radius)
			if covered == 0 {
				continue
			}
			keep := samples - covered
			if keep <= 0 {
				icon.SetRGBA(x, y, color.RGBA{})
				continue
			}
			cur := icon.RGBAAt(x, y)
			if cur.A == 0 {
				continue
			}
			icon.SetRGBA(x, y, color.RGBA{
				R: uint8((int(cur.R)*keep + samples/2) / samples),
				G: uint8((int(cur.G)*keep + samples/2) / samples),
				B: uint8((int(cur.B)*keep + samples/2) / samples),
				A: uint8((int(cur.A)*keep + samples/2) / samples),
			})
		}
	}
}

func drawTrayCircle(icon *image.RGBA, cx, cy, radius float64, fill color.RGBA) {
	const samples = traySupersampleFactor * traySupersampleFactor
	bounds := circleBounds(icon.Bounds(), cx, cy, radius)
	if bounds.Empty() {
		return
	}
	mask := image.NewAlpha(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			covered := circleCoverage(x, y, cx, cy, radius)
			mask.SetAlpha(x, y, color.Alpha{A: uint8((covered*255 + samples/2) / samples)})
		}
	}
	draw.DrawMask(icon, bounds, image.NewUniform(fill), image.Point{}, mask, bounds.Min, draw.Over)
}

func circleBounds(clip image.Rectangle, cx, cy, radius float64) image.Rectangle {
	return image.Rect(int(cx-radius)-1, int(cy-radius)-1, int(cx+radius)+2, int(cy+radius)+2).Intersect(clip)
}

func circleCoverage(x, y int, cx, cy, radius float64) int {
	r2 := radius * radius
	covered := 0
	for sy := 0; sy < traySupersampleFactor; sy++ {
		py := float64(y) + (float64(sy)+0.5)/traySupersampleFactor
		dy := py - cy
		for sx := 0; sx < traySupersampleFactor; sx++ {
			px := float64(x) + (float64(sx)+0.5)/traySupersampleFactor
			dx := px - cx
			if dx*dx+dy*dy <= r2 {
				covered++
			}
		}
	}
	return covered
}

func premultiplyRGBA(ink color.RGBA, num, den int) color.RGBA {
	a := (int(ink.A)*num + den/2) / den
	return color.RGBA{
		R: uint8((int(ink.R)*a + 127) / 255),
		G: uint8((int(ink.G)*a + 127) / 255),
		B: uint8((int(ink.B)*a + 127) / 255),
		A: uint8(a),
	}
}

var (
	menuDotMu    sync.Mutex
	menuDotCache = make(map[color.RGBA]*mygo.MenuIcon)
)

func trayMenuDotIcon(fill color.RGBA) *mygo.MenuIcon {
	menuDotMu.Lock()
	defer menuDotMu.Unlock()
	if cached, ok := menuDotCache[fill]; ok {
		return cached
	}
	rgba := image.NewRGBA(image.Rect(0, 0, trayMenuDotSize, trayMenuDotSize))
	center := float64(trayMenuDotSize) * 0.5
	drawTrayCircle(rgba, center, center, 10.0, fill)
	var buf bytes.Buffer
	if err := png.Encode(&buf, rgba); err != nil {
		return nil
	}
	icon, err := mygo.NewMenuIcon(buf.Bytes(), false)
	if err != nil {
		return nil
	}
	menuDotCache[fill] = icon
	return icon
}
