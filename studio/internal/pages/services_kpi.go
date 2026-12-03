package pages

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) renderServicesKPIStrip(c *ui.Context) {
	active := s.activeManagedServices()
	preparing := s.pendingStandalonePreparations()
	isRemote := s.remoteView()

	activeVal := fmt.Sprintf("%d", len(active))
	activeDot := stateNeutral
	activeSub := tr(c, "services.kpi.idle_sub")
	switch {
	case len(active) > 0:
		activeDot = stateSuccess
		activeSub = trf(c, "services.kpi.instances_count", "count", len(active))
	case len(preparing) > 0:
		activeDot = stateActive
		activeSub = tr(c, "sidebar.status.service_starting")
	case !isRemote && (s.hasOrphanService("") || s.engineState.State == "orphaned"):
		activeDot = stateWarning
		activeSub = tr(c, "services.page.summary_orphaned")
	case !isRemote && s.engineState.State == "failed":
		activeDot = stateDanger
		activeSub = tr(c, "services.page.summary_failed")
	}

	mem := s.currentMemorySummary()
	usedVal, usedUnit, usedSub := "—", "", ""
	availVal, availUnit, availSub := "—", "", ""
	var barRatio float64
	showBar := false
	barKind := stateSuccess

	if mem.Known {
		usedVal = fmt.Sprintf("%.1f", mem.UsedGB)
		usedUnit = "GiB"
		if mem.AvailableGB > 0 {
			usedSub = trf(c, "services.kpi.memory_budget_sub", "available", fmt.Sprintf("%.1f", mem.AvailableGB))
			barRatio = mem.UsedGB / mem.AvailableGB
			showBar = true
			if barRatio >= 0.85 {
				barKind = stateWarning
			}
			if barRatio >= 0.98 {
				barKind = stateDanger
			}
		}
		availVal = fmt.Sprintf("%.1f", mem.RemainingGB)
		availUnit = "GiB"
		if mem.TotalGB > 0 {
			availUnit = "GiB " + trf(c, "services.kpi.memory_total_sub", "total", fmt.Sprintf("%.0f", mem.TotalGB))
		}
	} else if snapshot, err := parseDeviceSnapshot(s.activeDevice().Snapshot); snapshot != nil && err == nil {
		hw := snapshot.object("hardware")
		total := deviceBytesFor(c, hw["memory_total_bytes"])
		avail := deviceBytesFor(c, hw["memory_available_bytes"])
		missing := tr(c, "device.missing")
		if avail != missing {
			availVal = avail
		}
		if total != missing {
			availSub = trf(c, "services.page.summary_memory", "available", avail, "total", total)
		}
	}

	kpiStrip(c, []kpiStripItem{
		{
			Icon:    remixicon.Server,
			Label:   tr(c, "services.kpi.active"),
			Value:   activeVal,
			Sub:     activeSub,
			DotKind: activeDot,
			ShowDot: true,
		},
		{
			Icon:  remixicon.Activity,
			Label: tr(c, "services.kpi.memory_used"),
			Value: usedVal,
			Unit:  usedUnit,
			Sub:   usedSub,
		},
		{
			Icon:     remixicon.Cpu,
			Label:    tr(c, "services.kpi.memory_available"),
			Value:    availVal,
			Unit:     availUnit,
			Sub:      availSub,
			ShowBar:  showBar,
			BarRatio: barRatio,
			BarKind:  barKind,
		},
	})
}

func (s *viewState) servicesSummaryLine(c *ui.Context) string {
	var parts []string
	isRemote := s.remoteView()
	active := s.activeManagedServices()
	preparing := s.pendingStandalonePreparations()
	switch {
	case len(active) > 1:
		parts = append(parts, trf(c, "services.page.summary_running_count", "count", len(active)))
	case len(active) == 1:
		parts = append(parts, tr(c, "services.page.summary_running"))
	case len(preparing) > 0:
		parts = append(parts, tr(c, "sidebar.status.service_starting"))
	case !isRemote && (s.hasOrphanService("") || s.engineState.State == "orphaned"):
		parts = append(parts, tr(c, "services.page.summary_orphaned"))
	case !isRemote && s.engineState.State == "failed":
		parts = append(parts, tr(c, "services.page.summary_failed"))
	default:
		parts = append(parts, tr(c, "services.page.summary_idle"))
	}
	if mem := s.currentMemorySummary(); mem.Known {
		parts = append(parts, trf(c, "services.page.summary_memory_budget",
			"used", fmt.Sprintf("%.1f", mem.UsedGB),
			"remaining", fmt.Sprintf("%.1f", mem.RemainingGB),
		))
	} else if snapshot, err := parseDeviceSnapshot(s.activeDevice().Snapshot); snapshot != nil && err == nil {
		hw := snapshot.object("hardware")
		total := deviceBytesFor(c, hw["memory_total_bytes"])
		avail := deviceBytesFor(c, hw["memory_available_bytes"])
		missing := tr(c, "device.missing")
		if total != missing && avail != missing {
			parts = append(parts, trf(c, "services.page.summary_memory", "available", avail, "total", total))
		}
	}
	return joinParts(parts)
}
