package desktop

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/egoist/mygo"
	"inferyard/studio/internal/l10n"
)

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
			if r >= 0x1F1E6 && r <= 0x1F1FF {
				riRun = 1
			}
			continue
		}
		join := false
		switch {
		case prev == '\r' && r == '\n':
			join = true
		case prev == 0x200D: // ZWJ links following emoji
			join = true
		case r == 0x200D || r == 0x20E3 || (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0xE0100 && r <= 0xE01EF) || (r >= 0x1F3FB && r <= 0x1F3FF):
			join = true
		case unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || unicode.Is(unicode.Me, r):
			join = true
		case r >= 0x1F1E6 && r <= 0x1F1FF && riRun%2 == 1:
			join = true
			riRun++
		default:
			if r >= 0x1F1E6 && r <= 0x1F1FF {
				riRun = 1
			} else {
				riRun = 0
			}
		}
		if !join {
			offsets = append(offsets, bi)
		}
		prev = r
	}
	offsets = append(offsets, len(s))
	return offsets
}

const (
	trayMenuMaxGraphemes = 36
	trayTooltipMaxUTF16  = 124
)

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

func buildTrayMenu(status TrayEngineStatus, onShow, onQuit func()) *mygo.Menu {
	items := make([]*mygo.MenuItem, 0, 8)
	if !status.HasActive() {
		items = append(items, &mygo.MenuItem{
			Label:    l10n.TRf("tray.tooltip.idle", "app", l10n.TR("app.name")),
			Disabled: true,
		})
	} else {
		if status.ExitedCount > 0 {
			items = append(items, buildTrayExitedItem(status))
		}
		for _, service := range status.Services {
			items = append(items, buildTrayServiceItem(service))
		}
		items = appendTrayBackgroundItems(items, status)
		items = appendTrayTunnelItems(items, status.Tunnels)
	}
	items = append(items,
		mygo.Separator(),
		&mygo.MenuItem{
			Label: l10n.TR("tray.show_window"),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if onShow != nil {
					onShow()
				}
			},
		},
		&mygo.MenuItem{
			Label: l10n.TR("tray.quit"),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if onQuit != nil {
					onQuit()
				}
			},
		},
	)
	return mygo.NewMenu(items)
}

func buildTrayExitedItem(status TrayEngineStatus) *mygo.MenuItem {
	item := &mygo.MenuItem{
		Icon:     trayMenuDotIcon(trayColorDanger),
		Label:    l10n.TR("tray.exited.alert"),
		Disabled: status.OnOpenServices == nil,
	}
	if status.ExitedCount > 1 {
		item.Badge = strconv.Itoa(status.ExitedCount)
		item.BadgeShape = mygo.BadgeShapePill
	}
	if status.OnOpenServices != nil {
		openServices := status.OnOpenServices
		item.Click = func(*mygo.MenuItem, *mygo.Window) { openServices() }
	}
	return item
}

func buildTrayServiceItem(service TrayServiceSummary) *mygo.MenuItem {
	model := trayMiddleTruncate(service.ModelName, trayMenuMaxGraphemes)
	if model == "" {
		model = l10n.TR("app.name")
	}
	item := &mygo.MenuItem{
		Icon:     trayMenuDotIcon(trayServiceDotColor(service.State)),
		Label:    model,
		Subtitle: trayServiceSubtitle(service),
	}
	if port := trayServicePort(service); port != "" {
		item.Badge = port
		item.BadgeShape = mygo.BadgeShapePill
	}
	hasActions := service.OnCopyEndpoint != nil || service.OnOpenWebUI != nil || service.OnViewService != nil || service.OnStop != nil
	if !hasActions {
		item.Disabled = true
		return item
	}
	sub := make([]*mygo.MenuItem, 0, 5)
	if service.CopyEndpoint != "" && service.OnCopyEndpoint != nil {
		copyFn := service.OnCopyEndpoint
		sub = append(sub, &mygo.MenuItem{
			Label: l10n.TR("tray.service.copy_endpoint"),
			Click: func(*mygo.MenuItem, *mygo.Window) { copyFn() },
		})
	}
	if service.WebUIURL != "" && service.OnOpenWebUI != nil {
		openFn := service.OnOpenWebUI
		sub = append(sub, &mygo.MenuItem{
			Label: l10n.TR("tray.service.open_webui"),
			Click: func(*mygo.MenuItem, *mygo.Window) { openFn() },
		})
	}
	if service.OnViewService != nil {
		viewFn := service.OnViewService
		sub = append(sub, &mygo.MenuItem{
			Label: l10n.TR("tray.service.view"),
			Click: func(*mygo.MenuItem, *mygo.Window) { viewFn() },
		})
	}
	if len(sub) > 0 {
		sub = append(sub, mygo.Separator())
	}
	canStop := service.CanStop && service.OnStop != nil
	stopItem := &mygo.MenuItem{
		Label:    l10n.TR("tray.service.stop"),
		Disabled: !canStop,
	}
	if canStop {
		stopFn := service.OnStop
		stopItem.Click = func(*mygo.MenuItem, *mygo.Window) { stopFn() }
	}
	sub = append(sub, stopItem)
	item.Submenu = sub
	return item
}

func appendTrayBackgroundItems(items []*mygo.MenuItem, status TrayEngineStatus) []*mygo.MenuItem {
	hasBench := status.Benchmarks.ActiveCount() > 0
	hasDownloads := status.Downloads.ActiveCount > 0
	if !hasBench && !hasDownloads {
		return items
	}
	if len(items) > 0 {
		items = append(items, mygo.Separator())
	}
	if hasBench {
		benchItem := &mygo.MenuItem{
			Icon:       trayMenuDotIcon(trayColorActive),
			Label:      l10n.TR("tray.benchmarks.label"),
			Subtitle:   trayBenchmarkSubtitle(status.Benchmarks),
			Badge:      strconv.Itoa(status.Benchmarks.ActiveCount()),
			BadgeShape: mygo.BadgeShapePill,
			Disabled:   status.Benchmarks.OnOpenBenchmarks == nil,
		}
		if status.Benchmarks.OnOpenBenchmarks != nil {
			openBench := status.Benchmarks.OnOpenBenchmarks
			benchItem.Click = func(*mygo.MenuItem, *mygo.Window) { openBench() }
		}
		items = append(items, benchItem)
	}
	if hasDownloads {
		dlSub := l10n.TRf("tray.downloads.active_count", "count", status.Downloads.ActiveCount)
		if status.Downloads.ActiveCount == 1 && strings.TrimSpace(status.Downloads.PrimaryName) != "" {
			dlSub = trayMiddleTruncate(status.Downloads.PrimaryName, trayMenuMaxGraphemes)
		}
		dlBadge := strconv.Itoa(status.Downloads.ActiveCount)
		if status.Downloads.ProgressPct >= 0 {
			dlBadge = fmt.Sprintf("%d%%", status.Downloads.ProgressPct)
		}
		dlItem := &mygo.MenuItem{
			Icon:       trayMenuDotIcon(trayColorActive),
			Label:      l10n.TR("tray.downloads.label"),
			Subtitle:   dlSub,
			Badge:      dlBadge,
			BadgeShape: mygo.BadgeShapePill,
			Disabled:   status.Downloads.OnOpenLibrary == nil,
		}
		if status.Downloads.OnOpenLibrary != nil {
			openLib := status.Downloads.OnOpenLibrary
			dlItem.Click = func(*mygo.MenuItem, *mygo.Window) { openLib() }
		}
		items = append(items, dlItem)
	}
	return items
}

func trayServiceDotColor(state TrayEngineState) color.RGBA {
	switch state {
	case TrayEngineRunning:
		return trayColorSuccess
	case TrayEngineStarting, TrayEngineStopping:
		return trayColorWarning
	case TrayEngineFailed, TrayEngineOrphaned:
		return trayColorDanger
	default:
		return trayColorActive
	}
}

func trayServiceSubtitle(service TrayServiceSummary) string {
	parts := make([]string, 0, 3)
	if engine := strings.TrimSpace(service.EngineName); engine != "" {
		parts = append(parts, engine)
	}
	if state := trayStateLabel(service.State); state != "" {
		parts = append(parts, state)
	}
	if service.LANAccess {
		parts = append(parts, l10n.TR("tray.service.lan"))
	}
	return strings.Join(parts, " · ")
}

func trayServicePort(service TrayServiceSummary) string {
	if service.Port > 0 {
		return fmt.Sprintf(":%d", service.Port)
	}
	return ""
}

func trayBenchmarkSubtitle(b TrayBenchmarkSummary) string {
	if b.QueuedCount > 0 {
		return l10n.TRf("tray.benchmarks.running_queued", "running", b.RunningCount, "queued", b.QueuedCount)
	}
	return l10n.TRf("tray.benchmarks.running", "running", b.RunningCount)
}

func trayStateLabel(state TrayEngineState) string {
	switch state {
	case TrayEngineStarting:
		return l10n.TR("common.state.starting")
	case TrayEngineRunning:
		return l10n.TR("common.state.running")
	case TrayEngineStopping:
		return l10n.TR("common.state.stopping")
	case TrayEngineFailed:
		return l10n.TR("common.state.failed")
	case TrayEngineOrphaned:
		return l10n.TR("common.state.orphaned")
	default:
		return l10n.TR("tray.state.idle")
	}
}

func trayToolTip(status TrayEngineStatus) string {
	app := l10n.TR("app.name")
	if !status.HasActive() {
		return l10n.TRf("tray.tooltip.idle", "app", app)
	}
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
	extraUTF16 := 0
	for _, line := range extra {
		extraUTF16 += 1 + trayUTF16Len(line)
	}

	var primary string
	switch {
	case len(status.Services) == 1:
		service := status.Services[0]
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
		primary = formatPrimary(model)
	case len(status.Services) > 1 || (status.State != "" && status.State != TrayEngineIdle):
		if status.ActiveCount > 0 {
			primary = l10n.TRf("tray.tooltip.multiple", "app", app, "state", trayStateLabel(status.State), "count", status.ActiveCount)
		} else {
			primary = l10n.TRf("tray.tooltip.state_only", "app", app, "state", trayStateLabel(status.State))
		}
	case status.ExitedCount > 0:
		primary = l10n.TRf("tray.tooltip.exited", "app", app, "count", status.ExitedCount)
	default:
		primary = app
	}

	lines := append([]string{primary}, extra...)
	return trayClampTooltipUTF16(strings.Join(lines, "\n"), trayTooltipMaxUTF16)
}
