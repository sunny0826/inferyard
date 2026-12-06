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

func (s *viewState) downloadsModelDrawer(c *ui.Context) {
	st := s.ensureDownloadsUI()
	c.Key("downloads-model-detail-drawer")
	drawerTitle := tr(c, "downloads.model_drawer.title")
	if !st.modelDrawerOpen {
		drawer(c, &st.modelDrawerOpen, drawerOptions{Label: drawerTitle, Title: drawerTitle}, nil)
		return
	}
	entry, ok := core.CatalogEntryByID(st.modelDrawerID)
	if !ok || entry.Kind != core.CatalogModel {
		st.modelDrawerOpen = false
		drawer(c, &st.modelDrawerOpen, drawerOptions{Label: drawerTitle, Title: drawerTitle}, nil)
		return
	}

	hostPlatform := s.downloadsHostPlatform()
	isStrataPack := entry.Format == "strata_pack"
	activeURL, activeSourceLabel := modelCatalogSource(entry, st.modelSource)
	usingMirror := entry.MirrorURL != "" && st.modelSource == "modelscope"
	versionText := core.PinnedSourceRevision(activeURL)
	if versionText == "" {
		versionText = entry.Revision
	}
	if versionText == "" {
		versionText = tr(c, "downloads.model_drawer.auto_resolve")
	}

	drawer(c, &st.modelDrawerOpen, drawerOptions{
		Label: drawerTitle,
		Title: modelCatalogTitle(entry),
		Width: c.Theme().Space(145),
	}, func(ui.Element) {
		t := tokens(c)
		ui.Scroll(c.Key("downloads-model-drawer-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				if entry.MirrorURL != "" || isStrataPack {
					prev := st.modelSource
					ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
						ui.Text(c, tr(c, "downloads.models.source_label")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).SingleLine().Role(ui.RoleNone)
						segmentedControl(c, tr(c, "downloads.model_drawer.source_label"), &st.modelSource, []components.NativeSelectOption[string]{
							{Value: "modelscope", Label: modelCatalogMirrorLabel(entry)},
							{Value: "huggingface", Label: "Hugging Face"},
						})
					})
					if st.modelSource != prev {
						st.setDirectModelSource(st.modelSource)
					}
				}
				if entry.Summary != "" {
					prettyText(c, entry.Summary).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				}
				ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
					if entry.Publisher != "" {
						keyValueRow(c, tr(c, "downloads.model_drawer.field.publisher"), entry.Publisher, false)
					}
					keyValueRow(c, tr(c, "downloads.model_drawer.field.format"), core.ModelFormatLabel(modelCatalogFormat(entry)), false)
					if entry.Parameters != "" {
						keyValueRow(c, tr(c, "downloads.model_drawer.field.parameters"), entry.Parameters, true)
					}
					if entry.Quantization != "" {
						keyValueRow(c, tr(c, "downloads.model_drawer.field.quantization"), entry.Quantization, false)
					}
					keyValueRow(c, tr(c, "downloads.model_drawer.field.engines"), modelCatalogEngineLabel(entry), false)
					keyValueRow(c, tr(c, "downloads.model_drawer.field.platform"), core.PlatformLabel(entry.Platform), false)
					if entry.Bytes > 0 {
						keyValueRow(c, tr(c, "downloads.model_drawer.field.file_size"), catalogHumanSize(entry.Bytes), true)
					}
					if entry.MinRAMBytes > 0 {
						keyValueRow(c, tr(c, "downloads.model_drawer.field.recommended_ram"), formatDownloadBytes(entry.MinRAMBytes), true)
					}
					if entry.RecommendedContext > 0 {
						keyValueRow(c, tr(c, "downloads.model_drawer.field.recommended_context"), starterContextShort(entry.RecommendedContext), true)
					}
					keyValueRow(c, tr(c, "downloads.model_drawer.field.version"), versionText, true)
				})
				if entry.Platform != "any" && entry.Platform != hostPlatform {
					noticeBanner(c, noticeBannerOptions{
						Kind:    stateWarning,
						Size:    bannerCompact,
						Message: trf(c, "downloads.model_drawer.platform_mismatch", "platform", core.PlatformLabel(entry.Platform)),
					})
				}

				if isStrataPack {
					instArg := s.polystrataInstalledCLIPath()
					cmd := fmt.Sprintf("inferyard model acquire-polystrata --installation %s --family %s --model %s --context %d --model-source %s",
						instArg, entry.PolystrataFamily, entry.PolystrataModel, entry.RecommendedContext, st.modelSource)
					heading(c, tr(c, "downloads.model_drawer.cli_acquire"), 3)
					applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Inset), materialInset).Children(func() {
						ui.Text(c, cmd).Grow(1).MinWidth(0).Selectable().FontSize(t.Type.Caption)
						outlineIconButton(c, remixicon.Copy, tr(c, "downloads.action.copy_cmd")).OnClick(func() {
							s.copyDownloadText(c, tr(c, "downloads.copy_subject.install_cmd"), cmd)
						})
					})
				} else {
					heading(c, tr(c, "downloads.engine_drawer.section.urls"), 3)
					applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
						ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
							balancedText(c, activeSourceLabel).Bold()
							if entry.Bytes > 0 {
								badge(c, catalogHumanSize(entry.Bytes), stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
							}
						})
						ui.Text(c, activeURL).Selectable().FontSize(t.Type.Caption)
						hasSHA := !usingMirror && entry.SHA256 != ""
						collapseReveal(c, "model-drawer-sha256-"+entry.ID, hasSHA, 0, func() {
							ui.Text(c, trf(c, "downloads.engine_drawer.sha256_value", "sha256", entry.SHA256)).Selectable().FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
						})
						studioTooltipGroup(c, ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
							outlineIconButton(c, remixicon.Copy, tr(c, "downloads.action.copy_url")).Label(trf(c, "downloads.model_drawer.copy_url_label", "id", entry.ID)).OnClick(func() {
								s.copyDownloadText(c, tr(c, "downloads.engine_drawer.section.urls"), activeURL)
							})
							outlineIconButton(c, remixicon.ExternalLink, tr(c, "downloads.action.open_link")).Label(trf(c, "downloads.model_drawer.open_link_label", "id", entry.ID)).OnClick(func() {
								s.openDownloadURL(c, modelCatalogTitle(entry), activeURL)
							})
							if entry.SHA256 != "" {
								outlineIconButton(c, remixicon.Copy, tr(c, "downloads.action.copy_sha256")).
									Label(trf(c, "downloads.model_drawer.copy_sha256_label", "id", entry.ID)).
									Disabled(usingMirror).
									OnClick(func() {
										s.copyDownloadText(c, "SHA-256", entry.SHA256)
									})
							}
						})
					})
				}
			})
		})
		ui.Column(c.Key("downloads-model-drawer-footer")).FillWidth().Shrink(0).Gap(t.Density.Row).Children(func() {
			ui.Box(c).FillWidth().Height(1).Background(t.Color.BorderSubtle)
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				repoURL := modelCatalogRepoURL(activeURL)
				if repoURL == "" && strings.TrimSpace(entry.HomepageURL) != "" {
					repoURL = strings.TrimSpace(entry.HomepageURL)
				}
				if repoURL != "" && repoURL != activeURL {
					outlineButton(c, tr(c, "downloads.model_drawer.open_repo")).OnClick(func() {
						s.openDownloadURL(c, modelCatalogTitle(entry), repoURL)
					})
				}
				ui.Box(c).Grow(1)
				downloading := s.isModelEntryDownloading(entry)
				ctaVariant := components.ButtonPrimary
				ctaLabel := tr(c, "downloads.model_drawer.download_this")
				ctaDisabled := s.busy
				if downloading {
					ctaVariant = components.ButtonSecondary
					ctaLabel = tr(c, "downloads.action.downloading")
					ctaDisabled = true
				}
				dlBtn := morphingLabelButton(c, "model-drawer-download-cta", ctaVariant, sizeMD, ctaLabel).
					Label(trf(c, "downloads.model_drawer.download_this_label", "id", entry.ID)).
					Disabled(ctaDisabled)
				if !downloading && dlBtn.Clicked() {
					if isStrataPack {
						st.modelDrawerOpen = false
						s.acquirePolystrataModelEntry(entry, st.modelSource)
					} else {
						s.acquireModelSource(activeURL, "")
					}
				}
			})
		})
	})
}

func (s *viewState) polystrataInstalledCLIPath() string {
	fallback := ""
	for _, eng := range s.registry.Engines {
		if eng.Family != "polystrata" || strings.TrimSpace(eng.Path) == "" {
			continue
		}
		p := strings.TrimSpace(eng.Path)
		if s.eligibility(eng.Name).State == core.EngineCheckEligible {
			if strings.ContainsAny(p, " \t") {
				return fmt.Sprintf("%q", p)
			}
			return p
		}
		if fallback == "" {
			fallback = p
		}
	}
	if fallback != "" {
		if strings.ContainsAny(fallback, " \t") {
			return fmt.Sprintf("%q", fallback)
		}
		return fallback
	}
	return "./polystrata/installation.json"
}

func modelTaskMatchesEntry(task core.DownloadTask, entry core.CatalogEntry) bool {
	if entry.Format == "strata_pack" {
		want := "polystrata://" + strings.TrimSpace(entry.PolystrataFamily) + "/" + strings.TrimSpace(entry.PolystrataModel)
		if task.Kind == "polystrata_model" {
			return strings.EqualFold(strings.TrimSpace(task.SourceUrl), want)
		}
		if task.Kind == "polystrata" && task.State == "downloading" && task.RequestedSourceUrl != "" {
			return strings.EqualFold(strings.TrimSpace(task.RequestedSourceUrl), want)
		}
		return false
	}
	if task.Kind != "model" {
		return false
	}
	for _, src := range []string{task.SourceUrl, task.RequestedSourceUrl} {
		if src == "" {
			continue
		}
		if src == entry.URL || (entry.MirrorURL != "" && src == entry.MirrorURL) {
			return true
		}
	}
	return false
}

func modelAssetMatchesOutDir(assetPath, outDir string) bool {
	asset := filepath.Clean(strings.TrimSpace(assetPath))
	dir := filepath.Clean(strings.TrimSpace(outDir))
	if asset == "" || dir == "" || asset == "." || dir == "." {
		return false
	}
	rel, err := filepath.Rel(dir, asset)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func (s *viewState) isModelEntryDownloaded(entry core.CatalogEntry) bool {
	if entry.Format == "strata_pack" {
		fam := strings.ToLower(strings.TrimSpace(entry.PolystrataFamily))
		size := strings.ToLower(strings.TrimSpace(entry.PolystrataModel))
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
			if task.State != "done" || task.ModelConfigPath == nil || !modelTaskMatchesEntry(task, entry) {
				continue
			}
			if availableByPath[cleanMatchPath(*task.ModelConfigPath)] {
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
	title = strings.TrimSuffix(title, " (Directory Model)")
	title = strings.TrimSuffix(title, " (NInfer Container)")
	return title
}

func modelCatalogFormat(entry core.CatalogEntry) string {
	switch entry.Format {
	case "directory":
		return "directory"
	case "ninfer":
		return "ninfer"
	case "strata_pack":
		return "strata_pack"
	default:
		return "gguf"
	}
}

func modelCatalogEngineLabel(entry core.CatalogEntry) string {
	switch entry.Family {
	case "mlx-lm":
		return "mlx-lm"
	case "vllm":
		if entry.Platform == "darwin/arm64" {
			return "vllm-metal"
		}
		return "vLLM"
	case "ninfer":
		return "NInfer"
	case "polystrata":
		return "PolyStrata"
	case "llama-cpp":
		lower := strings.ToLower(entry.URL)
		if strings.Contains(lower, "ptq1_0") || strings.Contains(lower, "pq2_0") {
			return l10n.TR("downloads.engine.label.llama_prismml")
		}
		return "llama.cpp / LM Studio"
	default:
		return entry.Family
	}
}

func modelCatalogRepoURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if strings.EqualFold(u.Host, "modelscope.cn") {
		if len(parts) >= 3 && parts[0] == "models" {
			return u.Scheme + "://" + u.Host + "/models/" + parts[1] + "/" + parts[2]
		}
		if len(parts) >= 2 {
			return u.Scheme + "://" + u.Host + "/" + parts[0] + "/" + parts[1]
		}
		return ""
	}
	if len(parts) >= 2 {
		return u.Scheme + "://" + u.Host + "/" + parts[0] + "/" + parts[1]
	}
	return ""
}
