package core

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var workspaceArtifactDirs = []string{"candidates", "bound", "results", "reports"}

type WorkspaceCleanupResult struct {
	Removed []string `json:"removed"`
}

func (s *Service) CleanWorkspaceArtifacts() (WorkspaceCleanupResult, *ApiError) {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return WorkspaceCleanupResult{}, Err("service_closing")
	}
	if s.orphan != nil || len(s.orphanedServices) > 0 || len(s.preparingServices) > 0 || s.deletingAssets > 0 || s.activeSweep != "" || s.runsActiveLocked() {
		s.mu.Unlock()
		return WorkspaceCleanupResult{}, Err("run_active")
	}
	s.deletingAssets++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.deletingAssets--
		s.mu.Unlock()
	}()

	u, paths := s.userSettings(), s.BoundPaths()
	ws := workspaceRoot(u)
	if paths != nil && strings.TrimSpace(paths.Workspace) != "" {
		ws = ptr(paths.Workspace)
	}
	extResults := s.resultsRoot(u)
	hasWS, hasExtResults := ws != nil && strings.TrimSpace(*ws) != "", extResults != nil && strings.TrimSpace(*extResults) != ""
	if !hasWS && !hasExtResults {
		return WorkspaceCleanupResult{}, Err("settings_incomplete")
	}

	protectedRoots := canonicalProtectedRoots(u, paths)
	type cleanupTarget struct {
		path         string
		contentsOnly bool
	}
	targets := make([]cleanupTarget, 0, len(workspaceArtifactDirs)+3)
	var seen []string
	var canonWS string
	wsPresent := false

	addWSTarget := func(target string, requireDir, requireReg, checkProtected, allowContentsOnly, dedup bool) *ApiError {
		st, err := os.Lstat(target)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil || st.Mode()&os.ModeSymlink != 0 || (requireDir && !st.IsDir()) || (requireReg && !st.Mode().IsRegular()) {
			return Err("io_error")
		}
		canonTarget, cErr := canonical(target)
		if cErr != nil || sameFileOrPath(canonTarget, canonWS) || !pathWithinDirSameFS(canonWS, canonTarget) ||
			(checkProtected && overlapsAnyRoot(canonTarget, protectedRoots)) {
			return Err("io_error")
		}
		if !dedup || appendUniqueSamePath(&seen, canonTarget) {
			targets = append(targets, cleanupTarget{path: target, contentsOnly: allowContentsOnly && st.IsDir()})
		}
		return nil
	}

	if hasWS {
		wsPath := filepath.Clean(strings.TrimSpace(*ws))
		if isSymlinkPath(wsPath) {
			return WorkspaceCleanupResult{}, Err("io_error")
		}
		info, err := os.Lstat(wsPath)
		if err != nil && !os.IsNotExist(err) {
			return WorkspaceCleanupResult{}, Err("io_error")
		}
		if err == nil {
			if !info.IsDir() {
				return WorkspaceCleanupResult{}, Err("io_error")
			}
			if !isInitializedWorkspace(wsPath) {
				return WorkspaceCleanupResult{}, Err("settings_incomplete")
			}
			var cErr error
			if canonWS, cErr = canonical(wsPath); cErr != nil || !filepath.IsAbs(canonWS) {
				return WorkspaceCleanupResult{}, Err("io_error")
			}
			wsPresent = true
			for _, name := range workspaceArtifactDirs {
				if apiErr := addWSTarget(filepath.Join(wsPath, name), false, false, true, true, true); apiErr != nil {
					return WorkspaceCleanupResult{}, apiErr
				}
			}
			if apiErr := addWSTarget(filepath.Join(wsPath, "logs", "context-speed-tasks"), true, false, true, false, true); apiErr != nil {
				return WorkspaceCleanupResult{}, apiErr
			}
			if apiErr := addWSTarget(filepath.Join(wsPath, exclusivitySidecarName), false, true, false, false, false); apiErr != nil {
				return WorkspaceCleanupResult{}, apiErr
			}
		}
	}

	if hasExtResults {
		resPath := filepath.Clean(strings.TrimSpace(*extResults))
		if isSymlinkPath(resPath) {
			return WorkspaceCleanupResult{}, Err("io_error")
		}
		if st, err := os.Lstat(resPath); err == nil && st.IsDir() {
			canonRes, cErr := canonical(resPath)
			if cErr != nil || !filepath.IsAbs(canonRes) {
				return WorkspaceCleanupResult{}, Err("io_error")
			}
			if (!wsPresent || !sameFileOrPath(canonRes, canonWS)) && appendUniqueSamePath(&seen, canonRes) {
				if overlapsAnyRoot(canonRes, protectedRoots) {
					return WorkspaceCleanupResult{}, Err("io_error")
				}
				targets = append(targets, cleanupTarget{path: resPath, contentsOnly: true})
			}
		} else if err != nil && !os.IsNotExist(err) {
			return WorkspaceCleanupResult{}, Err("io_error")
		}
	}

	removed := []string{}
	for _, t := range targets {
		if t.contentsOnly {
			entries, readErr := os.ReadDir(t.path)
			if readErr != nil {
				return WorkspaceCleanupResult{}, Err("io_error")
			}
			for _, entry := range entries {
				child := filepath.Join(t.path, entry.Name())
				if isSymlinkPath(child) || os.RemoveAll(child) != nil {
					return WorkspaceCleanupResult{}, Err("io_error")
				}
				removed = append(removed, child)
			}
			continue
		}
		if os.RemoveAll(t.path) != nil {
			return WorkspaceCleanupResult{}, Err("io_error")
		}
		removed = append(removed, t.path)
	}

	s.caches.clearAll()
	s.mu.Lock()
	s.history = RunHistoryResponse{}
	s.runs = slices.DeleteFunc(s.runs, func(r *runEntry) bool { return r == nil || terminal(r.Task.State) })
	s.mu.Unlock()
	return WorkspaceCleanupResult{Removed: removed}, nil
}

func (s *Service) CleanRemoteReportCache(nodeIDs ...string) (WorkspaceCleanupResult, *ApiError) {
	if len(nodeIDs) > 1 {
		return WorkspaceCleanupResult{}, Err("invalid_request")
	}
	nodeID := ""
	if len(nodeIDs) == 1 {
		nodeID = nodeIDs[0]
		if nodeID != "" && !validNodeID(nodeID) {
			return WorkspaceCleanupResult{}, Err("invalid_request")
		}
	}
	root, apiErr := s.remoteReportsRoot()
	if apiErr != nil {
		return WorkspaceCleanupResult{}, apiErr
	}
	target := root
	if nodeID != "" {
		target = filepath.Join(root, nodeID)
	}
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return WorkspaceCleanupResult{Removed: []string{}}, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || (nodeID != "" && !isNonSymlinkDir(root)) {
		return WorkspaceCleanupResult{}, Err("io_error")
	}
	if os.RemoveAll(target) != nil {
		return WorkspaceCleanupResult{}, Err("io_error")
	}
	return WorkspaceCleanupResult{Removed: []string{target}}, nil
}

func canonicalProtectedRoots(u UserSettings, paths *BoundPaths) []string {
	wsEngines := workspaceEnginesRoot(u, paths)
	raw := activeModelRoots(u, paths)
	if wsEngines != "" {
		raw = append(raw, wsEngines)
	}
	raw = append(raw, readOnlyEngineRoots(paths)...)
	raw = append(raw, registeredInstallationProtectedPaths(u, paths, wsEngines)...)
	roots := make([]string, 0, len(raw))
	for _, r := range raw {
		if strings.TrimSpace(r) == "" {
			continue
		}
		resolved := filepath.Clean(r)
		if c, err := canonical(r); err == nil && filepath.IsAbs(c) {
			resolved = c
		}
		if filepath.IsAbs(resolved) {
			appendUniqueSamePath(&roots, resolved)
		}
	}
	return roots
}

func overlapsAnyRoot(canonTarget string, roots []string) bool {
	return slices.ContainsFunc(roots, func(root string) bool {
		return sameFileOrPath(canonTarget, root) || pathWithinDirSameFS(root, canonTarget) || pathWithinDirSameFS(canonTarget, root)
	})
}
