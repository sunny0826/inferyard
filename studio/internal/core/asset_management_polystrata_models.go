package core

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type polystrataModelDeletePlan struct {
	configPath        string
	dataDirs          []string
	protectedPaths    []string
	files             []string
	dirs              []string
	reclaimableBytes  int64
	preservedShared   bool
	preservedExternal bool
}

type protectedPolystrataRefs struct {
	fileInfos  []os.FileInfo
	files      []string
	dirs       []string
	cfgs       []string
	unreadable bool
}

func sameDirectoryEntry(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	if !sameFileOrPath(ca, cb) {
		return false
	}
	dirA, dirB := filepath.Dir(ca), filepath.Dir(cb)
	if !sameFileOrPath(dirA, dirB) {
		return false
	}
	baseA, baseB := filepath.Base(ca), filepath.Base(cb)
	if baseA == baseB {
		return true
	}
	if !strings.EqualFold(baseA, baseB) {
		return false
	}
	entries, err := os.ReadDir(dirA)
	if err != nil {
		return false
	}
	distinct := 0
	for _, entry := range entries {
		if entry.Name() == baseA || entry.Name() == baseB {
			distinct++
		}
	}
	return distinct < 2
}

func containsSameDirEntry(list []string, target string) bool {
	return slices.ContainsFunc(list, func(prev string) bool { return sameDirectoryEntry(prev, target) })
}

func appendUniqueAssetFile(files *[]assetFileSize, candidate assetFileSize) {
	if slices.ContainsFunc(*files, func(existing assetFileSize) bool { return sameDirectoryEntry(existing.path, candidate.path) }) {
		return
	}
	*files = append(*files, candidate)
}

func findOwningPolystrataDecl(u UserSettings, paths *BoundPaths, wsEnginesRoot, canonCfgPath string) (string, string) {
	cfgDir := filepath.Dir(canonCfgPath)
	var workDir, dataDir string
	walkPolystrataSearchDirs(
		allKnownEngineInstallations(u, wsEnginesRoot),
		defaultManagedPolystrataDataDirs(u, paths, wsEnginesRoot),
		false,
		func(dir, wd, dd string) bool {
			if canonDir, cerr := canonical(dir); cerr == nil && sameFileOrPath(canonDir, cfgDir) {
				workDir, dataDir = wd, dd
				return false
			}
			return true
		},
	)
	return workDir, dataDir
}

func collectOtherPolystrataProtectedRefs(u UserSettings, paths *BoundPaths, wsEnginesRoot, targetCanonCfg string) protectedPolystrataRefs {
	prot := protectedPolystrataRefs{}
	seenDirs := map[string]bool{}
	seenFiles := map[string]bool{}
	recordFile := func(p string) {
		if seenFiles[p] {
			return
		}
		seenFiles[p] = true
		prot.files = append(prot.files, p)
		if info, err := os.Lstat(p); err == nil {
			prot.fileInfos = append(prot.fileInfos, info)
		}
	}

	skip := func(p string) bool { return targetCanonCfg != "" && sameDirectoryEntry(p, targetCanonCfg) }
	onUnreadable := func() bool { prot.unreadable = true; return true }
	onConfig := func(full, resolved, workDir, dataDir string) bool {
		for _, cfgEntry := range []string{resolved, filepath.Clean(full)} {
			if !containsSameDirEntry(prot.cfgs, cfgEntry) {
				prot.cfgs = append(prot.cfgs, cfgEntry)
			}
			recordFile(cfgEntry)
		}
		files, dirs, ok := resolvePolystrataConfigRefsProtected(resolved, workDir, dataDir)
		if !ok {
			prot.unreadable = true
			return true
		}
		for _, f := range files {
			recordFile(f.path)
		}
		for _, d := range dirs {
			if !seenDirs[d] {
				seenDirs[d] = true
				prot.dirs = append(prot.dirs, d)
			}
			for _, f := range collectNonSymlinkDirFiles(d, 6) {
				recordFile(f.path)
			}
		}
		return true
	}

	walkPolystrataConfigFiles(
		allKnownEngineInstallations(u, wsEnginesRoot),
		defaultManagedPolystrataDataDirs(u, paths, wsEnginesRoot),
		skip, onUnreadable, onConfig,
	)
	return prot
}

func (p protectedPolystrataRefs) touchesFile(path string) bool {
	if p.unreadable || slices.ContainsFunc(p.files, func(pf string) bool { return sameFileOrPath(pf, path) }) {
		return true
	}
	if info, err := os.Lstat(path); err == nil {
		if slices.ContainsFunc(p.fileInfos, func(pfInfo os.FileInfo) bool { return os.SameFile(info, pfInfo) }) {
			return true
		}
	}
	return slices.ContainsFunc(p.dirs, func(pd string) bool { return pathWithinDirSameFS(pd, path) })
}

func (p protectedPolystrataRefs) touchesDir(dir string) bool {
	if p.unreadable {
		return true
	}
	return slices.ContainsFunc(p.cfgs, func(c string) bool { return pathWithinDirSameFS(dir, c) }) ||
		slices.ContainsFunc(p.dirs, func(pd string) bool { return touchesSameOrWithin(dir, pd) || pathWithinDirSameFS(pd, dir) }) ||
		slices.ContainsFunc(p.files, func(pf string) bool { return pathWithinDirSameFS(dir, pf) })
}

func isProtectedPolystrataContainer(canonDir string, managedDataDirs []string) bool {
	return slices.ContainsFunc(managedDataDirs, func(dd string) bool {
		return sameFileOrPath(canonDir, dd) ||
			sameFileOrPath(canonDir, filepath.Join(dd, "models")) ||
			sameFileOrPath(canonDir, filepath.Join(dd, "packs"))
	})
}

func planPolystrataModelDelete(u UserSettings, paths *BoundPaths, wsEnginesRoot, rawCfgPath, canonCfgPath string) (polystrataModelDeletePlan, *ApiError) {
	resultsRoot := derivedResultsRoot(u, paths)
	scope := polystrataManagedScopeFor(u, paths, wsEnginesRoot)
	if !isManagedPolystrataModelDeletable(rawCfgPath, canonCfgPath, scope, resultsRoot) {
		return polystrataModelDeletePlan{}, errAssetNotDeletable()
	}
	cfgInfo, err := os.Lstat(canonCfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return polystrataModelDeletePlan{}, Err("not_found")
		}
		return polystrataModelDeletePlan{}, errAssetNotDeletable()
	}
	if !cfgInfo.Mode().IsRegular() || isSealedEvidenceMarker(filepath.Base(canonCfgPath)) {
		return polystrataModelDeletePlan{}, errAssetNotDeletable()
	}

	workDir, dataDir := findOwningPolystrataDecl(u, paths, wsEnginesRoot, canonCfgPath)
	targetFiles, targetDirs := resolvePolystrataConfigRefsLenient(canonCfgPath, workDir, dataDir)
	prot := collectOtherPolystrataProtectedRefs(u, paths, wsEnginesRoot, canonCfgPath)
	protectedPaths := registeredInstallationProtectedPaths(u, paths, wsEnginesRoot)

	plan := polystrataModelDeletePlan{
		configPath:     canonCfgPath,
		dataDirs:       scope.dataDirs,
		protectedPaths: append(slices.Clone(protectedPaths), prot.dirs...),
	}
	inManagedInstall := pathStrictlyInsideAnySameFS(canonCfgPath, scope.installDirs)

	for _, d := range targetDirs {
		if slices.ContainsFunc(plan.dirs, func(prev string) bool { return pathWithinDirSameFS(prev, d) }) {
			continue
		}
		if !pathStrictlyInsideAnySameFS(d, scope.dataDirs) {
			if !(len(targetFiles) == 0 && len(targetDirs) == 1 && sameFileOrPath(d, filepath.Dir(canonCfgPath)) && inManagedInstall) {
				plan.preservedExternal = true
			}
			continue
		}
		if isProtectedPolystrataContainer(d, scope.dataDirs) {
			continue
		}
		if prot.touchesDir(d) || slices.ContainsFunc(protectedPaths, func(p string) bool { return touchesSameOrWithin(d, p) }) {
			plan.preservedShared = true
			continue
		}
		if isSymlinkPath(d) || overlapsResultsRoot(d, resultsRoot) || verifyAssetTreeSafe(d, true) != nil {
			return polystrataModelDeletePlan{}, errAssetNotDeletable()
		}
		plan.dirs = append(plan.dirs, d)
	}

	cfgInsideDeletedDir := slices.ContainsFunc(plan.dirs, func(d string) bool { return pathWithinDirSameFS(d, canonCfgPath) })

	for _, f := range targetFiles {
		if slices.ContainsFunc(plan.dirs, func(d string) bool { return pathWithinDirSameFS(d, f.path) }) {
			continue
		}
		if !pathStrictlyInsideAnySameFS(f.path, scope.dataDirs) {
			plan.preservedExternal = true
			continue
		}
		if prot.touchesFile(f.path) || slices.ContainsFunc(protectedPaths, func(p string) bool { return sameFileOrPath(f.path, p) }) {
			plan.preservedShared = true
			continue
		}
		if isSymlinkPath(f.path) || overlapsResultsRoot(f.path, resultsRoot) || isSealedEvidenceMarker(filepath.Base(f.path)) {
			return polystrataModelDeletePlan{}, errAssetNotDeletable()
		}
		plan.files = append(plan.files, f.path)
		if doneMarker := f.path + ".done"; isRegularNonSymlink(doneMarker) && !prot.touchesFile(doneMarker) && !overlapsResultsRoot(doneMarker, resultsRoot) {
			plan.files = append(plan.files, doneMarker)
		}
	}

	reclaimFiles := append([]string(nil), plan.files...)
	if !cfgInsideDeletedDir {
		reclaimFiles = append(reclaimFiles, plan.configPath)
	}
	plan.reclaimableBytes = reclaimableDiskBytes(plan.dirs, reclaimFiles)
	return plan, nil
}

func pruneEmptyPolystrataDataDirs(startDirs, managedDataDirs, protectedPaths []string, resultsRoot *string) {
	for _, start := range startDirs {
		for cur := filepath.Clean(start); pathStrictlyInsideAnySameFS(cur, managedDataDirs) && !isProtectedPolystrataContainer(cur, managedDataDirs); cur = filepath.Dir(cur) {
			if isSymlinkPath(cur) || overlapsResultsRoot(cur, resultsRoot) ||
				slices.ContainsFunc(protectedPaths, func(p string) bool { return touchesSameOrWithin(cur, p) }) {
				break
			}
			if entries, err := os.ReadDir(cur); err != nil || len(entries) != 0 || os.Remove(cur) != nil {
				break
			}
		}
	}
}

type stagedDeleteTarget struct {
	orig   string
	staged string
	isDir  bool
}

func stagePolystrataDeleteTargets(targets []stagedDeleteTarget) ([]stagedDeleteTarget, error) {
	staged := make([]stagedDeleteTarget, 0, len(targets))
	rollback := func() {
		for i := len(staged) - 1; i >= 0; i-- {
			_ = os.Rename(staged[i].staged, staged[i].orig)
		}
	}
	for _, t := range targets {
		stagedPath := filepath.Join(filepath.Dir(t.orig), ".inferyard-del-"+uuid()+"-"+filepath.Base(t.orig))
		if err := os.Rename(t.orig, stagedPath); err != nil {
			rollback()
			return nil, err
		}
		staged = append(staged, stagedDeleteTarget{orig: t.orig, staged: stagedPath, isDir: t.isDir})
		if t.isDir {
			if err := checkDirTreeWritable(stagedPath); err != nil {
				rollback()
				return nil, err
			}
		}
	}
	return staged, nil
}

func (s *Service) deleteManagedPolystrataModel(rawCfgPath, canonCfgPath, expectedTarget, expectedFP string) *ApiError {
	mutated, err := s.runDeleteManagedPolystrataModel(rawCfgPath, canonCfgPath, expectedTarget, expectedFP)
	if mutated || err == nil {
		_ = s.RefreshAssets()
	}
	return err
}

func (s *Service) runDeleteManagedPolystrataModel(rawCfgPath, canonCfgPath, expectedTarget, expectedFP string) (bool, *ApiError) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()

	u, paths, done, busyErr := s.beginAssetDelete(nil)
	if busyErr != nil {
		return false, busyErr
	}
	defer done()

	plan, err := planPolystrataModelDelete(u, paths, workspaceEnginesRoot(u, paths), rawCfgPath, canonCfgPath)
	if err != nil {
		return false, err
	}
	if expectedTarget != "" && (!sameFileOrPath(plan.configPath, expectedTarget) ||
		(expectedFP != "" && polystrataModelDeleteFingerprint(plan) != expectedFP)) {
		return false, deleteTargetChangedError()
	}

	var targets []stagedDeleteTarget
	if !slices.ContainsFunc(plan.dirs, func(d string) bool { return pathWithinDirSameFS(d, plan.configPath) }) {
		targets = append(targets, stagedDeleteTarget{orig: plan.configPath})
	}
	for _, dir := range plan.dirs {
		targets = append(targets, stagedDeleteTarget{orig: dir, isDir: true})
	}
	for _, file := range plan.files {
		targets = append(targets, stagedDeleteTarget{orig: file})
	}

	staged, stageErr := stagePolystrataDeleteTargets(targets)
	if stageErr != nil {
		if os.IsNotExist(stageErr) {
			return false, Err("not_found")
		}
		return false, Err("internal_error")
	}

	var removeErr error
	var pruneDirs, removedOrigs []string
	for _, entry := range staged {
		var rmErr error
		if entry.isDir {
			rmErr = os.RemoveAll(entry.staged)
		} else {
			rmErr = os.Remove(entry.staged)
		}
		if rmErr != nil && !os.IsNotExist(rmErr) {
			if removeErr == nil {
				removeErr = rmErr
			}
			continue
		}
		removedOrigs = append(removedOrigs, entry.orig)
		if !entry.isDir && sameFileOrPath(entry.orig, plan.configPath) {
			if pathStrictlyInsideAnySameFS(plan.configPath, plan.dataDirs) {
				pruneDirs = append(pruneDirs, filepath.Dir(plan.configPath))
			}
		} else {
			pruneDirs = append(pruneDirs, filepath.Dir(entry.orig))
		}
	}
	pruneEmptyPolystrataDataDirs(pruneDirs, plan.dataDirs, plan.protectedPaths, derivedResultsRoot(u, paths))

	s.mu.Lock()
	for _, orig := range removedOrigs {
		s.pruneAssetSnapshotLocked("model", orig)
	}
	s.pruneAssetSnapshotLocked("model", plan.configPath)
	s.mu.Unlock()
	if removeErr != nil {
		return true, Err("internal_error")
	}
	return true, nil
}
