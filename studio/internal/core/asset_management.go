package core

import (
	"errors"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type SuggestedModelDir struct {
	Label string
	Path  string
}

func activeModelRoots(u UserSettings, paths *BoundPaths) []string {
	roots := []string{}
	seen := map[string]bool{}
	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.ContainsRune(trimmed, 0) {
			return
		}
		clean := filepath.Clean(trimmed)
		key := cleanOrCanonical(clean)
		if seen[key] {
			return
		}
		seen[key] = true
		roots = append(roots, clean)
	}
	if m := derivedModelsRoot(u, paths); m != nil {
		add(*m)
	}
	for _, extra := range u.ExtraModelsRoots {
		add(extra)
	}
	return roots
}

func workspaceEnginesRoot(u UserSettings, paths *BoundPaths) string {
	if paths != nil && strings.TrimSpace(paths.Engines) != "" {
		return filepath.Clean(paths.Engines)
	}
	if u.WorkspaceRoot != nil && strings.TrimSpace(*u.WorkspaceRoot) != "" {
		return filepath.Join(filepath.Clean(*u.WorkspaceRoot), "engines")
	}
	return ""
}

func isSymlinkPath(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func strictlyInsideAnyRoot(canonPath string, roots []string) (string, bool) {
	if canonPath == "" || !filepath.IsAbs(canonPath) {
		return "", false
	}
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		canonRoot, err := canonical(root)
		if err != nil || !filepath.IsAbs(canonRoot) {
			continue
		}
		if canonPath != canonRoot && withinCanonicalDir(canonRoot, canonPath) {
			return canonRoot, true
		}
	}
	return "", false
}

func overlapsResultsRoot(canonTarget string, resultsRoot *string) bool {
	if resultsRoot == nil || strings.TrimSpace(*resultsRoot) == "" {
		return false
	}
	canonResults, err := canonical(*resultsRoot)
	if err != nil {
		return true
	}
	return canonTarget == canonResults ||
		withinCanonicalDir(canonResults, canonTarget) ||
		withinCanonicalDir(canonTarget, canonResults)
}

func isPathDeletableUnderRoots(rawPath, canonPath string, roots []string, resultsRoot *string) bool {
	if isSymlinkPath(rawPath) || isSymlinkPath(canonPath) {
		return false
	}
	if _, ok := strictlyInsideAnyRoot(canonPath, roots); !ok {
		return false
	}
	return !overlapsResultsRoot(canonPath, resultsRoot)
}

func isModelDeletable(rawPath, canonPath string, modelRoots []string, resultsRoot *string) bool {
	return isPathDeletableUnderRoots(rawPath, canonPath, modelRoots, resultsRoot)
}

func isEngineDeletable(rawPath, canonPath, kind, wsEnginesRoot string, resultsRoot *string) bool {
	if kind == "local_installation" || strings.TrimSpace(wsEnginesRoot) == "" {
		return false
	}
	return isPathDeletableUnderRoots(rawPath, canonPath, []string{wsEnginesRoot}, resultsRoot)
}

func SuggestLocalModelDirs(existing []string) []SuggestedModelDir {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil
	}
	seen := map[string]bool{}
	for _, raw := range existing {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			seen[filepath.Clean(trimmed)] = true
			if c, err := canonical(trimmed); err == nil {
				seen[c] = true
			}
		}
	}
	candidates := []SuggestedModelDir{
		{Label: "LM Studio", Path: filepath.Join(home, ".lmstudio", "models")},
		{Label: "Hugging Face", Path: filepath.Join(home, ".cache", "huggingface", "hub")},
		{Label: "Ollama", Path: filepath.Join(home, ".ollama", "models")},
		{Label: "~/models", Path: filepath.Join(home, "models")},
	}
	out := []SuggestedModelDir{}
	for _, cand := range candidates {
		canon, ok := canonicalNonSymlinkDir(cand.Path)
		if !ok || seen[canon] {
			continue
		}
		if info, err := os.Stat(canon); err != nil || !info.IsDir() {
			continue
		}
		seen[canon] = true
		out = append(out, SuggestedModelDir{Label: cand.Label, Path: canon})
	}
	return out
}

func (s *Service) RevealAsset(kind, name string) *ApiError {
	if (kind != "model" && kind != "engine") || strings.TrimSpace(name) == "" {
		return Err("invalid_request")
	}
	assetPath, _ := s.lookupAsset(kind, name)
	if assetPath == "" {
		return Err("not_found")
	}
	info, err := os.Stat(assetPath)
	if err != nil {
		if os.IsNotExist(err) {
			return Err("not_found")
		}
		return Err("internal_error")
	}
	target := assetPath
	if !info.IsDir() {
		target = filepath.Dir(assetPath)
	}
	if err := OpenPathInOS(target); err != nil {
		return Err("internal_error")
	}
	return nil
}

func (s *Service) lookupAsset(kind, name string) (path string, deletable bool) {
	reg := s.Registry()
	if kind == "model" {
		for _, m := range reg.Models {
			if m.Name == name {
				return m.Path, m.Deletable
			}
		}
		return "", false
	}
	for _, e := range reg.Engines {
		if e.Name == name {
			return e.Path, e.Deletable
		}
	}
	return "", false
}

func errAssetNotDeletable() *ApiError {
	return &ApiError{
		Code:        "asset_not_deletable",
		Message:     l10n.TR("core.asset.err.not_deletable"),
		Limitations: []string{},
	}
}

func (s *Service) assetWorkspaceBusyLocked() bool {
	if s.orphan != nil || len(s.orphanedServices) > 0 || len(s.preparingServices) > 0 ||
		s.deletingAssets > 0 || s.activeSweep != "" || s.runsActiveLocked() || s.hasActiveManagedServicesLocked() {
		return true
	}
	if s.engine != nil && isActiveServiceState(s.engine.state.State) {
		return true
	}
	for _, d := range s.downloads {
		if d.Task.State == "downloading" {
			return true
		}
	}
	return false
}

func isSealedEvidenceMarker(name string) bool {
	switch name {
	case "manifest.json", "events.jsonl", "studio.json", "run-result.json":
		return true
	default:
		return false
	}
}

func canRemoveSingleGGUFDir(parent, matchedRoot, ggufName string) bool {
	if parent == matchedRoot || filepath.Dir(parent) != matchedRoot || isSymlinkPath(parent) {
		return false
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 || entry.IsDir() {
			return false
		}
		name := entry.Name()
		if name != ggufName && name != "source.json" && name != "model-assets.json" && !strings.HasSuffix(name, ".part") {
			return false
		}
	}
	return true
}

func resolveEngineDeleteTarget(canonAsset, wsEnginesCanon, name string, engines []EngineAsset) string {
	rel, err := filepath.Rel(wsEnginesCanon, canonAsset)
	if err != nil {
		return canonAsset
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 {
		return canonAsset
	}
	topChild := filepath.Join(wsEnginesCanon, parts[0])
	if len(parts) == 2 || (len(parts) == 3 && parts[1] == "bin") {
		return topChild
	}
	shared := slices.ContainsFunc(engines, func(other EngineAsset) bool {
		if other.Name == name || other.Path == "" {
			return false
		}
		otherCanon, err := canonical(other.Path)
		return err == nil && withinCanonicalDir(topChild, otherCanon)
	})
	if !shared {
		return topChild
	}
	parent := filepath.Dir(canonAsset)
	if filepath.Base(parent) == "bin" && filepath.Dir(parent) != wsEnginesCanon {
		return filepath.Dir(parent)
	}
	if parent != wsEnginesCanon {
		return parent
	}
	return canonAsset
}

var errUnsafeAssetTree = errors.New("unsafe asset tree")

func verifyAssetTreeSafe(target string, isDir bool) error {
	if !isDir {
		if isSealedEvidenceMarker(filepath.Base(target)) {
			return errUnsafeAssetTree
		}
		return nil
	}
	canonTarget, err := canonical(target)
	if err != nil {
		return errUnsafeAssetTree
	}
	return filepath.WalkDir(canonTarget, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && isSealedEvidenceMarker(d.Name()) {
			return errUnsafeAssetTree
		}
		if d.Type()&os.ModeSymlink != 0 {
			resolved, linkErr := filepath.EvalSymlinks(path)
			if linkErr != nil || !withinCanonicalDir(canonTarget, resolved) || isSealedEvidenceMarker(filepath.Base(resolved)) {
				return errUnsafeAssetTree
			}
		}
		return nil
	})
}

func statNonSymlinkCanonical(path string) (os.FileInfo, string, *ApiError) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", Err("not_found")
		}
		return nil, "", errAssetNotDeletable()
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, "", errAssetNotDeletable()
	}
	canon, err := canonical(path)
	if err != nil {
		return nil, "", errAssetNotDeletable()
	}
	return info, canon, nil
}

func (s *Service) DeleteManagedAsset(kind, name string) *ApiError {
	return s.deleteManagedAssetInternal(kind, name, "", "")
}

func (s *Service) DeleteManagedAssetVerified(kind, name, expectedTargetPath, expectedFingerprint string) *ApiError {
	return s.deleteManagedAssetInternal(kind, name, expectedTargetPath, expectedFingerprint)
}

func (s *Service) deleteManagedAssetInternal(kind, name, expectedTargetPath, expectedFingerprint string) *ApiError {
	if (kind != "model" && kind != "engine") || strings.TrimSpace(name) == "" {
		return Err("invalid_request")
	}
	s.mu.Lock()
	if s.assetWorkspaceBusyLocked() {
		s.mu.Unlock()
		return workspaceBusyError()
	}
	u, paths := clone(s.settings), s.paths
	s.mu.Unlock()

	reg := s.Registry()
	var assetPath string
	if kind == "engine" {
		for _, eng := range reg.Engines {
			if eng.Name != name {
				continue
			}
			if !eng.Deletable {
				return errAssetNotDeletable()
			}
			if eng.Kind == "local_installation" {
				return s.deleteManagedLocalInstallationEngine(name, eng, expectedTargetPath, expectedFingerprint)
			}
			assetPath = eng.Path
			break
		}
	} else {
		for _, mod := range reg.Models {
			if mod.Name != name {
				continue
			}
			if !mod.Deletable {
				return errAssetNotDeletable()
			}
			if mod.Format == "strata_pack" {
				return s.deleteManagedPolystrataModel(s.findAssetRawPath("model", name, mod.Path), mod.Path, expectedTargetPath, expectedFingerprint)
			}
			assetPath = mod.Path
			break
		}
	}
	if assetPath == "" {
		return Err("not_found")
	}

	assetInfo, canonAsset, statErr := statNonSymlinkCanonical(assetPath)
	if statErr != nil {
		return statErr
	}

	var allowedRoots, protectedDataDirs []string
	var prot protectedPolystrataRefs
	if kind == "model" {
		allowedRoots = activeModelRoots(u, paths)
		wsEngines := workspaceEnginesRoot(u, paths)
		protectedDataDirs = protectedPolystrataDataDirs(u, paths, wsEngines)
		prot = collectOtherPolystrataProtectedRefs(u, paths, wsEngines, "")
	} else if wsEngines := workspaceEnginesRoot(u, paths); wsEngines != "" {
		allowedRoots = []string{wsEngines}
	}
	matchedRoot, ok := strictlyInsideAnyRoot(canonAsset, allowedRoots)
	if !ok {
		return errAssetNotDeletable()
	}

	deleteTarget := canonAsset
	if kind == "model" {
		deleteTarget = resolveStandardModelDeleteTarget(canonAsset, matchedRoot, assetInfo.IsDir(), protectedDataDirs)
	} else {
		deleteTarget = resolveEngineDeleteTarget(canonAsset, matchedRoot, name, reg.Engines)
	}

	targetInfo, canonDelete, statErr := statNonSymlinkCanonical(deleteTarget)
	if statErr != nil {
		return statErr
	}
	if _, ok := strictlyInsideAnyRoot(canonDelete, allowedRoots); !ok ||
		overlapsResultsRoot(canonDelete, derivedResultsRoot(u, paths)) ||
		verifyAssetTreeSafe(canonDelete, targetInfo.IsDir()) != nil ||
		(kind == "model" && isStandardModelProtectedByPolystrata(canonAsset, canonDelete, targetInfo.IsDir(), protectedDataDirs, prot)) {
		return errAssetNotDeletable()
	}
	if expectedTargetPath != "" && (!sameFileOrPath(canonDelete, expectedTargetPath) ||
		(expectedFingerprint != "" && standardAssetDeleteFingerprint(kind, canonDelete) != expectedFingerprint)) {
		return deleteTargetChangedError()
	}

	s.mu.Lock()
	if s.assetWorkspaceBusyLocked() {
		s.mu.Unlock()
		return workspaceBusyError()
	}
	s.deletingAssets++
	var err error
	if targetInfo.IsDir() {
		err = os.RemoveAll(canonDelete)
	} else {
		err = os.Remove(canonDelete)
	}
	if err == nil {
		s.pruneAssetSnapshotLocked(kind, canonDelete)
	}
	s.deletingAssets--
	s.mu.Unlock()
	if err != nil {
		if os.IsNotExist(err) {
			return Err("not_found")
		}
		return Err("internal_error")
	}
	if refreshErr := s.RefreshAssets(); refreshErr != nil && refreshErr.Code != "conflict" {
		return nil
	}
	return nil
}

func (s *Service) pruneAssetSnapshotLocked(kind, canonDelete string) {
	if s.assets.Parsed == nil && len(s.assets.Snapshot) > 0 {
		if parsed, err := inferyard.ParseAssetScan(s.assets.Snapshot); err == nil {
			s.assets.Parsed = &parsed
		}
	}
	if s.assets.Parsed == nil {
		return
	}
	matchesDeleted := func(raw string) bool {
		c := cleanOrCanonical(raw)
		return c == canonDelete || withinCanonicalDir(canonDelete, c)
	}
	if kind == "model" {
		s.assets.Parsed.Models = slices.DeleteFunc(s.assets.Parsed.Models, func(m inferyard.ScannedModel) bool {
			return matchesDeleted(m.Path)
		})
		if s.assets.Parsed.TotalModelBytes != nil {
			var total int64
			for _, m := range s.assets.Parsed.Models {
				if m.SizeBytes != nil && *m.SizeBytes > 0 {
					total += *m.SizeBytes
				}
			}
			s.assets.Parsed.TotalModelBytes = &total
		}
	} else {
		s.assets.Parsed.Engines = slices.DeleteFunc(s.assets.Parsed.Engines, func(e inferyard.ScannedEngine) bool {
			return matchesDeleted(e.Path)
		})
	}
	s.assets.Snapshot = nil
}
