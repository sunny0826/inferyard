package desktop

import (
	"strings"
	"unicode"
	"unicode/utf16"

	"inferyard/studio/internal/l10n"
)

const (
	trayMenuMaxGraphemes = 36
	trayTooltipMaxUTF16  = 124
)

func isTrayRegionalIndicator(r rune) bool {
	return r >= 0x1F1E6 && r <= 0x1F1FF
}

func isTrayEmojiVariationOrTone(r rune) bool {
	return (r >= 0xFE00 && r <= 0xFE0F) ||
		(r >= 0xE0100 && r <= 0xE01EF) ||
		(r >= 0x1F3FB && r <= 0x1F3FF)
}

func isTrayGraphemeExtender(r rune) bool {
	if r == 0x200D || r == 0x20E3 || isTrayEmojiVariationOrTone(r) {
		return true
	}
	return unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || unicode.Is(unicode.Me, r)
}

const (
	hangulNone uint8 = iota
	hangulL
	hangulV
	hangulT
	hangulLV
	hangulLVT
)

var trayHangulRanges = [...]struct {
	lo, hi rune
	cls    uint8
}{
	{0x1100, 0x115F, hangulL},
	{0xA960, 0xA97C, hangulL},
	{0x1160, 0x11A7, hangulV},
	{0xD7B0, 0xD7C6, hangulV},
	{0x11A8, 0x11FF, hangulT},
	{0xD7CB, 0xD7FB, hangulT},
}

func trayHangulClass(r rune) uint8 {
	if r >= 0xAC00 && r <= 0xD7A3 {
		if (r-0xAC00)%28 == 0 {
			return hangulLV
		}
		return hangulLVT
	}
	for _, rng := range trayHangulRanges {
		if r >= rng.lo && r <= rng.hi {
			return rng.cls
		}
	}
	return hangulNone
}

func isTrayHangulJoin(prev, r rune) bool {
	p, cur := trayHangulClass(prev), trayHangulClass(r)
	switch p {
	case hangulL:
		return cur == hangulL || cur == hangulV || cur == hangulLV || cur == hangulLVT
	case hangulLV, hangulV:
		return cur == hangulV || cur == hangulT
	case hangulLVT, hangulT:
		return cur == hangulT
	default:
		return false
	}
}

func shouldJoinTrayGrapheme(prev, r rune, riRun *int) bool {
	switch {
	case prev == '\r' && r == '\n':
		return true
	case prev == 0x200D || isTrayGraphemeExtender(r) || isTrayHangulJoin(prev, r):
		return true
	case isTrayRegionalIndicator(r) && *riRun%2 == 1:
		*riRun++
		return true
	default:
		if isTrayRegionalIndicator(r) {
			*riRun = 1
		} else {
			*riRun = 0
		}
		return false
	}
}

func trayGraphemeOffsets(s string) []int {
	if s == "" {
		return []int{0}
	}
	offsets := []int{0}
	var prev rune
	hasPrev, riRun := false, 0
	for bi, r := range s {
		if !hasPrev {
			prev, hasPrev = r, true
			if isTrayRegionalIndicator(r) {
				riRun = 1
			}
			continue
		}
		if !shouldJoinTrayGrapheme(prev, r, &riRun) {
			offsets = append(offsets, bi)
		}
		prev = r
	}
	offsets = append(offsets, len(s))
	return offsets
}

func trayMiddleTruncate(s string, maxGraphemes int) string {
	s = strings.TrimSpace(s)
	if s == "" || maxGraphemes <= 2 {
		return s
	}
	offsets := trayGraphemeOffsets(s)
	n := len(offsets) - 1
	if n <= maxGraphemes {
		return s
	}
	keep := maxGraphemes - 1
	tail := max(1, (keep*55+50)/100)
	head := max(1, keep-tail)
	if head+tail >= n {
		return s
	}
	left := strings.TrimRightFunc(s[:offsets[head]], unicode.IsSpace)
	right := strings.TrimLeftFunc(s[offsets[n-tail]:], unicode.IsSpace)
	return left + "…" + right
}

func trayUTF16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func trayMiddleTruncateUTF16(s string, maxUTF16 int) string {
	s = strings.TrimSpace(s)
	if s == "" || trayUTF16Len(s) <= maxUTF16 {
		return s
	}
	if maxUTF16 <= 2 {
		return "…"
	}
	offsets := trayGraphemeOffsets(s)
	n := len(offsets) - 1
	best := "…"
	lo, hi := 1, n-1
	for lo <= hi {
		keep := (lo + hi) / 2
		tail := max(1, (keep*55+50)/100)
		head := max(0, keep-tail)
		if head+tail >= n {
			hi = keep - 1
			continue
		}
		cand := strings.TrimRightFunc(s[:offsets[head]], unicode.IsSpace) + "…" + strings.TrimLeftFunc(s[offsets[n-tail]:], unicode.IsSpace)
		if trayUTF16Len(cand) <= maxUTF16 {
			best = cand
			lo = keep + 1
		} else {
			hi = keep - 1
		}
	}
	return best
}

func trayClampTooltipUTF16(s string, maxUTF16 int) string {
	if maxUTF16 <= 1 || trayUTF16Len(s) <= maxUTF16 {
		return s
	}
	offsets := trayGraphemeOffsets(s)
	n := len(offsets) - 1
	best := "…"
	lo, hi := 0, n
	for lo < hi {
		mid := (lo + hi + 1) / 2
		cand := strings.TrimRightFunc(s[:offsets[mid]], unicode.IsSpace) + "…"
		if trayUTF16Len(cand) <= maxUTF16 {
			lo, best = mid, cand
		} else {
			hi = mid - 1
		}
	}
	return best
}

func trayToolTip(status TrayEngineStatus) string {
	app := l10n.TR("app.name")
	if !status.HasActive() {
		return l10n.TRf("tray.tooltip.idle", "app", app)
	}
	extra := trayTooltipExtraLines(status)
	extraUTF16 := 0
	for _, line := range extra {
		extraUTF16 += 1 + trayUTF16Len(line)
	}
	primary := trayTooltipPrimaryLine(status, app, extraUTF16)
	lines := append([]string{primary}, extra...)
	return trayClampTooltipUTF16(strings.Join(lines, "\n"), trayTooltipMaxUTF16)
}

func trayTooltipExtraLines(status TrayEngineStatus) []string {
	extra := make([]string, 0, 4)
	if status.ExitedCount > 0 && len(status.Services) > 0 {
		extra = append(extra, l10n.TRf("tray.tooltip.exited_line", "count", status.ExitedCount))
	}
	if status.Benchmarks.ActiveCount() > 0 {
		extra = append(extra, l10n.TRf("tray.tooltip.benchmarks", "summary", trayBenchmarkSubtitle(status.Benchmarks)))
	}
	if status.Downloads.ActiveCount > 0 {
		if status.Downloads.ProgressPct >= 0 {
			extra = append(extra, l10n.TRf("tray.tooltip.downloads_pct", "count", status.Downloads.ActiveCount, "pct", status.Downloads.ProgressPct))
		} else {
			extra = append(extra, l10n.TRf("tray.tooltip.downloads", "count", status.Downloads.ActiveCount))
		}
	}
	if tunnelTip := trayTunnelTooltip(status.Tunnels); tunnelTip != "" {
		extra = append(extra, tunnelTip)
	}
	return extra
}

func trayTooltipPrimaryLine(status TrayEngineStatus, app string, extraUTF16 int) string {
	switch {
	case len(status.Services) == 1:
		return trayTooltipSingleServiceLine(status.Services[0], app, extraUTF16)
	case len(status.Services) > 1 || (status.State != "" && status.State != TrayEngineIdle):
		if status.ActiveCount > 0 {
			return l10n.TRf("tray.tooltip.multiple", "app", app, "state", trayStateLabel(status.State), "count", status.ActiveCount)
		}
		return l10n.TRf("tray.tooltip.state_only", "app", app, "state", trayStateLabel(status.State))
	case status.ExitedCount > 0:
		return l10n.TRf("tray.tooltip.exited", "app", app, "count", status.ExitedCount)
	default:
		return app
	}
}

func trayTooltipSingleServiceLine(service TrayServiceSummary, app string, extraUTF16 int) string {
	model := strings.TrimSpace(service.ModelName)
	if model == "" {
		model = app
	}
	port := trayServicePort(service)
	formatPrimary := func(name string) string {
		if port != "" {
			return l10n.TRf("tray.tooltip.single", "app", app, "state", trayStateLabel(service.State), "model", name, "port", port)
		}
		return l10n.TRf("tray.tooltip.single_no_port", "app", app, "state", trayStateLabel(service.State), "model", name)
	}
	overhead := trayUTF16Len(formatPrimary(""))
	modelBudget := trayTooltipMaxUTF16 - extraUTF16 - overhead
	if trayUTF16Len(model) > modelBudget {
		if modelBudget >= 8 {
			model = trayMiddleTruncateUTF16(model, modelBudget)
		} else {
			model = trayMiddleTruncate(model, 16)
		}
	}
	return formatPrimary(model)
}
