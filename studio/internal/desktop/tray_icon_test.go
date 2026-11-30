package desktop

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"
)

func decodeTrayPNG(t *testing.T, raw []byte) image.Image {
	t.Helper()
	if len(raw) == 0 {
		t.Fatal("expected non-empty PNG bytes")
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode tray PNG: %v", err)
	}
	return img
}

func pixelNRGBA(img image.Image, x, y int) color.NRGBA {
	return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
}

func TestTrayIconIdleTemplate64PNG(t *testing.T) {
	icons := newTrayIconSet()
	raw, isTemplate := icons.forStatus(TrayEngineStatus{State: TrayEngineIdle}, false)
	if !isTemplate {
		t.Fatal("idle tray icon should set template=true")
	}
	img := decodeTrayPNG(t, raw)
	bounds := img.Bounds()
	if bounds.Dx() != 64 || bounds.Dy() != 64 {
		t.Fatalf("tray icon size = %dx%d, want 64x64", bounds.Dx(), bounds.Dy())
	}

	// All four outer corners must be completely transparent.
	for _, pt := range [][2]int{{0, 0}, {63, 0}, {0, 63}, {63, 63}} {
		if got := pixelNRGBA(img, pt[0], pt[1]); got.A != 0 {
			t.Fatalf("corner (%d,%d) alpha = %d, want 0", pt[0], pt[1], got.A)
		}
	}

	// Left ruler spine uses black ink for template tinting; the 2 horizontal ticks are cut out cleanly.
	spine := pixelNRGBA(img, 10, 14)
	if spine != (color.NRGBA{R: 0, G: 0, B: 0, A: 255}) {
		t.Fatalf("left I spine pixel = %+v, want opaque black", spine)
	}
	for _, tick := range [][2]int{{17, 23}, {17, 39}} {
		if got := pixelNRGBA(img, tick[0], tick[1]); got.A != 0 {
			t.Fatalf("ruler tick cutout (%d,%d) alpha = %d, want 0", tick[0], tick[1], got.A)
		}
	}

	// Right Y fork arms and stem are opaque, while the upper V-notch is open.
	for _, pt := range [][2]int{{31, 14}, {54, 14}, {42, 45}, {42, 52}} {
		if got := pixelNRGBA(img, pt[0], pt[1]); got.A != 255 {
			t.Fatalf("Y glyph pixel (%d,%d) alpha = %d, want 255", pt[0], pt[1], got.A)
		}
	}
	if notch := pixelNRGBA(img, 42, 12); notch.A != 0 {
		t.Fatalf("Y upper V-notch alpha = %d, want 0", notch.A)
	}
}

func TestTrayIconBadgedKnockoutAndThemeInk(t *testing.T) {
	icons := newTrayIconSet()
	cases := []struct {
		name      string
		status    TrayEngineStatus
		wantColor color.NRGBA
	}{
		{
			name:      "running_green",
			status:    TrayEngineStatus{State: TrayEngineRunning, ActiveCount: 1},
			wantColor: color.NRGBA{R: 34, G: 197, B: 94, A: 255},
		},
		{
			name:      "starting_amber",
			status:    TrayEngineStatus{State: TrayEngineStarting, ActiveCount: 1},
			wantColor: color.NRGBA{R: 245, G: 158, B: 11, A: 255},
		},
		{
			name:      "failed_red",
			status:    TrayEngineStatus{State: TrayEngineFailed},
			wantColor: color.NRGBA{R: 239, G: 68, B: 68, A: 255},
		},
		{
			name:      "exited_alert_red",
			status:    TrayEngineStatus{State: TrayEngineIdle, ExitedCount: 2},
			wantColor: color.NRGBA{R: 239, G: 68, B: 68, A: 255},
		},
		{
			name: "background_active_blue",
			status: TrayEngineStatus{
				State:     TrayEngineIdle,
				Downloads: TrayDownloadSummary{ActiveCount: 1, ProgressPct: 45},
			},
			wantColor: color.NRGBA{R: 59, G: 130, B: 246, A: 255},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lightRaw, lightTemplate := icons.forStatus(tc.status, false)
			darkRaw, darkTemplate := icons.forStatus(tc.status, true)
			if lightTemplate || darkTemplate {
				t.Fatal("badged tray icons must set template=false")
			}
			lightImg := decodeTrayPNG(t, lightRaw)
			darkImg := decodeTrayPNG(t, darkRaw)

			// Foreground ink switches between dark slate on light bar and crisp white on dark bar.
			if got := pixelNRGBA(lightImg, 10, 14); got != (color.NRGBA{R: 17, G: 24, B: 39, A: 255}) {
				t.Fatalf("light-bar foreground ink = %+v, want RGB(17,24,39)", got)
			}
			if got := pixelNRGBA(darkImg, 10, 14); got != (color.NRGBA{R: 248, G: 250, B: 252, A: 255}) {
				t.Fatalf("dark-bar foreground ink = %+v, want RGB(248,250,252)", got)
			}

			// Badge dot center matches exact semantic color.
			if got := pixelNRGBA(darkImg, 52, 52); got != tc.wantColor {
				t.Fatalf("badge center color = %+v, want %+v", got, tc.wantColor)
			}

			// Transparent knockout ring between Y stem and badge dot must be erased to Alpha == 0 (no white halo).
			if knockedOutStem := pixelNRGBA(darkImg, 42, 52); knockedOutStem.A != 0 {
				t.Fatalf("knockout gap over Y stem (42,52) = %+v, want Alpha == 0", knockedOutStem)
			}
			const ringRadius = (trayBadgeInnerRadius + trayBadgeOuterRadius) * 0.5
			for deg := 0; deg < 360; deg += 45 {
				rad := float64(deg) * math.Pi / 180
				rx := int(math.Floor(trayBadgeCenterX + math.Cos(rad)*ringRadius))
				ry := int(math.Floor(trayBadgeCenterY + math.Sin(rad)*ringRadius))
				dx := (float64(rx) + 0.5) - trayBadgeCenterX
				dy := (float64(ry) + 0.5) - trayBadgeCenterY
				dist := math.Hypot(dx, dy)
				if dist <= trayBadgeInnerRadius+0.8 || dist >= trayBadgeOuterRadius-0.8 {
					continue
				}
				if got := pixelNRGBA(darkImg, rx, ry); got.A != 0 {
					t.Fatalf("knockout ring pixel (%d,%d) at dist=%.2f has %+v, want Alpha == 0", rx, ry, dist, got)
				}
			}
		})
	}
}
