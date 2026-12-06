package pages

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func modelSourceSegmented(c *ui.Context, label string, source *string, mirrorLabel string, onChange func(string)) {
	t := tokens(c)
	if mirrorLabel == "" {
		mirrorLabel = "ModelScope"
	}
	prev := *source
	ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight + 2).Children(func() {
		ui.Text(c, tr(c, "downloads.models.source_label")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Shrink(0).SingleLine().Role(ui.RoleNone)
		segmentedControl(c, label, source, []components.NativeSelectOption[string]{
			{Value: core.DownloadSourceModelScope, Label: mirrorLabel},
			{Value: core.DownloadSourceHuggingFace, Label: "Hugging Face"},
		})
	})
	if onChange != nil && *source != prev {
		onChange(*source)
	}
}

type catalogModelDrawerOpts struct {
	drawerKey      string
	scrollKey      string
	entry          core.CatalogEntry
	source         *string
	onSourceChange func(string)
	hostPlatform   string
	isRemote       bool
	copyURL        func(string)
	copySHA        func(string)
	renderCTA      func(activeURL string)
}

func (s *viewState) renderCatalogModelDrawer(c *ui.Context, open *bool, opts catalogModelDrawerOpts) {
	entry := opts.entry
	title := modelCatalogTitle(entry)
	drawerTitle := tr(c, "downloads.model_drawer.title")
	isStrataPack := !opts.isRemote && entry.Format == "strata_pack"
	activeURL, activeSourceLabel := modelCatalogSource(entry, *opts.source)
	usingMirror := entry.MirrorURL != "" && *opts.source == core.DownloadSourceModelScope
	versionText := core.PinnedSourceRevision(activeURL)
	if versionText == "" {
		versionText = entry.Revision
	}
	if versionText == "" {
		versionText = tr(c, "downloads.model_drawer.auto_resolve")
	}

	drawer(c.Key(opts.drawerKey), open, drawerOptions{
		Label: drawerTitle,
		Title: title,
		Width: c.Theme().Space(145),
	}, func(ui.Element) {
		t := tokens(c)
		drawerScrollScaffold(c, opts.scrollKey, func() {
			if entry.MirrorURL != "" || isStrataPack {
				mirrorLabel := modelCatalogMirrorLabel(entry)
				if opts.isRemote {
					mirrorLabel = remoteDownloadSourceLabel(core.DownloadSourceModelScope)
				}
				modelSourceSegmented(c, tr(c, "downloads.model_drawer.source_label"), opts.source, mirrorLabel, opts.onSourceChange)
			}
			if !opts.isRemote && entry.Summary != "" {
				prettyText(c, entry.Summary).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			}
			ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
				if !opts.isRemote && entry.Publisher != "" {
					keyValueRow(c, tr(c, "downloads.model_drawer.field.publisher"), entry.Publisher, false)
				}
				keyValueRow(c, tr(c, "downloads.model_drawer.field.format"), core.ModelFormatLabel(modelCatalogFormat(entry)), false)
				if !opts.isRemote && entry.Parameters != "" {
					keyValueRow(c, tr(c, "downloads.model_drawer.field.parameters"), entry.Parameters, true)
				}
				if !opts.isRemote && entry.Quantization != "" {
					keyValueRow(c, tr(c, "downloads.model_drawer.field.quantization"), entry.Quantization, false)
				}
				keyValueRow(c, tr(c, "downloads.model_drawer.field.engines"), modelCatalogEngineLabel(entry), false)
				keyValueRow(c, tr(c, "downloads.model_drawer.field.platform"), core.PlatformLabel(entry.Platform), false)
				if entry.Bytes > 0 {
					keyValueRow(c, tr(c, "downloads.model_drawer.field.file_size"), catalogHumanSize(entry.Bytes), true)
				}
				if !opts.isRemote && entry.MinRAMBytes > 0 {
					keyValueRow(c, tr(c, "downloads.model_drawer.field.recommended_ram"), formatDownloadBytes(entry.MinRAMBytes), true)
				}
				if !opts.isRemote && entry.RecommendedContext > 0 {
					keyValueRow(c, tr(c, "downloads.model_drawer.field.recommended_context"), starterContextShort(entry.RecommendedContext), true)
				}
				keyValueRow(c, tr(c, "downloads.model_drawer.field.version"), versionText, !opts.isRemote)
			})
			if !opts.isRemote && entry.Platform != "any" && entry.Platform != opts.hostPlatform {
				compactNotice(c, stateWarning, trf(c, "downloads.model_drawer.platform_mismatch", "platform", core.PlatformLabel(entry.Platform)))
			}

			if isStrataPack {
				cmd := fmt.Sprintf("inferyard model acquire-polystrata --installation %s --family %s --model %s --context %d --model-source %s",
					s.polystrataInstalledCLIPath(), entry.PolystrataFamily, entry.PolystrataModel, entry.RecommendedContext, *opts.source)
				heading(c, tr(c, "downloads.model_drawer.cli_acquire"), 3)
				applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Inset), materialInset).Children(func() {
					ui.Text(c, cmd).Grow(1).MinWidth(0).Selectable().FontSize(t.Type.Caption)
					outlineIconButton(c, remixicon.Copy, tr(c, "downloads.action.copy_cmd")).OnClick(func() {
						s.copyDownloadText(c, tr(c, "downloads.copy_subject.install_cmd"), cmd)
					})
				})
			} else {
				heading(c, tr(c, "downloads.engine_drawer.section.urls"), 3)
				hasSHA := !usingMirror && activeURL == entry.URL && entry.SHA256 != ""
				applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
					ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
						balancedText(c, activeSourceLabel).Bold()
						if !opts.isRemote && entry.Bytes > 0 {
							badge(c, catalogHumanSize(entry.Bytes), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
						}
					})
					ui.Text(c, activeURL).Selectable().FontSize(t.Type.Caption)
					collapseReveal(c, opts.drawerKey+"-sha-"+entry.ID, hasSHA, 0, func() {
						ui.Text(c, trf(c, "downloads.engine_drawer.sha256_value", "sha256", entry.SHA256)).
							Selectable().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
					})
					studioTooltipGroup(c, ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
						outlineIconButton(c, remixicon.Copy, tr(c, "common.copy_url")).
							Label(trf(c, "downloads.model_drawer.copy_url_label", "id", entry.ID)).OnClick(func() { opts.copyURL(activeURL) })
						if opts.isRemote || entry.SHA256 != "" {
							outlineIconButton(c, remixicon.Copy, tr(c, "downloads.action.copy_sha256")).
								Label(trf(c, "downloads.model_drawer.copy_sha256_label", "id", entry.ID)).
								Disabled(!hasSHA).OnClick(func() { opts.copySHA(entry.SHA256) })
						}
						outlineIconButton(c, remixicon.ExternalLink, tr(c, "downloads.action.open_link")).
							Label(trf(c, "downloads.model_drawer.open_link_label", "id", entry.ID)).OnClick(func() { s.openDownloadURL(c, title, activeURL) })
					})
				})
			}
		}, nil)
		ui.Column(c.Key(opts.drawerKey+"-footer")).FillWidth().Shrink(0).Gap(t.Density.Row).Children(func() {
			cardDivider(c)
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				repoURL := modelCatalogRepoURL(activeURL)
				if !opts.isRemote && repoURL == "" && strings.TrimSpace(entry.HomepageURL) != "" {
					repoURL = strings.TrimSpace(entry.HomepageURL)
				}
				if repoURL != "" && repoURL != activeURL {
					outlineButton(c, tr(c, "downloads.model_drawer.open_repo")).OnClick(func() { s.openDownloadURL(c, title, repoURL) })
				}
				if opts.isRemote && button(c, tr(c, "common.close")).Clicked() {
					*open = false
				}
				ui.Box(c).Grow(1)
				if opts.renderCTA != nil {
					opts.renderCTA(activeURL)
				}
			})
		})
	})
}

func (s *viewState) downloadsModelDrawer(c *ui.Context) {
	st := s.ensureDownloadsUI()
	entry, ok := core.CatalogEntryByID(st.modelDrawerID)
	if !st.modelDrawerOpen || !ok || entry.Kind != core.CatalogModel {
		st.modelDrawerOpen = false
		drawerTitle := tr(c, "downloads.model_drawer.title")
		drawer(c.Key("downloads-model-detail-drawer"), &st.modelDrawerOpen, drawerOptions{Label: drawerTitle, Title: drawerTitle}, nil)
		return
	}
	isStrataPack := entry.Format == "strata_pack"
	s.renderCatalogModelDrawer(c, &st.modelDrawerOpen, catalogModelDrawerOpts{
		drawerKey:      "downloads-model-detail-drawer",
		scrollKey:      "downloads-model-drawer-scroll",
		entry:          entry,
		source:         &st.modelSource,
		onSourceChange: st.setDirectModelSource,
		hostPlatform:   s.downloadsHostPlatform(),
		copyURL:        func(u string) { s.copyDownloadText(c, tr(c, "downloads.engine_drawer.section.urls"), u) },
		copySHA:        func(sha string) { s.copyDownloadText(c, "SHA-256", sha) },
		renderCTA: func(activeURL string) {
			downloading := s.isModelEntryDownloading(entry)
			ctaVariant, ctaLabel, ctaDisabled := components.ButtonPrimary, tr(c, "downloads.model_drawer.download_this"), s.busy
			if downloading {
				ctaVariant, ctaLabel, ctaDisabled = components.ButtonSecondary, tr(c, "downloads.action.downloading"), true
			}
			dlBtn := morphingLabelButton(c, "model-drawer-download-cta", ctaVariant, sizeMD, ctaLabel).
				Label(trf(c, "downloads.model_drawer.download_this_label", "id", entry.ID)).Disabled(ctaDisabled)
			if !downloading && dlBtn.Clicked() {
				if isStrataPack {
					st.modelDrawerOpen = false
					s.acquirePolystrataModelEntry(entry, st.modelSource)
				} else {
					s.acquireModelSource(activeURL, "")
				}
			}
		},
	})
}

func (s *viewState) polystrataInstalledCLIPath() string {
	quote := func(p string) string {
		if strings.ContainsAny(p, " \t") {
			return fmt.Sprintf("%q", p)
		}
		return p
	}
	fallback := ""
	for _, eng := range s.registry.Engines {
		if eng.Family != "polystrata" || strings.TrimSpace(eng.Path) == "" {
			continue
		}
		p := strings.TrimSpace(eng.Path)
		if s.eligibility(eng.Name).State == core.EngineCheckEligible {
			return quote(p)
		}
		if fallback == "" {
			fallback = p
		}
	}
	if fallback != "" {
		return quote(fallback)
	}
	return "./polystrata/installation.json"
}

func modelTaskMatchesEntry(task core.DownloadTask, entry core.CatalogEntry) bool {
	if entry.Format == "strata_pack" {
		want := "polystrata://" + strings.TrimSpace(entry.PolystrataFamily) + "/" + strings.TrimSpace(entry.PolystrataModel)
		if task.Kind == "polystrata_model" {
			return strings.EqualFold(strings.TrimSpace(task.SourceUrl), want)
		}
		return task.Kind == "polystrata" && task.State == "downloading" && task.RequestedSourceUrl != "" &&
			strings.EqualFold(strings.TrimSpace(task.RequestedSourceUrl), want)
	}
	if task.Kind != "model" {
		return false
	}
	for _, src := range []string{task.SourceUrl, task.RequestedSourceUrl} {
		if src != "" && (src == entry.URL || (entry.MirrorURL != "" && src == entry.MirrorURL)) {
			return true
		}
	}
	return false
}

func modelAssetMatchesOutDir(assetPath, outDir string) bool {
	asset, dir := filepath.Clean(strings.TrimSpace(assetPath)), filepath.Clean(strings.TrimSpace(outDir))
	if asset == "" || dir == "" || asset == "." || dir == "." {
		return false
	}
	rel, err := filepath.Rel(dir, asset)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)))
}

func (s *viewState) isModelEntryDownloaded(entry core.CatalogEntry) bool {
	if entry.Format == "strata_pack" {
		fam, size := strings.ToLower(strings.TrimSpace(entry.PolystrataFamily)), strings.ToLower(strings.TrimSpace(entry.PolystrataModel))
		availableByPath := map[string]bool{}
		for _, m := range s.registry.Models {
			if !m.Available || m.Format != "strata_pack" {
				continue
			}
			if cleaned := cleanMatchPath(m.Path); cleaned != "" {
				availableByPath[cleaned] = true
			}
			if strataAssetMatches(strataAssetPrimaryText(m), fam, size) {
				return true
			}
		}
		for _, task := range s.downloads {
			if task.State == "done" && task.ModelConfigPath != nil && modelTaskMatchesEntry(task, entry) && availableByPath[cleanMatchPath(*task.ModelConfigPath)] {
				return true
			}
		}
		return false
	}
	for _, task := range s.downloads {
		if task.State != "done" || !modelTaskMatchesEntry(task, entry) {
			continue
		}
		for _, m := range s.registry.Models {
			if m.Available && modelAssetMatchesOutDir(m.Path, task.OutDir) {
				return true
			}
		}
	}
	return false
}

func (s *viewState) isModelEntryDownloading(entry core.CatalogEntry) bool {
	for _, task := range s.downloads {
		if task.State == "downloading" && modelTaskMatchesEntry(task, entry) && s.downloadTaskInCurrentWorkspace(task) {
			return true
		}
	}
	return false
}

func modelCatalogMirrorLabel(entry core.CatalogEntry) string {
	if entry.MirrorLabel != "" {
		return entry.MirrorLabel
	}
	return "ModelScope"
}

func modelCatalogSource(entry core.CatalogEntry, source string) (activeURL, activeLabel string) {
	if entry.Format == "strata_pack" {
		if source == "modelscope" {
			return entry.HomepageURL, "ModelScope"
		}
		return entry.HomepageURL, "Hugging Face"
	}
	if source == "modelscope" && entry.MirrorURL != "" {
		return entry.MirrorURL, modelCatalogMirrorLabel(entry)
	}
	return entry.URL, "Hugging Face"
}

func modelCatalogTitle(entry core.CatalogEntry) string {
	title := entry.Title
	for _, key := range []string{"downloads.model.title_suffix.gguf", "downloads.model.title_suffix.directory", "downloads.model.title_suffix.ninfer"} {
		title = strings.TrimSuffix(title, l10n.TR(key))
		title = strings.TrimSuffix(title, l10n.T(l10n.LanguageZhHans, key))
		title = strings.TrimSuffix(title, l10n.T(l10n.LanguageEn, key))
	}
	return strings.TrimSuffix(strings.TrimSuffix(title, " (Directory Model)"), " (NInfer Container)")
}

func modelCatalogFormat(entry core.CatalogEntry) string {
	switch entry.Format {
	case "directory", "ninfer", "strata_pack":
		return entry.Format
	default:
		return "gguf"
	}
}

func modelCatalogEngineLabel(entry core.CatalogEntry) string {
	switch entry.Family {
	case "vllm":
		if entry.Platform == "darwin/arm64" {
			return "vllm-metal"
		}
		return "vLLM"
	case "llama-cpp":
		lower := strings.ToLower(entry.URL)
		if strings.Contains(lower, "ptq1_0") || strings.Contains(lower, "pq2_0") {
			return l10n.TR("downloads.engine.label.llama_prismml")
		}
		return "llama.cpp / LM Studio"
	default:
		return engineFamilyTitle(entry.Family, entry.Family)
	}
}

func modelCatalogRepoURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if strings.EqualFold(u.Host, "modelscope.cn") && len(parts) >= 3 && parts[0] == "models" {
		return u.Scheme + "://" + u.Host + "/models/" + parts[1] + "/" + parts[2]
	}
	if len(parts) >= 2 {
		return u.Scheme + "://" + u.Host + "/" + parts[0] + "/" + parts[1]
	}
	return ""
}
