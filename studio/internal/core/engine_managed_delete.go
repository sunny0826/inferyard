package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/l10n"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func (s *Service) deleteManagedLocalInstallationEngine(name string, eng EngineAsset, expectedTarget, expectedFP string) *ApiError {
	if eng.Family == "polystrata" {
		return s.deleteManagedPolystrataEngine(name, eng, expectedTarget, expectedFP)
	}
	if eng.Family == "strata" {
		return s.deleteManagedStrataEngine(eng, expectedTarget, expectedFP)
	}
	if eng.InstallMode == managedEngineVenvInstallMode || (eng.InstallMode == "binary" && eng.Family == "ninfer") {
		return s.deleteManagedVenvEngine(eng, expectedTarget, expectedFP)
	}
	return errAssetNotDeletable()
}

func managedVenvHasExternalDependents(installDir, selfCanonPath string, engines []registryEntry) bool {
	if otherEngineSharesInstallDir(installDir, selfCanonPath, engines) {
		return true
	}
	touchesInstallDir := func(raw string) bool {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return false
		}
		if pathWithinDirSameFS(installDir, trimmed) {
			return true
		}
		if canon, err := canonical(trimmed); err == nil && pathWithinDirSameFS(installDir, canon) {
			return true
		}
		return false
	}
	for _, other := range engines {
		if other.installation == "" || sameDirectoryEntry(other.path, selfCanonPath) {
			continue
		}
		raw, err := installationBytes(other.installation)
		if err != nil {
			continue
		}
		var decl struct {
			Executable       string   `json:"executable"`
			WorkingDirectory string   `json:"working_directory"`
			RuntimeRoots     []string `json:"runtime_roots"`
			DataDir          string   `json:"data_dir"`
		}
		if json.Unmarshal(raw, &decl) != nil {
			continue
		}
		if touchesInstallDir(decl.Executable) || touchesInstallDir(decl.WorkingDirectory) || touchesInstallDir(decl.DataDir) {
			return true
		}
		for _, root := range decl.RuntimeRoots {
			if touchesInstallDir(root) {
				return true
			}
		}
	}
	return false
}

func managedVenvInstallDir(rawInstPath, canonInstPath, wsEnginesRoot string, resultsRoot *string) (string, managedEngineReceipt, bool) {
	empty := managedEngineReceipt{}
	if wsEnginesRoot == "" || filepath.Base(canonInstPath) != "installation.json" ||
		isSymlinkPath(rawInstPath) || isSymlinkPath(canonInstPath) || isSymlinkPath(filepath.Dir(rawInstPath)) {
		return "", empty, false
	}
	root, err := canonical(wsEnginesRoot)
	if err != nil {
		return "", empty, false
	}
	installDir := filepath.Dir(canonInstPath)
	if sameFileOrPath(installDir, root) || !sameFileOrPath(filepath.Dir(installDir), root) {
		return "", empty, false
	}
	info, err := os.Lstat(installDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 ||
		overlapsResultsRoot(installDir, resultsRoot) {
		return "", empty, false
	}
	receipt, ok := readManagedEngineReceipt(installDir)
	isManagedInstall := receipt.InstallMode == managedEngineVenvInstallMode || (receipt.InstallMode == "binary" && receipt.Family == "ninfer")
	if !ok || !isManagedInstall {
		return "", empty, false
	}
	raw, err := installationBytes(canonInstPath)
	if err != nil {
		return "", empty, false
	}
	var declaration struct {
		Family string `json:"family"`
	}
	if json.Unmarshal(raw, &declaration) != nil || declaration.Family != receipt.Family {
		return "", empty, false
	}
	return installDir, receipt, true
}

func inspectDirTree(root string) (int64, string, error) {
	type inodeAcc struct {
		size  int64
		nlink uint64
		count uint64
	}
	inodes := map[fileInodeKey]*inodeAcc{}
	var total int64
	h := sha256.New()
	var safetyErr error
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if safetyErr == nil {
				safetyErr = walkErr
			}
			_, _ = fmt.Fprintf(h, "err|%s|%v\n", path, walkErr)
			return nil
		}
		if !d.IsDir() && isSealedEvidenceMarker(d.Name()) && safetyErr == nil {
			safetyErr = errUnsafeAssetTree
		}
		if path == root {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			target, _ := os.Readlink(path)
			_, _ = fmt.Fprintf(h, "sym|%s|%s\n", rel, target)
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			_, _ = fmt.Fprintf(h, "dir|%s\n", rel)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			_, _ = fmt.Fprintf(h, "stat|%s|%v\n", rel, err)
			return nil
		}
		_, _ = fmt.Fprintf(h, "file|%s|%d|%d\n", rel, info.Size(), info.ModTime().UnixNano())
		if info.Mode().IsRegular() {
			if key, nlink, ok := fileInodeLinks(path, info); ok {
				acc, exists := inodes[key]
				if !exists {
					acc = &inodeAcc{size: info.Size(), nlink: nlink}
					inodes[key] = acc
				}
				acc.count++
			} else {
				total += info.Size()
			}
		}
		return nil
	})
	for _, acc := range inodes {
		if acc.count >= acc.nlink {
			total += acc.size
		}
	}
	return total, hex.EncodeToString(h.Sum(nil)), safetyErr
}

func verifyManagedVenvTreeSafe(root string) error {
	_, _, err := inspectDirTree(root)
	return err
}

func (s *Service) inspectManagedVenvEngineDelete(u UserSettings, paths *BoundPaths, eng EngineAsset) (AssetDeleteInfo, *ApiError) {
	return s.inspectManagedDirEngineDelete(u, paths, eng, managedVenvScope, managedVenvInstallDirResolver)
}

func (s *Service) inspectManagedDirEngineDelete(
	u UserSettings, paths *BoundPaths, eng EngineAsset, scope string, resolve managedInstallDirResolver,
) (AssetDeleteInfo, *ApiError) {
	rawPath := s.findAssetRawPath("engine", eng.Name, eng.Path)
	installDir, ok := resolve(u, paths, rawPath, eng.Path)
	if !ok {
		return AssetDeleteInfo{}, errAssetNotDeletable()
	}
	reclaimable, manifestHash, safeErr := inspectDirTree(installDir)
	if safeErr != nil {
		return AssetDeleteInfo{}, errAssetNotDeletable()
	}
	if managedVenvHasExternalDependents(installDir, eng.Path, s.registry().engines) {
		return AssetDeleteInfo{}, errAssetNotDeletable()
	}
	raw := fmt.Sprintf("%s|%s|true|%d|%s", scope, installDir, reclaimable, manifestHash)
	sum := sha256.Sum256([]byte(raw))
	return AssetDeleteInfo{
		Kind: "engine", Name: eng.Name, TargetPath: installDir,
		Fingerprint:      hex.EncodeToString(sum[:]),
		ReclaimableBytes: ptr(reclaimable), Scope: scope,
	}, nil
}

var removeStagedManagedEngineDir = os.RemoveAll

type managedInstallDirResolver func(u UserSettings, paths *BoundPaths, rawPath, canonPath string) (string, bool)

const (
	managedVenvScope   = "managed_venv_engine"
	managedStrataScope = "managed_strata_engine"
)

func managedVenvInstallDirResolver(u UserSettings, paths *BoundPaths, rawPath, canonPath string) (string, bool) {
	installDir, _, ok := managedVenvInstallDir(rawPath, canonPath, workspaceEnginesRoot(u, paths), derivedResultsRoot(u, paths))
	return installDir, ok
}

func managedStrataInstallDirResolver(u UserSettings, paths *BoundPaths, rawPath, canonPath string) (string, bool) {
	return managedStrataInstallDir(rawPath, canonPath, workspaceEnginesRoot(u, paths), derivedResultsRoot(u, paths))
}

func (s *Service) deleteManagedVenvEngine(eng EngineAsset, expectedTarget, expectedFP string) *ApiError {
	return s.finishDeleteManagedDirEngine(s.runDeleteManagedDirEngine(eng, expectedTarget, expectedFP, managedVenvScope, managedVenvInstallDirResolver, false))
}

func (s *Service) deleteManagedStrataEngine(eng EngineAsset, expectedTarget, expectedFP string) *ApiError {
	return s.finishDeleteManagedDirEngine(s.runDeleteManagedDirEngine(eng, expectedTarget, expectedFP, managedStrataScope, managedStrataInstallDirResolver, false))
}

func (s *Service) finishDeleteManagedDirEngine(failure *ApiError) *ApiError {
	if failure == nil {
		s.VerifyEngines()
		_ = s.RefreshAssets()
		s.publishEngineUpdatesEvent(false)
	}
	return failure
}

func (s *Service) runDeleteManagedVenvEngine(eng EngineAsset, expectedTarget, expectedFP string) *ApiError {
	return s.runDeleteManagedDirEngine(eng, expectedTarget, expectedFP, managedVenvScope, managedVenvInstallDirResolver, false)
}

// fromUpgrade lets the managed-setup task that just finished retire the version it replaced;
// every other guard (dependents, running services, sweeps) still applies.
func (s *Service) runDeleteManagedDirEngine(
	eng EngineAsset, expectedTarget, expectedFP, scope string, resolve managedInstallDirResolver,
	fromUpgrade bool,
) *ApiError {
	rawPath := s.findAssetRawPath("engine", eng.Name, eng.Path)
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.mu.Lock()
	if !fromUpgrade && s.assetWorkspaceBusyLocked() {
		s.mu.Unlock()
		return workspaceBusyError()
	}
	s.deletingAssets++
	u, paths := clone(s.settings), s.paths
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.deletingAssets--
		s.mu.Unlock()
	}()

	installDir, ok := resolve(u, paths, rawPath, eng.Path)
	if !ok || managedVenvHasExternalDependents(installDir, eng.Path, s.registry().engines) || verifyManagedVenvTreeSafe(installDir) != nil {
		return errAssetNotDeletable()
	}
	if expectedTarget != "" && (!sameFileOrPath(installDir, expectedTarget) ||
		expectedFP != "" && standardAssetDeleteFingerprint(scope, installDir) != expectedFP) {
		return deleteTargetChangedError()
	}
	removeRaw := map[string]bool{}
	for _, rawInst := range u.EngineInstallations {
		if canon, err := canonical(rawInst); err == nil && pathWithinDirSameFS(installDir, canon) {
			removeRaw[rawInst] = true
		}
	}
	stagedDir := filepath.Join(filepath.Dir(installDir), ".inferyard-uninstall-"+filepath.Base(installDir)+"-"+uuid())
	if err := os.Rename(installDir, stagedDir); err != nil {
		return Err("internal_error")
	}
	nextU := clone(u)
	nextU.EngineInstallations = slices.DeleteFunc(slices.Clone(nextU.EngineInstallations), func(raw string) bool { return removeRaw[raw] })
	if len(removeRaw) > 0 {
		if _, saveErr := s.saveSettings(nextU); saveErr != nil {
			_ = os.Rename(stagedDir, installDir)
			return saveErr
		}
	}
	removeErr := removeStagedManagedEngineDir(stagedDir)
	s.mu.Lock()
	s.pruneAssetSnapshotLocked("engine", installDir)
	s.mu.Unlock()
	s.checkMu.Lock()
	for path := range s.checks {
		if pathWithinDirSameFS(installDir, path) {
			delete(s.checks, path)
		}
	}
	for path := range s.checkInflight {
		if pathWithinDirSameFS(installDir, path) {
			delete(s.checkInflight, path)
		}
	}
	s.checkMu.Unlock()
	if removeErr != nil && !os.IsNotExist(removeErr) {
		apiErr := Err("internal_error")
		apiErr.Message = l10n.TR("core.asset.err.polystrata_staged_cleanup_failed")
		return apiErr
	}
	return nil
}
