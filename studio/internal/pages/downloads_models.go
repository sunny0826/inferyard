package pages

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) downloadsModelsTab(c *ui.Context) {
	st := s.ensureDownloadsUI()
	t := tokens(c)
	hostPlatform := s.downloadsHostPlatform()
	supported, otherPlatform := splitDownloadableCatalogModels(hostPlatform)

	ui.Column(c.Key("downloads-models-tab")).FillWidth().Gap(t.Density.Section).Children(func() {
		ui.Column(c).MinWidth(0).FillWidth().Gap(t.Density.CardGap).Children(func() {
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Children(func() { heading(c, tr(c, "library.section.catalog_models"), 2) })
				if len(supported) > 0 {
					modelCardSearchControl(c, "catalog-models-search", &s.modelLibrary.catalogQuery, tr(c, "models.search.catalog_placeholder"))
				}
				prev := st.modelSource
				ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight + 2).Children(func() {
					ui.Text(c, tr(c, "downloads.models.source_label")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Shrink(0).SingleLine().Role(ui.RoleNone)
					segmentedControl(c, tr(c, "downloads.models.source_label"), &st.modelSource, []components.NativeSelectOption[string]{
						{Value: "modelscope", Label: "ModelScope"},
						{Value: "huggingface", Label: "Hugging Face"},
					})
				})
				if st.modelSource != prev {
					st.setDirectModelSource(st.modelSource)
				}
			})
			s.modelLibrary.syncCatalogQuery()
			if len(supported) == 0 {
				prettyText(c, tr(c, "downloads.models.none_preset")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				return
			}
			filtered := filterCatalogModels(supported, s.modelLibrary.catalogQuery)
			ui.Column(c.Key("catalog-models-results")).FillWidth().MinHeight(220).Gap(t.Density.CardGap).Transition(sizeHeightTransition(c)).Children(func() {
				if len(filtered) == 0 {
					modelCardSearchNoMatch(c, func() { s.modelLibrary.catalogQuery = "" })
					return
				}
				cols := modelCardGridColumns(c, len(filtered))
				pageItems, _, totalPages := paginateModelSlice(filtered, &s.modelLibrary.catalogPage, modelCardPageSize(cols))
				ui.Grid(c.Key("downloads-models-grid")).FillWidth().Columns(cols).Gap(t.Density.CardGap).Children(func() {
					for _, entry := range pageItems {
						s.catalogModelCard(c, st, entry)
					}
				})
				modelCardPaginationBar(c, "catalog-models-pager", &s.modelLibrary.catalogPage, totalPages, len(filtered))
			})
		})

		if len(otherPlatform) > 0 {
			componentFoldKeyed(c, "downloads-other-platform-models", trf(c, "downloads.models.other_platform_fold", "count", strconv.Itoa(len(otherPlatform))), func() {
				cols := modelCardGridColumns(c, len(otherPlatform))
				ui.Grid(c.Key("downloads-other-models-grid")).FillWidth().Columns(cols).Gap(t.Density.Row).Children(func() {
					for _, entry := range otherPlatform {
						s.otherPlatformModelCard(c, st, entry)
					}
				})
			})
		}

		s.customModelURLFold(c, st)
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
			validatedField(c, validatedFieldOptions{
				Label:       tr(c, "downloads.models.custom_url_label"),
				Description: tr(c, "downloads.models.custom_url_desc"),
				Error:       customModelURLError(st.customModelURL),
				Input: func() {
					el := studioTextBox(c, &st.customModelURL).FillWidth()
					if el.Submitted() {
						submitCustomModel()
					}
				},
			})
			componentFoldKeyed(c, "downloads-custom-model-auth", tr(c, "downloads.models.auth_fold"), func() {
				validatedField(c, validatedFieldOptions{
					Label:       tr(c, "downloads.models.token_env_label"),
					Description: tr(c, "downloads.models.token_env_desc"),
					Error:       tokenNameError(s.tokenEnv),
					Input: func() {
						el := studioTextBox(c, &s.tokenEnv).FillWidth()
						if el.Submitted() {
							submitCustomModel()
						}
					},
				})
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

			hasResolution := resState.resolving || resState.errText != "" || resState.resolved != nil
			collapseReveal(c, "custom-model-resolution-reveal", hasResolution, 0, func() {
				ui.Column(c.Key("custom-model-resolution-body")).FillWidth().
					Transition(sizeHeightTransition(c)).Children(func() {
					switch {
					case resState.resolving:
						prettyText(c, tr(c, "downloads.models.resolving")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					case resState.errText != "":
						prettyText(c, resState.errText).FontSize(t.Type.Caption).TextColor(stateColor(c, stateDanger))
					case resState.resolved != nil:
						sizeText := tr(c, "downloads.size.unknown")
						if resState.resolved.Bytes != nil && *resState.resolved.Bytes > 0 {
							sizeText = catalogHumanSize(*resState.resolved.Bytes)
						}
						applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
							ui.Text(c, trf(c, "downloads.models.resolved_revision", "revision", resState.resolved.Revision)).Selectable().FontSize(t.Type.Caption).FontFeatures("tnum")
							ui.Text(c, trf(c, "downloads.models.resolved_file", "filename", resState.resolved.Filename, "size", sizeText)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
								ui.Text(c, trf(c, "downloads.models.resolved_pinned_url", "url", resState.resolved.PinnedURL)).Grow(1).MinWidth(0).Selectable().FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
								outlineIconButton(c, remixicon.Copy, tr(c, "downloads.models.copy_pinned_url")).Shrink(0).OnClick(func() {
									s.copyDownloadText(c, tr(c, "downloads.copy_subject.pinned_url"), resState.resolved.PinnedURL)
								})
							})
						})
					}
				})
			})
		})
	})
}
