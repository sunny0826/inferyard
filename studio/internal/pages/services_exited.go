package pages

import (
	"errors"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) hasActiveExitNotice() bool {
	return len(s.effectiveExitedNotices()) > 0
}

func (s *viewState) renderExitedServiceCard(c *ui.Context) {
	notices := s.effectiveExitedNotices()
	t := tokens(c)
	collapseReveal(c, "services-exited-notices", len(notices) > 0, t.Density.CardGap, func() {
		multi := len(notices) > 1
		list := ui.Column(c.Key("services-exited-list")).FillWidth().Gap(t.Density.CardGap)
		items := beginStaggerList(c, list, t.Density.CardGap)
		list.Children(func() {
			for idx, notice := range notices {
				notice := notice
				idx := idx
				key := notice.ID
				if key == "" {
					key = fmt.Sprintf("idx-%d", idx)
				}
				items.item("exited-notice-"+key, func() {
					s.renderSingleExitedNoticeCard(c, notice, idx, multi)
				})
			}
		})
		items.end()
	})
}

func (s *viewState) renderSingleExitedNoticeCard(c *ui.Context, notice core.ServiceExitNotice, idx int, multi bool) {
	t := tokens(c)
	scale := stateScale(c, stateDanger)
	outerR := t.Radius.Surface
	pad := t.Card.Padding
	innerR := concentricRadius(outerR, pad)

	modelName := strings.TrimSpace(notice.Model)
	if modelName == "" {
		modelName = tr(c, "engine.card.title")
	}
	engineName := strings.TrimSpace(notice.Engine)
	cardKey := notice.ID
	if cardKey == "" {
		cardKey = fmt.Sprintf("idx-%d", idx)
	}

	cardBox := ui.Column(c.Key("service-exited-notice-card-"+cardKey)).FillWidth().
		Padding(pad).Radius(outerR).Gap(t.Density.Row).
		Background(scale.SubtleBg).Border(1, scale.Border)
	cardBox.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			components.Icon(c, remixicon.CircleAlert).Size(18, 18).Shrink(0).TextColor(scale.Fg)
			exitedTitle := tr(c, "services.exited.title")
			titleEl := ui.Text(c, exitedTitle).Bold().FontSize(t.Type.CardTitle).TextColor(scale.Fg).MinWidth(0).SingleLine()
			studioTooltipIfTruncated(c, titleEl, exitedTitle, exitedTitle, t.Type.CardTitle, true)
			if notice.WhileAway {
				inlineBadge(c, tr(c, "services.exited.while_away_badge"), stateDanger, badgeOptions{Size: sizeSM})
			}
			ui.Box(c).Grow(1)
			if notice.ExitCode != nil {
				inlineBadge(c, trf(c, "services.exited.exit_code", "code", fmt.Sprintf("%d", *notice.ExitCode)), stateDanger, badgeOptions{Size: sizeSM, Style: badgeOutline})
			}
		})

		metaParts := []string{modelName}
		if engineName != "" {
			metaParts = append(metaParts, engineName)
		}
		if notice.Port > 0 {
			metaParts = append(metaParts, trf(c, "services.recent.port_fixed", "port", fmt.Sprintf("%d", notice.Port)))
		}
		if notice.ExitedAt != "" {
			metaParts = append(metaParts, trf(c, "services.exited.exited_at", "time", formatTimestampShort(notice.ExitedAt)))
		} else if notice.DetectedAt != "" {
			metaParts = append(metaParts, trf(c, "services.exited.detected_at", "time", formatTimestampShort(notice.DetectedAt)))
		}
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight + 2).Children(func() {
			if strings.TrimSpace(notice.Model) != "" {
				renderBrandModelIcon(c, s.modelIconHint(notice.Model), 14)
			}
			ui.Text(c, joinParts(metaParts)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgPrimary)
		})

		if notice.WhileAway {
			prettyText(c, tr(c, "services.exited.while_away_desc")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		}
		if hintText := serviceExitHintText(c, notice.Hint); hintText != "" {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).
				Padding(t.Density.Tight, t.Density.Row).Radius(innerR).
				Background(t.Color.Sunken).Border(1, scale.Border).Children(func() {
				components.Icon(c, remixicon.Info).Size(14, 14).Shrink(0).TextColor(scale.Fg)
				prettyText(c, hintText).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0)
			})
		}
		if len(notice.LogTail) > 0 {
			ui.Column(c).FillWidth().Gap(t.Density.Hairline).
				Padding(t.Density.Row).Radius(innerR).
				Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Children(func() {
				ui.Text(c, tr(c, "services.exited.log_tail")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgSecondary)
				ui.Text(c, strings.Join(notice.LogTail, "\n")).
					FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
			})
		}

		canLaunch := !s.standalone.isPreparing(notice.Model) && s.activeCanLaunchService()
		studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			restartLabel := tr(c, "services.exited.action.restart_same")
			restartBtn := primaryIconButton(c, remixicon.RotateCw, restartLabel).
				Disabled(!canLaunch || notice.Model == "" || notice.Engine == "")
			if multi {
				restartBtn.Label(restartLabel + " · " + modelName)
			}
			if restartBtn.Clicked() {
				s.restartFromExitNotice(notice)
			}
			adjustLabel := tr(c, "services.exited.action.adjust_params")
			adjustBtn := outlineIconButton(c, remixicon.SlidersHorizontal, adjustLabel).Disabled(!canLaunch)
			if multi {
				adjustBtn.Label(adjustLabel + " · " + modelName)
			}
			if adjustBtn.Clicked() {
				s.openServiceParamsDrawerFromExitNotice(notice)
			}
			if !s.remoteView() {
				logLabel := tr(c, "services.exited.action.view_log")
				logBtn := outlineIconButton(c, remixicon.FileText, logLabel).Disabled(strings.TrimSpace(notice.LogPath) == "")
				if multi {
					logBtn.Label(logLabel + " · " + modelName)
				}
				if logBtn.Clicked() {
					s.openEngineCardLog(notice.LogPath)
				}
			}
			ui.Box(c).Grow(1)
			dismissLabel := tr(c, "services.exited.action.dismiss")
			dismissBtn := outlineIconButton(c, remixicon.X, dismissLabel)
			if multi {
				dismissBtn.Label(dismissLabel + " · " + modelName)
			}
			if dismissBtn.Clicked() {
				s.dismissExitedServiceNoticeByID(notice.ID)
			}
		})
	})
}

func serviceExitHintText(c *ui.Context, hint string) string {
	trimmed := strings.TrimSpace(hint)
	switch trimmed {
	case "":
		return ""
	case core.ExitHintOOM:
		return tr(c, "core.service.exit_hint.oom")
	default:
		return trimmed
	}
}

func (s *viewState) resolveExitNoticePresetName(notice core.ServiceExitNotice) string {
	if name := strings.TrimSpace(notice.PresetName); name != "" {
		return name
	}
	st := core.EngineState{
		ContextSize: notice.ContextSize,
		LANAccess:   notice.LANAccess,
		GPULayers:   notice.GPULayers,
		Threads:     notice.Threads,
		ExtraArgs:   notice.ExtraArgs,
	}
	for _, p := range s.lookupServicePresets(notice.Model, notice.Engine) {
		if presetMatchesServiceState(p, st, notice.RequestedPort) {
			return p.PresetName
		}
	}
	return ""
}

func (s *viewState) restartFromExitNotice(notice core.ServiceExitNotice) {
	ctxSize := notice.ContextSize
	if ctxSize <= 0 {
		ctxSize = 8192
	}
	req := core.StandaloneStartRequest{
		PresetName:  s.resolveExitNoticePresetName(notice),
		Model:       notice.Model,
		Engine:      notice.Engine,
		ContextSize: ctxSize,
		Port:        notice.RequestedPort,
		LANAccess:   notice.LANAccess,
		GPULayers:   cloneIntPtrUI(notice.GPULayers),
		Threads:     cloneIntPtrUI(notice.Threads),
		ExtraArgs:   append([]string(nil), notice.ExtraArgs...),
	}
	s.launchOrRestartService(req, "")
}

func (s *viewState) dismissExitedServiceNoticeByID(id string) {
	if s.remoteView() {
		s.dismissRemoteExitNotice(s.activeNodeID(), id)
		return
	}
	if id != "" {
		if s.dismissingNoticeIDs == nil {
			s.dismissingNoticeIDs = map[string]bool{}
		}
		s.dismissingNoticeIDs[id] = true
	} else {
		s.dismissingAllNotices = true
	}
	s.removeExitedNotice(id)
	s.bumpServiceSnapshotSeq()
	if s.simulate(previewDismissExitNotice{id: id}) {
		delete(s.dismissingNoticeIDs, id)
		if id == "" {
			s.dismissingAllNotices = false
		}
		return
	}
	if s.service == nil {
		delete(s.dismissingNoticeIDs, id)
		if id == "" {
			s.dismissingAllNotices = false
		}
		return
	}
	originPage := s.selected
	go func() {
		var dismissErr error
		if id != "" {
			dismissErr = s.service.DismissExitedServiceNoticeByID(id)
		} else {
			dismissErr = s.service.DismissExitedServiceNotice()
		}
		var restored []core.ServiceExitNotice
		if dismissErr != nil {
			restored = s.service.ExitedServiceNotices()
		}
		s.runOnUI(func() {
			if id != "" {
				delete(s.dismissingNoticeIDs, id)
			} else {
				s.dismissingAllNotices = false
			}
			if dismissErr != nil {
				s.syncExitedNotices(restored)
				var apiErr *core.ApiError
				if !errors.As(dismissErr, &apiErr) || apiErr == nil {
					apiErr = core.Err("internal_error")
				}
				s.failure = apiErr
				s.failurePage = originPage
				return
			}
			s.bumpServiceSnapshotSeq()
		})
	}()
}

func cloneIntPtrUI(v *int) *int {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func formatTimestampShort(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 19 && strings.Contains(trimmed, "T") {
		return strings.ReplaceAll(trimmed[:19], "T", " ")
	}
	return trimmed
}
