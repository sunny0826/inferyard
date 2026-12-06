package pages

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func resolveErrorBannerCopy(e *core.ApiError) (string, []string) {
	if e == nil {
		return "", nil
	}
	headline, extraLines, detailText, _ := resolveErrorBannerParts(e)
	if strings.TrimSpace(stringDetail(e.Details, "detail")) == "" && detailText != "" {
		extraLines = append(extraLines, detailText)
	}
	return headline, extraLines
}

func errorRecoveryBanner(c *ui.Context, e *core.ApiError, actions func()) {
	errorRecoveryBannerWithHeadline(c, "", "", e, actions)
}

func errorRecoveryBannerWithHeadline(c *ui.Context, title, customHeadline string, e *core.ApiError, actions func()) {
	if e == nil {
		return
	}
	message, extraLines, detailText, logTailText := resolveErrorBannerParts(e)
	if strings.TrimSpace(customHeadline) != "" {
		message = customHeadline
	}
	diagText := formatErrorDiagnostics(e, message)
	host := ui.Column(c.Key("error-banner-" + e.Code)).FillWidth().Transition(collapseTransition(c))
	pendingToast := ui.Local(host, "copy-diag-toast", func() *toastSpec { return nil })
	if *pendingToast != nil {
		spec := **pendingToast
		*pendingToast = nil
		timeout := spec.Duration
		if timeout == 0 {
			timeout = statusToastDuration(spec.Title)
		}
		c.AddToast(ui.Toast{
			ID:      spec.ID,
			Title:   spec.Title,
			Timeout: timeout,
			Data: toastRenderData{
				Kind:      spec.Kind,
				Phase:     1,
				CreatedAt: time.Now(),
				Duration:  timeout,
			},
		})
	}
	owner := activeFrameViewState()
	host.Children(func() {
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateDanger,
			Icon:    remixicon.CircleAlert,
			Title:   title,
			Message: message,
			Actions: func() {
				if diagText != "" {
					copyLabel := tr(c, "common.error.copy_diagnostics")
					if outlineIconButton(c, remixicon.Copy, copyLabel).Clicked() {
						if owner != nil && owner.preview != nil {
							owner.enqueueStatusToast(tr(c, "common.error.diagnostics_copied_preview"))
						} else {
							c.WriteClipboardThen(diagText, func(err error) {
								if owner != nil {
									if err != nil {
										owner.enqueueErrorToast(l10n.TR("common.error.diagnostics_copy_failed"))
										return
									}
									owner.enqueueStatusToast(l10n.TR("common.error.diagnostics_copied"))
									return
								}
								if err != nil {
									*pendingToast = &toastSpec{
										ID:       "studio-error-toast",
										Kind:     toastKindDanger,
										Title:    l10n.TR("common.error.diagnostics_copy_failed"),
										Duration: 5 * time.Second,
									}
									return
								}
								copiedTitle := l10n.TR("common.error.diagnostics_copied")
								*pendingToast = &toastSpec{
									ID:       "studio-status-toast",
									Kind:     toastKindStatus,
									Title:    copiedTitle,
									Duration: statusToastDuration(copiedTitle),
								}
							})
						}
					}
				}
				if actions != nil {
					actions()
				}
			},
			Details: func() {
				t := tokens(c)
				scale := stateScale(c, stateDanger)
				for _, msg := range extraLines {
					prettyText(c, msg).TextColor(scale.Fg)
				}
				if detailText != "" {
					ui.Column(c).FillWidth().Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.Control).
						Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Children(func() {
						ui.Text(c, detailText).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
					})
				}
				if logTailText != "" {
					ui.Column(c).FillWidth().Gap(t.Density.Hairline).Padding(t.Density.Tight, t.Density.Row).Radius(t.Radius.Control).
						Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Children(func() {
						ui.Text(c, tr(c, "services.exited.log_tail")).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgSecondary)
						ui.Text(c, logTailText).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Selectable()
					})
				}
				var restDetails map[string]any
				if len(e.Details) > 0 {
					restDetails = make(map[string]any, len(e.Details))
					for k, v := range e.Details {
						if k == "detail" || k == "log_tail" || k == internalErrorScopeKey {
							continue
						}
						restDetails[k] = v
					}
				}
				if e.Code != "" || len(e.Limitations) > 0 || len(restDetails) > 0 {
					componentFoldKeyed(c, "error-details-"+e.Code, tr(c, "common.error.details"), func() {
						if e.Code != "" {
							ui.Text(c, trf(c, "common.error.code", "code", e.Code)).TextColor(scale.Fg)
						}
						if len(e.Limitations) > 0 {
							ui.Text(c, trf(c, "common.error.limitations", "items", strings.Join(e.Limitations, tr(c, "common.list_separator")))).TextColor(scale.Fg)
						}
						if len(restDetails) > 0 {
							kvview(c, "kv-error-details", restDetails)
						}
					})
				}
			},
		})
	})
}

type emptyGuideOptions struct {
	Icon        func() *ui.SVG
	Title       string
	Description string
	Surface     emptyStateSurface
	Action      func()
}

func emptyGuideCard(c *ui.Context, opts emptyGuideOptions) {
	emptyState(c, emptyStateOptions{
		Icon:        opts.Icon,
		Title:       opts.Title,
		Description: opts.Description,
		Surface:     opts.Surface,
		Action:      opts.Action,
	})
}

type kpiItem struct {
	Label  string
	Value  string
	Detail string
	Note   string
}

type kpiOverviewOptions struct {
	Title         string
	Items         []kpiItem
	EvidenceKey   string
	EvidenceTitle string
	Evidence      func()
}

func kpiOverviewSection(c *ui.Context, opts kpiOverviewOptions) {
	t := tokens(c)
	ui.Column(c).FillWidth().Gap(t.Density.Stack).Children(func() {
		if opts.Title != "" {
			heading(c, opts.Title, 2)
		}
		if len(opts.Items) > 0 {
			cols := min(4, len(opts.Items))
			if compactLayout(c) {
				cols = 1
			}
			ui.Grid(c).Columns(cols).Gap(t.Density.Stack).Children(func() {
				for _, item := range opts.Items {
					metricCard(c, item.Label, item.Value, item.Detail, item.Note)
				}
			})
		}
		if opts.Evidence != nil {
			title := opts.EvidenceTitle
			if title == "" {
				title = tr(c, "common.kpi.evidence_title")
			}
			key := opts.EvidenceKey
			if key == "" {
				key = title
			}
			componentFoldKeyed(c, key, title, opts.Evidence)
		}
	})
}

type filterableTableOptions struct {
	SearchPlaceholder string
	Query             *string
	Filters           func()
	Actions           func()
	HasActiveFilters  bool
	OnClearFilters    func()
	TotalCount        int
	FilteredCount     int
	EmptyTitle        string
	EmptyDescription  string
	EmptyAction       func()
	Table             func()
}

func filterableTable(c *ui.Context, opts filterableTableOptions) {
	t := tokens(c)
	ui.Column(c).FillWidth().Gap(t.Density.Stack).Children(func() {
		hasQuery := opts.Query != nil && *opts.Query != ""
		activeFilter := hasQuery || opts.HasActiveFilters
		if opts.Query != nil || opts.Filters != nil || opts.Actions != nil {
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				if opts.Query != nil {
					box := studioTextBox(c, opts.Query).Width(240).MaxWidthPercent(100)
					if opts.SearchPlaceholder != "" {
						box.Placeholder(opts.SearchPlaceholder).Label(opts.SearchPlaceholder)
					}
					if box.Focused() && *opts.Query != "" && box.Shortcut(0, ui.KeyEscape) {
						*opts.Query = ""
					}
				}
				if opts.Filters != nil {
					opts.Filters()
				}
				if opts.Actions != nil {
					opts.Actions()
				}
				if opts.OnClearFilters != nil {
					outlineIconButton(c, remixicon.X, tr(c, "common.table.clear_filters")).
						Disabled(!activeFilter).OnClick(opts.OnClearFilters)
				}
			})
		}
		ui.Column(c).FillWidth().MinHeight(240).Gap(t.Density.Stack).Transition(sizeHeightTransition(c)).Children(func() {
			switch {
			case opts.TotalCount == 0:
				title := opts.EmptyTitle
				if title == "" {
					title = tr(c, "common.table.empty_title")
				}
				emptyGuideCard(c, emptyGuideOptions{
					Icon:        remixicon.Inbox,
					Title:       title,
					Description: opts.EmptyDescription,
					Surface:     emptySunken,
					Action:      opts.EmptyAction,
				})
			case opts.FilteredCount == 0:
				emptyGuideCard(c, emptyGuideOptions{
					Icon:        remixicon.FileSearch,
					Title:       tr(c, "common.table.no_match_title"),
					Description: tr(c, "common.table.no_match_desc"),
					Surface:     emptySunken,
					Action: func() {
						if opts.OnClearFilters != nil {
							ghostButton(c, tr(c, "common.table.clear_filters")).OnClick(opts.OnClearFilters)
						}
					},
				})
			default:
				if opts.Table != nil {
					opts.Table()
				}
			}
			lineH := captionLineHeight(c)
			ui.Box(c).FillWidth().MinHeight(lineH).Children(func() {
				if opts.TotalCount > 0 && opts.FilteredCount > 0 {
					summary := trf(c, "common.table.total_count", "count", opts.TotalCount)
					if opts.FilteredCount != opts.TotalCount {
						summary = trf(c, "common.table.filtered_count", "filtered", opts.FilteredCount, "total", opts.TotalCount)
					}
					ui.Text(c, summary).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).FontFeatures("tnum")
				}
			})
		})
	})
}

type settingsFormOptions struct {
	Title       string
	Description string
	Dirty       bool
	Fields      func()
	Actions     func()
}

func settingsFormSection(c *ui.Context, opts settingsFormOptions) {
	t := tokens(c)
	applyMaterial(c, ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.CardGap).Padding(t.Card.PaddingY, t.Card.PaddingX), materialCard).Children(func() {
		ui.Column(c).FillWidth().Gap(t.Density.Hairline).Children(func() {
			ui.Row(c).FillWidth().MinHeight(badgeRowMinHeight(c)).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				heading(c, opts.Title, 2).Grow(1).MinWidth(0).SingleLine()
				if opts.Dirty {
					badge(c, tr(c, "common.unsaved_changes"), stateWarning, badgeOptions{Style: badgeSoft, Size: sizeSM})
				}
			})
			if opts.Description != "" {
				ui.Text(c, opts.Description).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			}
		})
		if opts.Fields != nil {
			ui.Column(c).FillWidth().Gap(t.Density.Stack).Children(opts.Fields)
		}
		if opts.Actions != nil {
			cardFooterBar(c, opts.Actions)
		}
	})
}
