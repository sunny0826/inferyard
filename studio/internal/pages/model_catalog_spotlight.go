package pages

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func findCatalogFamily(families []inferyard.ModelCatalogFamily, id string) (inferyard.ModelCatalogFamily, bool) {
	for _, f := range families {
		if f.ID == id {
			return f, true
		}
	}
	return inferyard.ModelCatalogFamily{}, false
}

func (s *viewState) renderOverviewModelSpotlight(c *ui.Context, isRemote bool, node core.NodeSnapshot) {
	opts := s.modelsCatalogOpts(c, isRemote, node)
	opts.showBrowseAll = true
	opts.onBrowseAll = func() {
		s.modelsTab = modelsTabDownloadable
		s.navigateTo("models", "")
	}
	snap := s.modelCatalogSnapshotFor(opts.nodeKey, opts.rawDeviceJSON)
	s.renderCatalogSpotlight(c, snap, opts)
}

func (s *viewState) isCatalogSpotlightPending(opts unifiedCatalogOpts) bool {
	st := s.ensureModelCatalogUI()
	if st.loadingHashes[opts.nodeKey] != "" {
		return true
	}
	if opts.isRemote {
		return opts.remoteNode.Online && s.nodeChecking(opts.nodeKey)
	}
	return s.device.Refreshing
}

func renderCatalogSpotlightSkeleton(c *ui.Context, opts unifiedCatalogOpts) {
	t := tokens(c)
	bar := func(w, h float32) {
		ui.Box(c).Width(w).Height(h).Radius(t.Radius.XS).Background(t.Color.Sunken)
	}
	ui.Row(c).FillWidth().MinWidth(0).MinHeight(t.Control.SM).AlignItems(ui.Center).Children(func() {
		bar(180, 18)
	})
	ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Stretch).Wrap().Gap(t.Density.Stack).Children(func() {
		applyMaterial(c, ui.Column(c.Key("spot-skeleton-primary-"+opts.nodeKey)).Grow(3).MinWidth(280).MaxWidthPercent(100).
			MinHeight(244).Gap(t.Density.Stack).Padding(t.Card.PaddingY, t.Card.PaddingX), materialCard).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Box(c).Size(38, 38).Shrink(0).Radius(t.Radius.Control).Background(t.Color.Sunken)
				ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
					bar(120, 14)
					bar(200, 18)
				})
			})
			bar(240, 14)
			ui.Box(c).FillWidth().Height(64).Radius(t.Radius.Control).Background(t.Color.Sunken)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				bar(96, 28)
				bar(112, 28)
			})
		})
		ui.Column(c.Key("spot-skeleton-sides-" + opts.nodeKey)).Grow(2).MinWidth(240).MaxWidthPercent(100).Gap(t.Density.Row).Children(func() {
			for i := 0; i < 2; i++ {
				ui.Column(c.Key(fmt.Sprintf("spot-skeleton-side-%s-%d", opts.nodeKey, i))).FillWidth().MinWidth(0).
					MinHeight(116).Gap(8).Padding(t.Density.Row, t.Density.Stack).Radius(t.Radius.Surface).
					Background(t.Color.Surface).Border(1, t.Color.BorderSubtle).Children(func() {
					bar(92, 16)
					bar(160, 15)
					bar(120, 13)
				})
			}
		})
	})
}

func (s *viewState) renderCatalogSpotlightHeader(c *ui.Context, opts unifiedCatalogOpts) {
	if opts.hideHeading && !opts.showSourceControl && !opts.showBrowseAll {
		return
	}
	t := tokens(c)
	ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(t.Density.Row).Children(func() {
		if !opts.hideHeading {
			heading(c, trf(c, "models.catalog.spot.heading", "target", opts.targetLabel), 2).Grow(1).MinWidth(0)
		} else {
			ui.Box(c).Grow(1)
		}
		if !opts.showSourceControl && !opts.showBrowseAll {
			return
		}
		ui.Row(c).MaxWidthPercent(100).MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if opts.showSourceControl && opts.source != nil {
				modelSourceSegmented(c, tr(c, "downloads.models.source_label"), opts.source, "ModelScope", opts.onSourceChange)
			}
			if opts.showBrowseAll && inlineButton(c, components.ButtonGhost, tr(c, "models.catalog.browse_all")+" →").Shrink(0).Clicked() {
				if opts.onBrowseAll != nil {
					opts.onBrowseAll()
				} else {
					s.modelsTab = modelsTabDownloadable
					s.navigateTo("models", "")
				}
			}
		})
	})
}

func (s *viewState) renderCatalogSpotlight(c *ui.Context, snap inferyard.ModelCatalogSnapshot, opts unifiedCatalogOpts) {
	var primaryFam inferyard.ModelCatalogFamily
	hasPrimary := false
	if snap.Spotlight.Primary != nil {
		primaryFam, hasPrimary = findCatalogFamily(snap.Families, snap.Spotlight.Primary.FamilyID)
	}
	pending := !hasPrimary && s.isCatalogSpotlightPending(opts)
	t, prefix := tokens(c), cmp.Or(opts.keyPrefix, "overview")
	collapseReveal(c, prefix+"-spotlight-"+opts.nodeKey, hasPrimary || pending, t.Density.Row, func() {
		ui.Column(c.Key(prefix + "-spotlight-body-" + opts.nodeKey)).FillWidth().MinWidth(0).Gap(t.Density.Row).
			Transition(sizeHeightTransition(c)).Children(func() {
			if !hasPrimary {
				renderCatalogSpotlightSkeleton(c, opts)
				return
			}
			s.renderCatalogSpotlightHeader(c, opts)
			spotRow := ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Stretch).Wrap().Gap(t.Density.Stack)
			spotW := containerWidth(c, spotRow, 0)
			primaryW := spotW
			if len(snap.Spotlight.SidePicks) > 0 && spotW >= 520+t.Density.Stack {
				primaryW = max(float32(280), (spotW-t.Density.Stack)*3/5)
			}
			spotRow.Children(func() {
				withContainerWidthHint(c, primaryW, func() {
					s.renderCatalogSpotlightPrimary(c, primaryFam, opts)
				})
				if len(snap.Spotlight.SidePicks) > 0 {
					s.renderCatalogSpotlightSidePicks(c, snap, opts)
				}
			})
		})
	})
}

func renderCatalogSpotlightPrimaryHeader(c *ui.Context, primaryFam inferyard.ModelCatalogFamily, v inferyard.ModelCatalogVariant) {
	t := tokens(c)
	ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		modelIconBox(c, primaryFam.Title, 38, t.Radius.Control)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Wrap().Gap(t.Density.Tight).Children(func() {
				inlineBadge(c, tr(c, "models.catalog.spot.primary_badge"), stateInfo, badgeOptions{Size: sizeSM, Style: badgeSoft})
				renderCatalogCurationBadge(c, primaryFam.CurationTier)
				inlineBadge(c, catalogFitLabel(c, v.Fit.Level), catalogFitStateKind(v.Fit.Level), badgeOptions{Size: sizeSM, Style: badgeSoft})
			})
			truncTextMiddle(c, primaryFam.Title, t.Type.CardTitle, 600, t.Color.FgPrimary, false)
		})
	})
}

func renderCatalogSpotlightMetrics(c *ui.Context, v inferyard.ModelCatalogVariant) {
	t := tokens(c)
	scoreVal, tpsVal := "—", "—"
	if v.Evidence != nil && v.Evidence.Passed != nil && v.Evidence.Total != nil {
		scoreVal = fmt.Sprintf("%d/%d", *v.Evidence.Passed, *v.Evidence.Total)
	}
	if v.Evidence != nil && v.Evidence.SpeedTPS != nil {
		tpsVal = fmt.Sprintf("%.1f tok/s", *v.Evidence.SpeedTPS)
	}
	sunkenColumn(c, t.Density.Row, t.Density.Stack, t.Density.Tight, func() {
		row := ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Section)
		rowFallback := max(float32(180), estimatedContentWidth(c)-t.Density.Stack*2-2)
		if compactForWidth(c, containerWidth(c, row, rowFallback), 420) {
			row.Gap(t.Density.Row)
		}
		row.Children(func() {
			renderCatalogSpotMetric(c, scoreVal, tr(c, "models.catalog.metric.score"))
			renderCatalogSpotMetric(c, tpsVal, tr(c, "models.catalog.metric.speed"))
			renderCatalogSpotMetric(c, catalogHumanSize(v.DownloadBytes), tr(c, "models.catalog.metric.size"))
			ui.Column(c).Grow(1).MinWidth(140).MaxWidthPercent(100).Gap(3).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					truncTextMiddle(c, v.Quantization, t.Type.Caption, 600, t.Color.FgPrimary, false)
					tertiaryCaption(c, v.Engine).SingleLine()
				})
				renderCatalogMemoryBar(c, v.Fit)
			})
		})
	})
}

func (s *viewState) renderCatalogSpotlightPrimary(c *ui.Context, primaryFam inferyard.ModelCatalogFamily, opts unifiedCatalogOpts) {
	t := tokens(c)
	ui.Column(c.Key("spot-primary-" + opts.nodeKey)).Grow(3).MinWidth(280).MaxWidthPercent(100).Children(func() {
		v := primaryFam.BestVariant
		modelCardShellLabeled(c, "spot-primary-card-"+opts.nodeKey, primaryFam.Title, true, func() {
			renderCatalogSpotlightPrimaryHeader(c, primaryFam, v)
			secondaryCaption(c, tr(c, "models.catalog.spot.primary_why"))
			renderCatalogSpotlightMetrics(c, v)
			ui.Spacer(c)
			ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				if inlineButton(c, components.ButtonSecondary, trf(c, "models.catalog.variants_count", "count", len(primaryFam.Variants))).Clicked() {
					s.openModelFamilyDrawer(opts.nodeKey, primaryFam.ID, v.ID)
				}
				ui.Box(c).Grow(1)
				s.renderCatalogVariantCTA(c, primaryFam, v, opts, false)
			})
		}).Grow(1)
	})
}

func (s *viewState) renderCatalogSpotlightSidePicks(c *ui.Context, snap inferyard.ModelCatalogSnapshot, opts unifiedCatalogOpts) {
	t := tokens(c)
	ui.Column(c.Key("spot-sides-" + opts.nodeKey)).Grow(2).MinWidth(240).MaxWidthPercent(100).Gap(t.Density.Row).Children(func() {
		for _, sp := range snap.Spotlight.SidePicks {
			fam, found := findCatalogFamily(snap.Families, sp.FamilyID)
			if !found {
				continue
			}
			s.renderCatalogSpotlightSideCard(c, fam, sp.Role, opts)
		}
	})
}

func (s *viewState) renderCatalogSpotlightSideCard(c *ui.Context, fam inferyard.ModelCatalogFamily, role string, opts unifiedCatalogOpts) {
	t := tokens(c)
	v := fam.BestVariant
	roleLabel := tr(c, "models.catalog.spot."+role)
	box := ui.Column(c.Key("spot-side-"+opts.nodeKey+"-"+fam.ID)).FillWidth().Grow(1).MinWidth(0).Justify(ui.Center).Gap(4).
		Padding(t.Density.Row, t.Density.Stack).Radius(t.Radius.Surface).
		Role(ui.RoleButton).Focusable().Label(roleLabel + " " + fam.Title)
	if box.Hovered() {
		box.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderStrong)
	} else {
		box.Background(t.Color.Surface).Border(1, t.Color.BorderDefault)
	}
	if box.Clicked() {
		s.openModelFamilyDrawer(opts.nodeKey, fam.ID, v.ID)
	}
	metaText := strings.Join(nonEmptyStrings(v.Quantization, v.Engine), "  ")
	var titleEl, metaEl ui.Element
	box.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			inlineBadge(c, roleLabel, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
			inlineBadge(c, catalogFitLabel(c, v.Fit.Level), catalogFitStateKind(v.Fit.Level), badgeOptions{Size: sizeSM, Style: badgeSoft})
		})
		titleEl = truncTextMiddleNoFocus(c, fam.Title, t.Type.Caption, 600, t.Color.FgPrimary, false)
		ui.Row(c).FillWidth().MinWidth(0).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			metaEl = tertiaryCaption(c, metaText).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
			if v.Evidence != nil && v.Evidence.Passed != nil && v.Evidence.Total != nil && v.Evidence.SpeedTPS != nil {
				ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					mutedNum(c, fmt.Sprintf("%d/%d", *v.Evidence.Passed, *v.Evidence.Total)).FontSize(t.Type.ShellDetail).SingleLine()
					mutedNum(c, fmt.Sprintf("%.1f tok/s", *v.Evidence.SpeedTPS)).FontSize(t.Type.ShellDetail).SingleLine()
				})
			}
		})
	})
	tooltipOnParentIfAnyTruncated(c, box,
		truncatedTextCandidate{el: titleEl, text: fam.Title, size: t.Type.Caption, weight: 600},
		truncatedTextCandidate{el: metaEl, text: metaText, size: t.Type.Caption, weight: 400},
	)
}

func renderCatalogSpotMetric(c *ui.Context, value, label string) {
	t := tokens(c)
	ui.Column(c).AlignItems(ui.Start).Shrink(0).Gap(1).Children(func() {
		ui.Text(c, value).FontSize(t.Type.CardTitle).FontWeight(600).FontFeatures("tnum").TextColor(t.Color.FgPrimary).SingleLine()
		tertiaryCaption(c, label).FontSize(t.Type.ShellDetail).SingleLine()
	})
}
