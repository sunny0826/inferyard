package pages

import (
	"cmp"
	"fmt"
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

type pendingAssetDelete struct {
	open, inspecting                                          bool
	seq                                                       int
	nodeID, kind, name, path, displayPath, fingerprint, scope string
	reclaimableBytes                                          *int64
	preservedShared, preservedExternal, keepsModelData        bool
}

func (s *viewState) openRemoteDeleteConfirm(pending *pendingAssetDelete, nodeID, kind, name, path, deletePath string, sizeBytes *int64) {
	*pending = pendingAssetDelete{
		open: true, seq: pending.seq + 1, nodeID: nodeID, kind: kind, name: name, path: path,
		displayPath: cmp.Or(strings.TrimSpace(deletePath), path), scope: "standard",
		reclaimableBytes: cloneBytesPtr(sizeBytes),
	}
}

func (s *viewState) deleteManagedAssetVerified(kind, name, expectedPath, expectedFP string) {
	clearSelected := func() {
		if kind == "model" && s.model == name {
			s.model = ""
		} else if kind == "engine" && s.engine == name {
			s.engine, s.model = "", ""
		}
	}
	if s.preview != nil {
		if kind == "model" {
			s.registry.Models = slices.DeleteFunc(s.registry.Models, func(m core.ModelAsset) bool {
				return m.Name == name && (expectedPath == "" || m.Path == expectedPath)
			})
			var total int64
			for _, m := range s.registry.Models {
				if m.SizeBytes != nil && *m.SizeBytes > 0 {
					total += *m.SizeBytes
				}
			}
			s.registry.TotalModelBytes = total
		} else {
			s.registry.Engines = slices.DeleteFunc(s.registry.Engines, func(e core.EngineAsset) bool {
				return e.Name == name && (expectedPath == "" || e.Path == expectedPath)
			})
			delete(s.checks.Engines, name)
		}
		clearSelected()
		s.enqueueStatusToast(l10n.TRf("models.asset.toast.deleted_preview", "name", name))
		return
	}
	if s.service == nil {
		return
	}
	execDelete := func() *core.ApiError {
		if expectedPath != "" {
			return s.service.DeleteManagedAssetVerified(kind, name, expectedPath, expectedFP)
		}
		return s.service.DeleteManagedAsset(kind, name)
	}
	if s.win != nil {
		s.workAs("delete-asset-"+kind+"-"+name, func() (string, *core.ApiError) {
			if err := execDelete(); err != nil {
				return "", err
			}
			return l10n.TRf("models.asset.toast.deleted", "name", name), nil
		})
		return
	}
	if err := execDelete(); err != nil {
		s.submissionFailed(err)
		return
	}
	s.settings, s.registry, s.checks = s.service.Settings(), s.service.Registry(), s.service.EngineChecks()
	clearSelected()
	s.enqueueStatusToast(l10n.TRf("models.asset.toast.deleted", "name", name))
}

func cloneBytesPtr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func (s *viewState) openDeleteConfirm(pending *pendingAssetDelete, kind, name, path, format, family string, sizeBytes *int64) {
	if pending.inspecting {
		return
	}
	seq, scope, keepsModelData := pending.seq+1, "standard", false
	var initialSize *int64
	switch {
	case kind == "engine" && family == "polystrata":
		scope = "polystrata_engine"
		if s.preview != nil {
			previewSize := int64(2 << 30)
			initialSize, keepsModelData = &previewSize, true
		}
	case kind == "model" && format == "strata_pack":
		scope, initialSize = "polystrata_model", cloneBytesPtr(sizeBytes)
	case kind == "engine" && strings.HasSuffix(path, "installation.json"):
		scope = "managed_venv_engine"
	default:
		initialSize = cloneBytesPtr(sizeBytes)
	}

	next := pendingAssetDelete{
		open: true, seq: seq, kind: kind, name: name, path: path,
		scope: scope, reclaimableBytes: initialSize, keepsModelData: keepsModelData,
	}
	if s.preview != nil || s.service == nil {
		*pending = next
		return
	}
	if s.win == nil && s.updateWindow == nil {
		info, err := s.service.InspectDeleteAsset(kind, name)
		if err != nil {
			s.submissionFailed(err)
			*pending = pendingAssetDelete{seq: seq}
			return
		}
		applyDeleteInfo(&next, info)
		*pending = next
		return
	}
	*pending = pendingAssetDelete{seq: seq, inspecting: true, kind: kind, name: name}
	originPage, svc := s.selected, s.service
	go func() {
		info, err := svc.InspectDeleteAsset(kind, name)
		s.runOnUI(func() {
			if pending.seq != seq || !pending.inspecting {
				return
			}
			pending.inspecting = false
			if err != nil {
				*pending = pendingAssetDelete{seq: seq}
				s.submissionFailedOnPage(originPage, err)
				return
			}
			applyDeleteInfo(&next, info)
			*pending = next
		})
	}()
}

func applyDeleteInfo(p *pendingAssetDelete, info core.AssetDeleteInfo) {
	p.path = cmp.Or(info.TargetPath, p.path)
	p.fingerprint, p.scope, p.reclaimableBytes = info.Fingerprint, info.Scope, cloneBytesPtr(info.ReclaimableBytes)
	p.preservedShared, p.preservedExternal, p.keepsModelData = info.PreservedShared, info.PreservedExternal, info.KeepsModelData
}

func assetDeleteConfirmMessage(p pendingAssetDelete) string {
	var sizeClause, pathClause string
	if p.reclaimableBytes != nil {
		sizeClause = l10n.TRf("models.delete.clause.size", "size", compactAssetBytes(*p.reclaimableBytes))
	}
	if shownPath := cmp.Or(p.displayPath, p.path); shownPath != "" {
		pathClause = l10n.TRf("models.delete.clause.path", "path", shownPath)
	}
	switch p.scope {
	case "managed_venv_engine":
		return l10n.TRf("models.delete.confirm.managed_venv_engine", "name", p.name, "pathClause", pathClause, "sizeClause", sizeClause)
	case "polystrata_engine":
		parts := []string{l10n.TRf("models.delete.confirm.polystrata_engine", "name", p.name, "pathClause", pathClause, "sizeClause", sizeClause)}
		if p.keepsModelData {
			parts = append(parts, l10n.TR("models.delete.note.keeps_model_data"))
		}
		return strings.Join(parts, " ")
	case "polystrata_model", "polystrata_model_config_only":
		extKey := pick(p.scope == "polystrata_model_config_only", "models.delete.note.preserved_external", "models.delete.note.preserved_external_managed")
		parts := []string{l10n.TRf("models.delete.confirm."+p.scope, "name", p.name, "sizeClause", sizeClause)}
		if p.preservedShared {
			parts = append(parts, l10n.TR("models.delete.note.preserved_shared"))
		}
		if p.preservedExternal {
			parts = append(parts, l10n.TR(extKey))
		}
		return strings.Join(parts, " ")
	default:
		if p.reclaimableBytes != nil {
			return l10n.TRf("models.delete.confirm.standard_sized", "name", p.name, "pathClause", pathClause, "sizeClause", sizeClause)
		}
		return l10n.TRf("models.delete.confirm.standard", "name", p.name, "pathClause", pathClause)
	}
}

func (s *viewState) assetDeleteDialog(c *ui.Context, pending *pendingAssetDelete) {
	c.Key("asset-delete-dialog")
	title := tr(c, "models.delete.dialog_title")
	switch confirmAlertDialog(c, &pending.open, title, title, assetDeleteConfirmMessage(*pending), tr(c, "models.delete.confirm_button"), "", true) {
	case components.DialogConfirmed:
		nodeID, kind, name, seq, expectedPath, expectedFP := pending.nodeID, pending.kind, pending.name, pending.seq, pending.path, pending.fingerprint
		*pending = pendingAssetDelete{seq: seq}
		if nodeID != "" && nodeID != core.LocalNodeID {
			if node, ok := s.findNode(nodeID); ok {
				s.deleteRemoteAsset(node, expectedPath, kind, name)
			}
			return
		}
		s.deleteManagedAssetVerified(kind, name, expectedPath, expectedFP)
	case components.DialogCancelled:
		*pending = pendingAssetDelete{seq: pending.seq}
	default:
		if !pending.open && !pending.inspecting {
			*pending = pendingAssetDelete{seq: pending.seq}
		}
	}
}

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
	free := "—"
	if reg.DiskFreeBytes != nil {
		free = compactAssetBytes(*reg.DiskFreeBytes)
	}
	return l10n.TRf("models.storage.summary", "used", compactAssetBytes(reg.TotalModelBytes), "free", free)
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
		if slices.ContainsFunc(s.registry.ModelRoots, func(root string) bool { return samePreviewPath(root, cand.Path) }) {
			return nil
		}
		return []core.SuggestedModelDir{cand}
	}
	if s.service == nil {
		return nil
	}
	return core.SuggestLocalModelDirs(s.registry.ModelRoots)
}

func (s *viewState) mutateExtraModelsRoot(dir string, remove bool) {
	if dir = strings.TrimSpace(dir); dir == "" {
		return
	}
	applyRoots := func(match func(string, string) bool) {
		if remove {
			s.registry.ModelRoots = slices.DeleteFunc(s.registry.ModelRoots, func(r string) bool { return match(r, dir) })
		} else if !slices.ContainsFunc(s.registry.ModelRoots, func(r string) bool { return match(r, dir) }) {
			s.registry.ModelRoots = append(s.registry.ModelRoots, dir)
		}
	}
	if s.preview != nil {
		applyRoots(samePreviewPath)
		if remove {
			s.settings.Settings.ExtraModelsRoots = slices.DeleteFunc(s.settings.Settings.ExtraModelsRoots, func(r string) bool { return samePreviewPath(r, dir) })
			s.settings.Effective.ExtraModelsRoots = slices.Clone(s.settings.Settings.ExtraModelsRoots)
			s.enqueueStatusToast(l10n.TRf("models.roots.toast.removed_preview", "dir", dir))
			return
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
	action, toastKey, call := "add-models-root", "models.roots.toast.added", s.service.AddExtraModelsRoot
	if remove {
		action, toastKey, call = "remove-models-root", "models.roots.toast.removed", s.service.RemoveExtraModelsRoot
	}
	toast := l10n.TRf(toastKey, "dir", dir)
	if s.win != nil {
		s.workAs(action, func() (string, *core.ApiError) {
			v, err := call(dir)
			if err != nil {
				return "", err
			}
			s.win.Update(func() {
				s.settings = v
				applyRoots(sameModelRoot)
			})
			return toast, nil
		})
		return
	}
	v, err := call(dir)
	if err != nil {
		s.submissionFailed(err)
		return
	}
	s.settings = v
	applyRoots(sameModelRoot)
	s.enqueueStatusToast(toast)
}

func (s *viewState) addExtraModelsRoot(dir string)    { s.mutateExtraModelsRoot(dir, false) }
func (s *viewState) removeExtraModelsRoot(dir string) { s.mutateExtraModelsRoot(dir, true) }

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
		Parent: s.win, Title: l10n.TR("browse.title.models"),
		DefaultPath: defaultPath, Directory: true, CreateDirectories: true,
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
		apply(open(options))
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
	if s.service != nil {
		if err := revealAssetFunc(s.service, kind, name); err != nil {
			s.submissionFailed(err)
		}
	}
}

func (s *viewState) modelStorageAndRootsView(c *ui.Context) {
	t, primaryRoot := tokens(c), emptyText(s.settings.Effective.ModelsRoot)
	var extraRoots []string
	for _, rawDir := range s.registry.ModelRoots {
		if s.isExtraModelRootDir(rawDir, primaryRoot) {
			extraRoots = append(extraRoots, rawDir)
		}
	}
	vStack(c, t.Density.Row, func() {
		hCenter(c, t.Density.Tight, func() {
			components.Icon(c, remixicon.HardDrive).Size(14, 14).TextColor(t.Color.FgSecondary)
			captionNum(c, modelsStorageSummaryText(s.registry))
		})
		collapseReveal(c, "model-extra-roots-row", len(extraRoots) > 0, 0, func() {
			hWrapCenter(c, t.Density.Tight, func() {
				for _, dir := range extraRoots {
					chip := ui.Row(c.Key("extra-model-root-"+dir)).MaxWidth(320).Height(26).Padding(0, 6, 0, 8).
						AlignItems(ui.Center).Gap(6).Radius(t.Radius.Full).Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle)
					chip.Children(func() {
						components.Icon(c, remixicon.Folder).Size(12, 12).Shrink(0).TextColor(t.Color.FgSecondary)
						dirEl := ui.Text(c, dir).FontSize(t.Type.ShellLabel).FontFeatures("tnum").TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
						studioTooltipIfTruncated(c, dirEl, dir, dir, t.Type.ShellLabel, false)
						rmBtn := ui.Box(c.Key("remove-extra-root-"+dir)).Size(18, 18).Radius(t.Radius.Full).Shrink(0).
							AlignItems(ui.Center).Justify(ui.Center).Role(ui.RoleButton).Focusable().
							Label(trf(c, "models.roots.remove_label", "dir", dir)).Disabled(s.busy)
						tint := hoverPressColor(rmBtn, t.Color.FgTertiary, t.Color.FgPrimary, t.Color.FgPrimary, false)
						applyHoverPressBg(rmBtn, ui.Color{}, t.Color.SurfaceHover, t.Color.SurfacePressed, false).Children(func() {
							components.Icon(c, remixicon.X).Size(11, 11).TextColor(tint)
						})
						studioTooltipVisual(c, rmBtn, tr(c, "models.roots.remove"))
						if rmBtn.Clicked() {
							s.removeExtraModelsRoot(dir)
						}
					})
				}
			}).FillWidth()
		})
		suggestions := s.suggestedModelDirs()
		collapseReveal(c, "model-suggested-dirs-row", len(suggestions) > 0, 0, func() {
			hWrapCenter(c, t.Density.Row, func() {
				secondaryCaption(c, tr(c, "models.roots.suggested"))
				for _, dir := range suggestions {
					sizedButton(c, components.ButtonOutline, sizeSM, "+ "+dir.Label).
						Label(trf(c, "models.roots.add_suggested_label", "label", dir.Label)).
						Description(dir.Path).Disabled(s.busy).OnClick(func() { s.addExtraModelsRoot(dir.Path) })
				}
			})
		})
	})
}

func engineEligibilityBadgeMinWidth(c *ui.Context) float32 {
	return dotBadgeMinWidth(c, c.Theme().Rem(.86), 7+tokens(c).Density.Tight,
		tr(c, "engine.badge.eligible"), tr(c, "engine.badge.checking"), tr(c, "common.unavailable"), tr(c, "engine.badge.unknown"))
}

func (s *viewState) installedEngineRow(c *ui.Context, eng core.EngineAsset, pending *pendingAssetDelete) {
	t := tokens(c)
	badgeLabel, badgeKind := s.engineBadgeState(eng)
	eligMinW := engineEligibilityBadgeMinWidth(c)
	metaParts := appendNonEmpty(
		[]string{tr(c, pick(eng.Managed, "models.engine.badge.managed", "common.badge.linked"))},
		strings.TrimSpace(core.ComputeBackendLabel(s.engineComputeBackend(eng))), eng.Version,
	)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Stack).Padding(11, 0).Children(func() {
		engineIconBox(c, engineFamilyTitle(eng.Family, eng.Name)+" "+eng.Family, 34, t.Radius.Control)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Transition(sizeHeightTransition(c)).Children(func() {
			hWrapCenter(c, t.Density.Row, func() {
				ui.Text(c, eng.Name).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).SingleLine()
				inlineBadge(c, badgeLabel, badgeKind, badgeOptions{Style: badgeDot, Size: sizeSM}).MinWidth(eligMinW)
				for _, part := range metaParts {
					inlineBadge(c, part, stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
				}
				s.renderEngineUpdateBadge(c, eng)
			})
			secondaryCaption(c, s.engineStateLine(eng))
		})
		studioTooltipGroup(c, ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(t.Density.Row), func() {
			ui.Box(c.Key("eng-update-slot-" + eng.Name)).MinWidth(t.Control.MD).MinHeight(t.Control.MD).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() { s.renderEngineUpdateAction(c, eng) })
			s.engineHomepageButton(c, eng)
			if eng.Kind == "local_installation" && !eng.Managed {
				outlineIconButton(c, remixicon.Unlink, trf(c, "models.action.unlink_engine_label", "name", eng.Name)).
					Size(t.Control.MD, t.Control.MD).Disabled(s.busy).OnClick(func() { s.removeInstallationWithUndo(eng.Path) })
			}
			s.assetRowActions(c, "engine", eng.Name, eng.Path, "", eng.Family, nil, eng.Deletable, pending)
		})
	})
}

func (s *viewState) assetRowActions(c *ui.Context, kind, name, path, format, family string, sizeBytes *int64, deletable bool, pending *pendingAssetDelete) {
	t := tokens(c)
	if path != "" || s.preview != nil {
		outlineIconButton(c, remixicon.FolderOpen, trf(c, "models.action.open_dir_label", "name", name)).
			Size(t.Control.MD, t.Control.MD).Disabled(s.busy).OnClick(func() { s.revealAsset(kind, name) })
	}
	if deletable {
		dangerIconButton(c, remixicon.Trash, trf(c, "models.action.delete_label", "name", name)).
			Size(t.Control.MD, t.Control.MD).Disabled(s.busy || pending.inspecting).OnClick(func() {
			s.openDeleteConfirm(pending, kind, name, path, format, family, sizeBytes)
		})
	}
}
