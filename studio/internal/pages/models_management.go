package pages

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func compactAssetBytes(bytes int64) string {
	switch {
	case bytes >= 1<<40:
		return fmt.Sprintf("%.2f TiB", float64(bytes)/(1<<40))
	case bytes >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(bytes)/(1<<30))
	case bytes >= 1<<20:
		return fmt.Sprintf("%.2f MiB", float64(bytes)/(1<<20))
	case bytes >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(bytes)/(1<<10))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func modelsStorageSummaryText(reg core.Registry) string {
	used := compactAssetBytes(reg.TotalModelBytes)
	free := "—"
	if reg.DiskFreeBytes != nil {
		free = compactAssetBytes(*reg.DiskFreeBytes)
	}
	return l10n.TRf("models.storage.summary", "used", used, "free", free)
}

func samePreviewPath(a, b string) bool {
	return filepath.Clean(strings.TrimSpace(a)) == filepath.Clean(strings.TrimSpace(b))
}

func sameModelRoot(a, b string) bool {
	ca, cb := filepath.Clean(strings.TrimSpace(a)), filepath.Clean(strings.TrimSpace(b))
	if ca == cb {
		return true
	}
	ea, errA := filepath.EvalSymlinks(ca)
	eb, errB := filepath.EvalSymlinks(cb)
	return errA == nil && errB == nil && ea == eb
}

func (s *viewState) isExtraModelRootDir(dir, primaryRoot string) bool {
	if strings.TrimSpace(primaryRoot) == "" {
		return true
	}
	if s.preview != nil {
		return !samePreviewPath(dir, primaryRoot)
	}
	return !sameModelRoot(dir, primaryRoot)
}

func (s *viewState) suggestedModelDirs() []core.SuggestedModelDir {
	if s.preview != nil {
		cand := core.SuggestedModelDir{Label: "LM Studio", Path: "/preview/.lmstudio/models"}
		for _, root := range s.registry.ModelRoots {
			if samePreviewPath(root, cand.Path) {
				return nil
			}
		}
		return []core.SuggestedModelDir{cand}
	}
	if s.service == nil {
		return nil
	}
	return core.SuggestLocalModelDirs(s.registry.ModelRoots)
}

func (s *viewState) addExtraModelsRoot(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	if s.preview != nil {
		if !slices.ContainsFunc(s.registry.ModelRoots, func(r string) bool { return samePreviewPath(r, dir) }) {
			s.registry.ModelRoots = append(s.registry.ModelRoots, dir)
		}
		primaryRoot := emptyText(s.settings.Effective.ModelsRoot)
		if (primaryRoot == "" || !samePreviewPath(dir, primaryRoot)) &&
			!slices.ContainsFunc(s.settings.Settings.ExtraModelsRoots, func(r string) bool { return samePreviewPath(r, dir) }) {
			s.settings.Settings.ExtraModelsRoots = append(s.settings.Settings.ExtraModelsRoots, dir)
			s.settings.Effective.ExtraModelsRoots = slices.Clone(s.settings.Settings.ExtraModelsRoots)
		}
		s.enqueueStatusToast(l10n.TRf("models.roots.toast.added_preview", "dir", dir))
		return
	}
	if s.service == nil {
		return
	}
	if s.win != nil {
		s.workAs("add-models-root", func() (string, *core.ApiError) {
			v, err := s.service.AddExtraModelsRoot(dir)
			if err != nil {
				return "", err
			}
			s.win.Update(func() {
				s.settings = v
				if !slices.ContainsFunc(s.registry.ModelRoots, func(r string) bool { return sameModelRoot(r, dir) }) {
					s.registry.ModelRoots = append(s.registry.ModelRoots, dir)
				}
			})
			return l10n.TRf("models.roots.toast.added", "dir", dir), nil
		})
		return
	}
	v, err := s.service.AddExtraModelsRoot(dir)
	if err != nil {
		s.submissionFailed(err)
		return
	}
	s.settings = v
	if !slices.ContainsFunc(s.registry.ModelRoots, func(r string) bool { return sameModelRoot(r, dir) }) {
		s.registry.ModelRoots = append(s.registry.ModelRoots, dir)
	}
	s.enqueueStatusToast(l10n.TRf("models.roots.toast.added", "dir", dir))
}

func (s *viewState) removeExtraModelsRoot(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	if s.preview != nil {
		s.registry.ModelRoots = slices.DeleteFunc(s.registry.ModelRoots, func(r string) bool {
			return samePreviewPath(r, dir)
		})
		s.settings.Settings.ExtraModelsRoots = slices.DeleteFunc(s.settings.Settings.ExtraModelsRoots, func(r string) bool {
			return samePreviewPath(r, dir)
		})
		s.settings.Effective.ExtraModelsRoots = slices.Clone(s.settings.Settings.ExtraModelsRoots)
		s.enqueueStatusToast(l10n.TRf("models.roots.toast.removed_preview", "dir", dir))
		return
	}
	if s.service == nil {
		return
	}
	if s.win != nil {
		s.workAs("remove-models-root", func() (string, *core.ApiError) {
			v, err := s.service.RemoveExtraModelsRoot(dir)
			if err != nil {
				return "", err
			}
			s.win.Update(func() {
				s.settings = v
				s.registry.ModelRoots = slices.DeleteFunc(s.registry.ModelRoots, func(r string) bool {
					return sameModelRoot(r, dir)
				})
			})
			return l10n.TRf("models.roots.toast.removed", "dir", dir), nil
		})
		return
	}
	v, err := s.service.RemoveExtraModelsRoot(dir)
	if err != nil {
		s.submissionFailed(err)
		return
	}
	s.settings = v
	s.registry.ModelRoots = slices.DeleteFunc(s.registry.ModelRoots, func(r string) bool {
		return sameModelRoot(r, dir)
	})
	s.enqueueStatusToast(l10n.TRf("models.roots.toast.removed", "dir", dir))
}

func (s *viewState) pickExtraModelsRoot(defaultPath string) {
	if s.preview != nil {
		s.addExtraModelsRoot("/preview/extra-models")
		return
	}
	open := s.openDialog
	if open == nil {
		if s.win == nil {
			return
		}
		open = mygo.Dialog.Open
	}
	options := mygo.OpenDialogOptions{
		Parent:            s.win,
		Title:             l10n.TR("browse.title.models"),
		DefaultPath:       defaultPath,
		Directory:         true,
		CreateDirectories: true,
	}
	apply := func(paths []string, err error) {
		switch {
		case err != nil:
			s.enqueueErrorToast(browseFailureText())
		case len(paths) > 0 && strings.TrimSpace(paths[0]) != "":
			s.addExtraModelsRoot(paths[0])
		}
	}
	if s.win == nil {
		paths, err := open(options)
		apply(paths, err)
		return
	}
	win := s.win
	go func() {
		paths, err := open(options)
		win.Update(func() { apply(paths, err) })
	}()
}

var revealAssetFunc = func(s *core.Service, kind, name string) *core.ApiError {
	return s.RevealAsset(kind, name)
}

func (s *viewState) revealAsset(kind, name string) {
	if s.preview != nil {
		s.enqueueStatusToast(l10n.TRf("models.asset.toast.reveal_preview", "name", name))
		return
	}
	if s.service == nil {
		return
	}
	if err := revealAssetFunc(s.service, kind, name); err != nil {
		s.submissionFailed(err)
	}
}

func (s *viewState) modelStorageAndRootsView(c *ui.Context) {
	t := tokens(c)
	primaryRoot := emptyText(s.settings.Effective.ModelsRoot)
	var extraRoots []string
	for _, rawDir := range s.registry.ModelRoots {
		if s.isExtraModelRootDir(rawDir, primaryRoot) {
			extraRoots = append(extraRoots, rawDir)
		}
	}
	ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			components.Icon(c, remixicon.HardDrive).Size(14, 14).TextColor(t.Color.FgSecondary)
			ui.Text(c, modelsStorageSummaryText(s.registry)).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary)
		})
		collapseReveal(c, "model-extra-roots-row", len(extraRoots) > 0, 0, func() {
			ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				for _, rawDir := range extraRoots {
					dir := rawDir
					chip := ui.Row(c.Key("extra-model-root-"+dir)).MaxWidth(320).Height(26).Padding(0, 6, 0, 8).
						AlignItems(ui.Center).Gap(6).Radius(t.Radius.Full).
						Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle)
					chip.Children(func() {
						components.Icon(c, remixicon.Folder).Size(12, 12).Shrink(0).TextColor(t.Color.FgSecondary)
						dirEl := ui.Text(c, dir).FontSize(t.Type.ShellLabel).FontFeatures("tnum").
							TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
						studioTooltipIfTruncated(c, dirEl, dir, dir, t.Type.ShellLabel, false)
						rmBtn := ui.Box(c.Key("remove-extra-root-"+dir)).Size(18, 18).Radius(t.Radius.Full).Shrink(0).
							AlignItems(ui.Center).Justify(ui.Center).
							Role(ui.RoleButton).Focusable().
							Label(trf(c, "models.roots.remove_label", "dir", dir)).
							Disabled(s.busy)
						tint := t.Color.FgTertiary
						switch {
						case rmBtn.Pressed():
							rmBtn.Background(t.Color.SurfacePressed)
							tint = t.Color.FgPrimary
						case rmBtn.Hovered():
							rmBtn.Background(t.Color.SurfaceHover)
							tint = t.Color.FgPrimary
						}
						rmBtn.Children(func() {
							components.Icon(c, remixicon.X).Size(11, 11).TextColor(tint)
						})
						studioTooltipVisual(c, rmBtn, tr(c, "models.roots.remove"))
						if rmBtn.Clicked() {
							s.removeExtraModelsRoot(dir)
						}
					})
				}
			})
		})
		suggestions := s.suggestedModelDirs()
		collapseReveal(c, "model-suggested-dirs-row", len(suggestions) > 0, 0, func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, tr(c, "models.roots.suggested")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
				for _, item := range suggestions {
					dir := item
					sizedButton(c, components.ButtonOutline, sizeSM, "+ "+dir.Label).
						Label(trf(c, "models.roots.add_suggested_label", "label", dir.Label)).
						Description(dir.Path).
						Disabled(s.busy).
						OnClick(func() { s.addExtraModelsRoot(dir.Path) })
				}
			})
		})
	})
}

func engineEligibilityBadgeMinWidth(c *ui.Context) float32 {
	t := tokens(c)
	fontSize := c.Theme().Rem(.86)
	var maxW float32
	for _, key := range []string{
		"engine.badge.eligible",
		"engine.badge.checking",
		"engine.badge.ineligible",
		"engine.badge.unknown",
	} {
		w, _ := c.MeasureText(0, ui.Span{Text: tr(c, key), Size: fontSize})
		if w > maxW {
			maxW = w
		}
	}
	return float32(math.Ceil(float64(maxW))) + 5 + t.Density.Tight + 2
}

func (s *viewState) installedEngineRow(c *ui.Context, eng core.EngineAsset, pending *pendingAssetDelete) {
	t := tokens(c)
	badgeLabel, badgeKind := s.engineBadgeState(eng)
	eligMinW := engineEligibilityBadgeMinWidth(c)
	originTag := tr(c, "models.engine.badge.linked")
	if eng.Managed {
		originTag = tr(c, "models.engine.badge.managed")
	}
	metaParts := []string{originTag}
	if backend := strings.TrimSpace(core.ComputeBackendLabel(s.engineComputeBackend(eng))); backend != "" {
		metaParts = append(metaParts, backend)
	}
	if eng.Version != "" {
		metaParts = append(metaParts, eng.Version)
	}

	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).
		Padding(11, 0).Children(func() {
		engineIconBox(c, engineFamilyTitle(eng.Family, eng.Name)+" "+eng.Family, 34, t.Radius.Control)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Transition(sizeHeightTransition(c)).Children(func() {
			ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				ui.Text(c, eng.Name).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).SingleLine()
				inlineBadge(c, badgeLabel, badgeKind, badgeOptions{Style: badgeDot, Size: sizeSM}).MinWidth(eligMinW)
				for _, part := range metaParts {
					inlineBadge(c, part, stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
				}
				s.renderEngineUpdateBadge(c, eng)
			})
			ui.Text(c, s.engineStateLine(eng)).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
			ui.Box(c.Key("eng-update-slot-" + eng.Name)).
				MinWidth(t.Control.MD).MinHeight(t.Control.MD).
				AlignItems(ui.Center).Justify(ui.Center).
				Children(func() {
					s.renderEngineUpdateAction(c, eng)
				})
			s.engineHomepageButton(c, eng)
			if eng.Kind == "local_installation" && !eng.Managed {
				outlineIconButton(c, remixicon.Unlink, trf(c, "models.action.unlink_engine_label", "name", eng.Name)).Size(t.Control.MD, t.Control.MD).Disabled(s.busy).OnClick(func() {
					s.removeInstallationWithUndo(eng.Path)
				})
			}
			s.assetRowActions(c, "engine", eng.Name, eng.Path, "", eng.Family, nil, eng.Deletable, pending)
		})
	})
}

func (s *viewState) assetRowActions(c *ui.Context, kind, name, path, format, family string, sizeBytes *int64, deletable bool, pending *pendingAssetDelete) {
	t := tokens(c)
	if path != "" || s.preview != nil {
		outlineIconButton(c, remixicon.FolderOpen, trf(c, "models.action.open_dir_label", "name", name)).Size(t.Control.MD, t.Control.MD).Disabled(s.busy).OnClick(func() {
			s.revealAsset(kind, name)
		})
	}
	if deletable {
		if dangerIconButton(c, remixicon.Trash, trf(c, "models.action.delete_label", "name", name)).Size(t.Control.MD, t.Control.MD).Disabled(s.busy || pending.inspecting).Clicked() {
			s.openDeleteConfirm(pending, kind, name, path, format, family, sizeBytes)
		}
	}
}
