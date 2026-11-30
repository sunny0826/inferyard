package pages

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
)

func (s *viewState) downloadsModelsTab(c *ui.Context) {
	st := s.ensureDownloadsUI()
	t := tokens(c)
	hostPlatform := s.downloadsHostPlatform()

	var supported, otherPlatform []core.CatalogEntry
	for _, entry := range core.Catalog() {
		if entry.Kind != core.CatalogModel || !entry.Downloadable() {
			continue
		}
		if entry.Platform == "any" || entry.Platform == hostPlatform {
			supported = append(supported, entry)
		} else {
			otherPlatform = append(otherPlatform, entry)
		}
	}

	ui.Column(c.Key("downloads-models-tab")).FillWidth().Gap(t.Density.Section).Children(func() {
		applyMaterial(c, ui.Column(c).MinWidth(0).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Children(func() { heading(c, tr(c, "library.section.catalog_models"), 2) })
				prev := st.modelSource
				segmentedControl(c, tr(c, "downloads.models.source_label"), &st.modelSource, []components.NativeSelectOption[string]{
					{Value: "huggingface", Label: "Hugging Face"},
					{Value: "modelscope", Label: "ModelScope"},
				})
				if st.modelSource != prev {
					st.setDirectModelSource(st.modelSource)
				}
			})
			if len(supported) == 0 {
				ui.Text(c, tr(c, "downloads.models.none_preset")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				return
			}
			ui.Column(c).FillWidth().Children(func() {
				ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
				for i, entry := range supported {
					if i > 0 {
						ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
					}
					s.modelCatalogRow(c, st, entry)
				}
			})
		})

		if len(otherPlatform) > 0 {
			componentFoldKeyed(c, "downloads-other-platform-models", trf(c, "downloads.models.other_platform_fold", "count", strconv.Itoa(len(otherPlatform))), func() {
				ui.Column(c).FillWidth().Children(func() {
					for i, entry := range otherPlatform {
						if i > 0 {
							ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
						}
						s.otherPlatformModelRow(c, st, entry)
					}
				})
			})
		}

		s.customModelURLFold(c, st)
	})
}

func (s *viewState) modelCatalogRow(c *ui.Context, st *downloadsUIState, entry core.CatalogEntry) {
	t := tokens(c)
	activeURL, activeSourceLabel := modelCatalogSource(entry, st.modelSource)
	downloaded := s.isModelEntryDownloaded(entry)
	downloading := s.isModelEntryDownloading(entry)
	sizeText := tr(c, "downloads.models.dir_weights")
	if entry.Bytes > 0 {
		sizeText = catalogHumanSize(entry.Bytes)
	}
	title := modelCatalogTitle(entry)

	row := ui.Row(c.Key("downloads-model-"+entry.ID)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(t.Density.Stack, t.Density.Tight).Radius(t.Radius.Control)
	if st.modelDrawerOpen && st.modelDrawerID == entry.ID {
		row.Background(t.Color.AccentSelection)
	}
	row.Children(func() {
		modelIconBox(c, title+" "+entry.ID+" "+entry.URL, 36, t.Radius.Control)
		ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, title).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).SingleLine()
				inlineBadge(c, core.ModelFormatLabel(modelCatalogFormat(entry)), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
				if downloaded {
					inlineBadge(c, tr(c, "downloads.metric.downloaded"), stateSuccess, badgeOptions{Style: badgeSoft, Size: sizeSM})
				} else if downloading {
					inlineBadge(c, tr(c, "downloads.stage.downloading"), stateActive, badgeOptions{Style: badgeSoft, Size: sizeSM})
				}
			})
			meta := joinParts([]string{modelCatalogEngineLabel(entry), sizeText, activeSourceLabel})
			ui.Text(c, meta).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
			outlineIconButton(c, reicon.Info, tr(c, "downloads.models.details_urls")).Label(trf(c, "downloads.models.details_label", "id", entry.ID)).OnClick(func() {
				st.openModelDrawer(entry.ID)
			})
			if downloading {
				outlineIconButton(c, reicon.Download, tr(c, "downloads.action.downloading")).Label(trf(c, "downloads.models.download_label", "id", entry.ID)).Disabled(true)
			} else {
				s.modelDownloadIconButton(c, tr(c, "downloads.action.download")).Label(trf(c, "downloads.models.download_label", "id", entry.ID)).Disabled(s.busy).OnClick(func() {
					s.acquireModelSource(activeURL, "")
				})
			}
		})
	})
}

func (s *viewState) modelDownloadIconButton(c *ui.Context, label string) ui.Element {
	if s.downloadPrimaryKind() == "model" {
		return primaryIconButton(c, reicon.Download, label)
	}
	return outlineIconButton(c, reicon.Download, label)
}

func (s *viewState) otherPlatformModelRow(c *ui.Context, st *downloadsUIState, entry core.CatalogEntry) {
	t := tokens(c)
	title := modelCatalogTitle(entry)
	row := ui.Row(c.Key("downloads-other-model-"+entry.ID)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(t.Density.Stack, t.Density.Tight).Radius(t.Radius.Control)
	if st.modelDrawerOpen && st.modelDrawerID == entry.ID {
		row.Background(t.Color.AccentSelection)
	}
	row.Children(func() {
		modelIconBox(c, title+" "+entry.ID+" "+entry.URL, 36, t.Radius.Control)
		ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, title).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).SingleLine()
				inlineBadge(c, core.ModelFormatLabel(modelCatalogFormat(entry)), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
			})
			ui.Text(c, trf(c, "downloads.platform.supported_line", "platforms", core.PlatformLabel(entry.Platform))).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		})
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(func() {
			outlineIconButton(c, reicon.Info, tr(c, "downloads.models.details_urls")).Label(trf(c, "downloads.models.details_label", "id", entry.ID)).OnClick(func() {
				st.openModelDrawer(entry.ID)
			})
		})
	})
}

func (s *viewState) customModelURLFold(c *ui.Context, st *downloadsUIState) {
	t := tokens(c)
	resState := st.customModelResolve

	componentFoldKeyed(c, "downloads-custom-model-url", tr(c, "downloads.models.custom_url_fold"), func() {
		trimmed := strings.TrimSpace(st.customModelURL)
		tokenEnv := s.tokenEnv
		if resState.source != trimmed || resState.tokenEnv != tokenEnv {
			resState.invalidate(trimmed, tokenEnv)
		}
		resState.mailbox.mu.Lock()
		pending := resState.mailbox.pending
		resState.mailbox.pending = nil
		resState.mailbox.mu.Unlock()
		if pending != nil && pending.reqID == resState.reqID && pending.source == trimmed && pending.tokenEnv == tokenEnv {
			resState.resolving = false
			resState.resolved = pending.resolved
			resState.errText = pending.errText
		}

		ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
			tokenOK := tokenNameError(s.tokenEnv) == ""
			urlValid := trimmed != "" && customModelURLError(trimmed) == "" && tokenOK
			submitCustomModel := func() {
				if s.busy || !urlValid {
					return
				}
				source := trimmed
				if resState.resolved != nil && resState.resolved.PinnedURL != "" {
					source = resState.resolved.PinnedURL
				}
				s.acquireModelSource(source, s.tokenEnv)
			}
			fieldWithSubmit(c, tr(c, "downloads.models.custom_url_label"), &st.customModelURL, submitCustomModel).
				Description(tr(c, "downloads.models.custom_url_desc")).
				Error(customModelURLError(st.customModelURL))
			componentFoldKeyed(c, "downloads-custom-model-auth", tr(c, "downloads.models.auth_fold"), func() {
				fieldWithSubmit(c, tr(c, "downloads.models.token_env_label"), &s.tokenEnv, submitCustomModel).
					Description(tr(c, "downloads.models.token_env_desc")).
					Error(tokenNameError(s.tokenEnv))
			})

			tokenOK = tokenNameError(s.tokenEnv) == ""
			urlValid = trimmed != "" && customModelURLError(trimmed) == "" && tokenOK
			canResolve := !s.busy && !resState.resolving && trimmed != "" && core.IsResolvableModelURL(trimmed) && tokenOK
			ui.Row(c).FillWidth().Wrap().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				outlineButton(c, tr(c, "downloads.models.resolve_url")).Disabled(!canResolve).OnClick(func() {
					s.triggerModelResolve(resState, trimmed, tokenEnv)
				})
				primaryButton(c, tr(c, "downloads.models.download_button")).Label(tr(c, "downloads.models.download_custom_label")).Disabled(s.busy || !urlValid).OnClick(submitCustomModel)
			})

			switch {
			case resState.resolving:
				ui.Text(c, tr(c, "downloads.models.resolving")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			case resState.errText != "":
				ui.Text(c, resState.errText).FontSize(t.Type.Caption).TextColor(stateColor(c, stateDanger))
			case resState.resolved != nil:
				sizeText := tr(c, "downloads.size.unknown")
				if resState.resolved.Bytes != nil && *resState.resolved.Bytes > 0 {
					sizeText = catalogHumanSize(*resState.resolved.Bytes)
				}
				applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
					ui.Text(c, trf(c, "downloads.models.resolved_revision", "revision", resState.resolved.Revision)).Selectable().FontSize(t.Type.Caption)
					ui.Text(c, trf(c, "downloads.models.resolved_file", "filename", resState.resolved.Filename, "size", sizeText)).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
						ui.Text(c, trf(c, "downloads.models.resolved_pinned_url", "url", resState.resolved.PinnedURL)).Grow(1).MinWidth(0).Selectable().FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
						outlineIconButton(c, reicon.Copy, tr(c, "downloads.models.copy_pinned_url")).Shrink(0).OnClick(func() {
							s.copyDownloadText(c, tr(c, "downloads.copy_subject.pinned_url"), resState.resolved.PinnedURL)
						})
					})
				})
			}
		})
	})
}
