package pages

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

type downloadsUIState struct {
	activeTab               int
	hostPlatform            string
	selectedRelease         map[string]string
	selectedPlatform        map[string]string
	selectedBuild           map[string]string
	drawerStableOnly        bool
	engineDrawerOpen        bool
	engineDrawerFamilyID    string
	modelSource             string
	polystrataModelSource   string
	sourceCustomized        bool
	starterChoice           int
	starterAltOpen          bool
	starterExpandedOverride *bool
	modelDrawerOpen         bool
	modelDrawerID           string
	customEngineURL         string
	customModelURL          string
	customModelResolve      *modelResolveState
}

func (s *viewState) ensureDownloadsUI() *downloadsUIState {
	defaultSource := s.effectiveDownloadSource()
	if s.downloadsUI == nil {
		s.downloadsUI = &downloadsUIState{
			modelSource:           defaultSource,
			polystrataModelSource: defaultSource,
		}
	}
	st := s.downloadsUI
	if st.selectedRelease == nil {
		st.selectedRelease = map[string]string{}
	}
	if st.selectedPlatform == nil {
		st.selectedPlatform = map[string]string{}
	}
	if st.selectedBuild == nil {
		st.selectedBuild = map[string]string{}
	}
	if st.modelSource != core.DownloadSourceModelScope && st.modelSource != core.DownloadSourceHuggingFace {
		st.modelSource = defaultSource
	}
	if st.polystrataModelSource != core.DownloadSourceModelScope && st.polystrataModelSource != core.DownloadSourceHuggingFace && st.polystrataModelSource != "auto" {
		st.polystrataModelSource = defaultSource
	}
	if st.customModelResolve == nil {
		st.customModelResolve = &modelResolveState{mailbox: &modelResolveMailbox{}}
	} else if st.customModelResolve.mailbox == nil {
		st.customModelResolve.mailbox = &modelResolveMailbox{}
	}
	return st
}

func (s *viewState) downloadsHostPlatform() string {
	st := s.ensureDownloadsUI()
	if strings.TrimSpace(st.hostPlatform) != "" {
		return st.hostPlatform
	}
	return core.CurrentPlatform()
}

func (s *viewState) engineCatalogRegistry() *core.EngineCatalogRegistry {
	if s.engineCatalog != nil {
		return s.engineCatalog
	}
	return core.DefaultEngineCatalog()
}

func (st *downloadsUIState) openEngineDrawer(familyID, releaseID, platform, buildID string) {
	st.modelDrawerOpen = false
	st.engineDrawerOpen = true
	st.engineDrawerFamilyID = familyID
	if releaseID != "" {
		st.selectedRelease[familyID] = releaseID
	}
	if platform != "" {
		st.selectedPlatform[familyID] = platform
	}
	if buildID != "" {
		st.selectedBuild[familyID] = buildID
	}
}

func (st *downloadsUIState) openModelDrawer(entryID string) {
	st.engineDrawerOpen = false
	st.modelDrawerOpen = true
	st.modelDrawerID = entryID
}

func (st *downloadsUIState) applyDefaultModelSource(source string) {
	normalized := core.NormalizeDownloadSource(source)
	st.modelSource = normalized
	st.polystrataModelSource = normalized
	st.sourceCustomized = false
}

func (st *downloadsUIState) setDirectModelSource(source string) {
	source = core.NormalizeDownloadSource(source)
	st.modelSource = source
	st.polystrataModelSource = source
	st.sourceCustomized = true
}

func (st *downloadsUIState) setPolystrataModelSource(source string) {
	if source != core.DownloadSourceModelScope && source != core.DownloadSourceHuggingFace {
		source = "auto"
	}
	st.polystrataModelSource = source
	if source == core.DownloadSourceModelScope || source == core.DownloadSourceHuggingFace {
		st.modelSource = source
	}
	st.sourceCustomized = true
}

func (s *viewState) downloadActive(kind string) bool {
	for _, task := range s.downloads {
		if (task.Kind == kind || kind == "engine" && task.Kind == "engine_install") && task.State == "downloading" {
			return true
		}
	}
	return false
}

func (s *viewState) acquireModelSource(source, tokenEnv string) {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" || !core.IsSupportedModelURL(trimmed) {
		return
	}
	if tokenEnv != "" && !environmentName.MatchString(tokenEnv) {
		return
	}
	if s.simulate(previewDownload{kind: "model", source: trimmed}) {
		return
	}
	s.workDownload(func() (string, *core.ApiError) {
		_, e := s.service.CreateOrResolveModelDownload(s.ctx, core.CreateDownloadRequest{SourceUrl: trimmed}, tokenEnv)
		return l10n.TR("downloads.toast.queued"), e
	})
}

func (s *viewState) acquireEngine(source, name string) {
	if downloadURLError(source) != "" {
		return
	}
	if s.simulate(previewDownload{kind: "engine", source: source, name: name}) {
		return
	}
	s.workDownload(func() (string, *core.ApiError) {
		_, e := s.service.CreateEngineDownload(source, name)
		return l10n.TR("downloads.toast.queued"), e
	})
}

func (s *viewState) acquireManagedEngine(family core.EngineFamilyCatalog, release core.EngineRelease, build core.EnginePlatformBuild) {
	req := core.ManagedEngineInstallRequest{Family: family.ID, ReleaseID: release.ID, BuildID: build.ID}
	source := build.PrimaryURL()
	if source == "" {
		source = release.ReleaseURL
	}
	op := previewDownload{
		kind: "engine_install", source: source, name: family.ID + "-" + strings.TrimPrefix(release.Version, "v"),
		family: family.ID, version: release.Version, releaseID: release.ID, buildID: build.ID,
	}
	if s.simulate(op) {
		return
	}
	s.workDownload(func() (string, *core.ApiError) {
		_, e := s.service.CreateManagedEngineInstall(s.ctx, req)
		return l10n.TR("downloads.toast.queued"), e
	})
}

func (s *viewState) copyDownloadText(c *ui.Context, label, value string) {
	s.copyDownloadTextThen(c, label, value, nil)
}

func (s *viewState) copyDownloadTextThen(c *ui.Context, label, value string, onCopied func()) {
	s.copyToClipboard(c, value, trf(c, "downloads.toast.copied_preview", "label", label), l10n.TRf("downloads.toast.copied", "label", label), l10n.TRf("downloads.toast.copy_failed", "label", label), onCopied)
}

func (s *viewState) openDownloadURL(c *ui.Context, label, rawURL string) {
	if !strings.HasPrefix(rawURL, "https://") {
		return
	}
	if s.preview != nil {
		s.enqueueStatusToast(trf(c, "downloads.toast.opened_url_preview", "label", label))
		return
	}
	c.OpenURLThen(rawURL, func(err error) {
		if err != nil {
			s.enqueueErrorToast(l10n.TR("downloads.toast.open_url_failed"))
			return
		}
		s.enqueueStatusToast(l10n.TRf("downloads.toast.opened_url", "label", label))
	})
}

func downloadURLError(value string) string {
	if value == "" {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return l10n.TR("downloads.validation.https_url")
	}
	return ""
}

func catalogHumanSize(bytes int64) string {
	switch {
	case bytes <= 0:
		return l10n.TR("downloads.size.unknown")
	case bytes >= 1073741824:
		return fmt.Sprintf("%.2f GiB", float64(bytes)/1073741824)
	case bytes >= 1048576:
		return fmt.Sprintf("%.2f MiB", float64(bytes)/1048576)
	case bytes >= 1024:
		return fmt.Sprintf("%.1f KiB", float64(bytes)/1024)
	}
	return fmt.Sprintf("%d B", bytes)
}

type catalogModelsBrowserSpec struct {
	keyPrefix       string
	resultsKey      string
	headingText     string
	supported       []core.CatalogEntry
	otherPlatform   []core.CatalogEntry
	source          *string
	onSourceChange  func(string)
	emptyPresetText string
	renderCard      func(core.CatalogEntry)
	renderOtherCard func(core.CatalogEntry)
}

func (s *viewState) renderCatalogModelsBrowser(c *ui.Context, spec catalogModelsBrowserSpec) {
	t := tokens(c)
	ui.Column(c.Key(spec.keyPrefix+"-section")).MinWidth(0).FillWidth().Gap(t.Density.CardGap).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Children(func() { heading(c, spec.headingText, 2) })
			if len(spec.supported) > 0 {
				modelCardSearchControl(c, spec.keyPrefix+"-search", &s.modelLibrary.catalogQuery, tr(c, "models.search.catalog_placeholder"))
			}
			modelSourceSegmented(c, tr(c, "downloads.models.source_label"), spec.source, "ModelScope", spec.onSourceChange)
		})
		s.modelLibrary.syncCatalogQuery()
		if len(spec.supported) == 0 && spec.emptyPresetText != "" {
			prettyText(c, spec.emptyPresetText).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			return
		}
		filtered := filterCatalogModels(spec.supported, s.modelLibrary.catalogQuery)
		ui.Column(c.Key(spec.resultsKey)).FillWidth().MinHeight(220).Gap(t.Density.CardGap).Transition(sizeHeightTransition(c)).Children(func() {
			if len(filtered) == 0 {
				modelCardSearchNoMatch(c, func() { s.modelLibrary.catalogQuery = "" })
				return
			}
			cols := modelCardGridColumns(c, len(filtered))
			pageItems, _, totalPages := paginateModelSlice(filtered, &s.modelLibrary.catalogPage, modelCardPageSize(cols))
			ui.Grid(c.Key(spec.keyPrefix+"-grid")).FillWidth().Columns(cols).Gap(t.Density.CardGap).Children(func() {
				for _, entry := range pageItems {
					spec.renderCard(entry)
				}
			})
			modelCardPaginationBar(c, spec.keyPrefix+"-pager", &s.modelLibrary.catalogPage, totalPages, len(filtered))
		})
	})

	if len(spec.otherPlatform) > 0 {
		componentFoldKeyed(c, spec.keyPrefix+"-other-platform", trf(c, "downloads.models.other_platform_fold", "count", strconv.Itoa(len(spec.otherPlatform))), func() {
			cols := modelCardGridColumns(c, len(spec.otherPlatform))
			ui.Grid(c.Key(spec.keyPrefix+"-other-grid")).FillWidth().Columns(cols).Gap(t.Density.Row).Children(func() {
				for _, entry := range spec.otherPlatform {
					spec.renderOtherCard(entry)
				}
			})
		})
	}
}

func (s *viewState) downloadsModelsTab(c *ui.Context) {
	st := s.ensureDownloadsUI()
	t := tokens(c)
	supported, otherPlatform := splitDownloadableCatalogModels(s.downloadsHostPlatform())

	ui.Column(c.Key("downloads-models-tab")).FillWidth().Gap(t.Density.Section).Children(func() {
		s.renderCatalogModelsBrowser(c, catalogModelsBrowserSpec{
			keyPrefix:       "catalog-models",
			resultsKey:      "catalog-models-results",
			headingText:     tr(c, "library.section.catalog_models"),
			supported:       supported,
			otherPlatform:   otherPlatform,
			source:          &st.modelSource,
			onSourceChange:  st.setDirectModelSource,
			emptyPresetText: tr(c, "downloads.models.none_preset"),
			renderCard:      func(e core.CatalogEntry) { s.catalogModelCard(c, st, e) },
			renderOtherCard: func(e core.CatalogEntry) { s.otherPlatformModelCard(c, st, e) },
		})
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
			resState.resolving, resState.resolved, resState.errText = false, pending.resolved, pending.errText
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
			monoFieldWithSubmit(c, tr(c, "downloads.models.custom_url_label"), tr(c, "downloads.models.custom_url_desc"), "", customModelURLError(st.customModelURL), &st.customModelURL, submitCustomModel)
			componentFoldKeyed(c, "downloads-custom-model-auth", tr(c, "downloads.models.auth_fold"), func() {
				monoFieldWithSubmit(c, tr(c, "downloads.models.token_env_label"), tr(c, "downloads.models.token_env_desc"), "", tokenNameError(s.tokenEnv), &s.tokenEnv, submitCustomModel)
			})

			tokenOK = tokenNameError(s.tokenEnv) == ""
			urlValid = trimmed != "" && customModelURLError(trimmed) == "" && tokenOK
			canResolve := !s.busy && !resState.resolving && trimmed != "" && core.IsResolvableModelURL(trimmed) && tokenOK
			ui.Row(c).FillWidth().Wrap().Justify(ui.End).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				outlineButton(c, tr(c, "downloads.models.resolve_url")).Disabled(!canResolve).OnClick(func() {
					s.triggerModelResolve(resState, trimmed, tokenEnv)
				})
				primaryButton(c, tr(c, "common.action.download_model")).Label(tr(c, "downloads.models.download_custom_label")).Disabled(s.busy || !urlValid).OnClick(submitCustomModel)
			})

			hasResolution := resState.resolving || resState.errText != "" || resState.resolved != nil
			collapseReveal(c, "custom-model-resolution-reveal", hasResolution, 0, func() {
				ui.Column(c.Key("custom-model-resolution-body")).FillWidth().Transition(sizeHeightTransition(c)).Children(func() {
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
