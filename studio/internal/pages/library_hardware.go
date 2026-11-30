package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
)

func (s *viewState) libraryHardwareCard(c *ui.Context, isRemote bool, node core.NodeSnapshot, reg core.Registry) {
	t := tokens(c)
	dev := s.activeDevice()
	snapshot, parseError := parseDeviceSnapshot(dev.Snapshot)
	summary := s.hardwareCompactSummary(c, snapshot, parseError)
	if isRemote {
		if label := s.nodeHardwareLabel(c, node); label != "" {
			summary = label
		}
		if reg.DiskFreeBytes != nil {
			summary += " · " + trf(c, "nodes.lib.hw_disk_free", "disk", formatDownloadBytes(*reg.DiskFreeBytes))
		}
	}

	scanned := !isRemote || node.AssetsSnapshot.Parsed != nil
	badges := libraryHardwareBadges(isRemote && !node.Online, scanned, registryTaskAssets(reg))

	applyMaterial(c, ui.Column(c.Key("library-hw-card")).FillWidth().Padding(t.Card.Padding).Gap(t.Density.Row), materialCard).Radius(t.Radius.Surface).Children(func() {
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			components.Icon(c, reicon.Cpu).Size(16, 16).Shrink(0).TextColor(stateColor(c, stateActive))
			ui.Text(c, summary).Bold().FontSize(t.Type.Body).FontFeatures("tnum").MinWidth(0).SingleLine()
			for _, badge := range badges {
				inlineBadge(c, tr(c, badge.key), badge.kind, badgeOptions{Size: sizeSM})
				if badge.action != "" {
					tab := badge.tab
					ghostButton(c, tr(c, badge.action)).OnClick(func() { s.libraryTab = tab })
				}
			}
			ui.Box(c).Grow(1)
			if s.libraryHwExpanded && !isRemote {
				s.libraryDeviceRefreshButton(c, tr(c, "device.action.refresh"))
			}
			btnLabel, btnIcon := tr(c, "library.hw.expand"), reicon.ChevronDown
			if s.libraryHwExpanded {
				btnLabel, btnIcon = tr(c, "library.hw.collapse"), reicon.ChevronUp
			}
			if outlineIconButton(c, btnIcon, btnLabel).Clicked() {
				s.libraryHwExpanded = !s.libraryHwExpanded
			}
		})

		if s.libraryHwExpanded {
			if isRemote {
				if hw := nodeHardware(snapshot); len(hw) > 0 && parseError == nil {
					applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
						deviceHardwareRows(c, hw)
					})
				}
			} else {
				s.libraryHardwareDetails(c, snapshot, parseError)
			}
		}
	})
}

func (s *viewState) hardwareCompactSummary(c *ui.Context, snapshot deviceObject, parseError error) string {
	if snapshot == nil || parseError != nil {
		return tr(c, "library.hw.title")
	}
	hw := snapshot.object("hardware")
	missing := tr(c, "device.missing")
	var parts []string
	if cpu := deviceMeasurementFor(c, hw, "cpu_model", false); cpu != "" && cpu != missing {
		parts = append(parts, cpu)
	}
	if mem := deviceBytesFor(c, hw["memory_total_bytes"]); mem != "" && mem != missing {
		parts = append(parts, mem)
	}
	if len(parts) == 0 {
		return tr(c, "library.hw.title")
	}
	return strings.Join(parts, " · ")
}

func (s *viewState) libraryHardwareDetails(c *ui.Context, snapshot deviceObject, parseError error) {
	if snapshot != nil && parseError == nil {
		t := tokens(c)
		applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
			deviceHardwareRows(c, snapshot.object("hardware"))
		})
	}
	deviceErr := s.device.LastError
	if s.suppressOutdatedCLIError(deviceErr) {
		deviceErr = nil
	}
	errorRecoveryBanner(c, deviceErr, func() {
		s.libraryDeviceRefreshButton(c, tr(c, "device.action.retry"))
		if button(c, tr(c, "device.action.open_settings")).Clicked() {
			s.openGeneralSettings()
		}
	})
	if parseError != nil {
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateDanger,
			Message: tr(c, "device.error.unreadable_snapshot"),
			Actions: func() {
				s.libraryDeviceRefreshButton(c, tr(c, "device.action.recollect"))
				button(c, tr(c, "device.action.check_settings")).OnClick(func() { s.openGeneralSettings() })
			},
		})
		return
	}
	if snapshot == nil && s.device.LastError == nil && !s.device.Refreshing {
		t := tokens(c)
		ui.Text(c, tr(c, "library.hw.summary_uncollected")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
	}
}

func (s *viewState) libraryDeviceRefreshButton(c *ui.Context, label string) {
	refreshIconButton(c, label, s.device.Refreshing || s.actionBusy("refresh-device")).Disabled(s.deviceCollectionBlocked()).OnClick(s.refreshDevice)
}

type hardwareBadge struct {
	key, action string
	kind        stateKind
	tab         int
}

func libraryHardwareBadges(offline, scanned bool, assets taskAssets) []hardwareBadge {
	if offline {
		return []hardwareBadge{{key: "nodes.lib.hw_cached", kind: stateNeutral}}
	}
	if !scanned {
		return nil
	}
	var badges []hardwareBadge
	if !assets.engine {
		badges = append(badges, hardwareBadge{key: "library.hw.missing_engine", action: "library.hw.go_engines", kind: stateWarning, tab: libraryTabEngines})
	}
	if !assets.model {
		badges = append(badges, hardwareBadge{key: "library.hw.missing_model", action: "library.hw.go_models", kind: stateWarning, tab: libraryTabModels})
	}
	if len(badges) == 0 {
		return []hardwareBadge{{key: "library.hw.ready", kind: stateSuccess}}
	}
	return badges
}
