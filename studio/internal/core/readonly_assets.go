package core

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func readOnlyModelRoots(paths *BoundPaths) []string {
	if paths == nil || len(paths.ReadOnlyModels) == 0 {
		return nil
	}
	return paths.ReadOnlyModels
}

func readOnlyEngineRoots(paths *BoundPaths) []string {
	if paths == nil || len(paths.ReadOnlyEngines) == 0 {
		return nil
	}
	return paths.ReadOnlyEngines
}

func allEngineScanRoots(paths *BoundPaths) []string {
	if paths == nil {
		return nil
	}
	roots := make([]string, 0, 1+len(paths.ReadOnlyEngines))
	if strings.TrimSpace(paths.Engines) != "" {
		roots = append(roots, filepath.Clean(paths.Engines))
	}
	for _, ro := range paths.ReadOnlyEngines {
		clean := filepath.Clean(strings.TrimSpace(ro))
		if clean == "" || slices.ContainsFunc(roots, func(existing string) bool { return sameFileOrPath(existing, clean) }) {
			continue
		}
		roots = append(roots, clean)
	}
	return roots
}

func deletableModelRoots(u UserSettings, paths *BoundPaths) []string {
	roots, seen := []string{}, map[string]bool{}
	roRoots := readOnlyModelRoots(paths)
	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.ContainsRune(trimmed, 0) {
			return
		}
		clean := filepath.Clean(trimmed)
		if isRootOverlappingAny(clean, roRoots) {
			return
		}
		if key := cleanOrCanonical(clean); !seen[key] {
			seen[key] = true
			roots = append(roots, clean)
		}
	}
	if m := derivedModelsRoot(u, paths); m != nil {
		add(*m)
	}
	for _, extra := range u.ExtraModelsRoots {
		add(extra)
	}
	return roots
}

func isRootOverlappingAny(candidate string, roots []string) bool {
	if len(roots) == 0 {
		return false
	}
	canonCand := cleanOrCanonical(candidate)
	return slices.ContainsFunc(roots, func(root string) bool {
		canonRoot := cleanOrCanonical(root)
		return canonRoot != "" && (sameFileOrPath(canonCand, canonRoot) || withinCanonicalDir(canonRoot, canonCand))
	})
}

func isPathInReadOnlyRoots(rawPath, canonPath string, roots []string) bool {
	if len(roots) == 0 {
		return false
	}
	if canonPath != "" {
		if _, ok := strictlyInsideAnyRoot(canonPath, roots); ok {
			return true
		}
	}
	if raw := strings.TrimSpace(rawPath); raw != "" {
		if c, err := canonical(raw); err == nil {
			if _, ok := strictlyInsideAnyRoot(c, roots); ok {
				return true
			}
		}
	}
	return false
}

func isReadOnlyModelPath(rawPath, canonPath string, paths *BoundPaths) bool {
	return isPathInReadOnlyRoots(rawPath, canonPath, readOnlyModelRoots(paths))
}

func isReadOnlyEnginePath(rawPath, canonPath string, paths *BoundPaths) bool {
	return isPathInReadOnlyRoots(rawPath, canonPath, readOnlyEngineRoots(paths))
}

func polystrataScanDataDirs(u UserSettings, paths *BoundPaths, wsEnginesRoot string) []string {
	out := defaultManagedPolystrataDataDirs(u, paths, wsEnginesRoot)
	tryAdd := func(base, sub string) {
		if strings.TrimSpace(base) == "" {
			return
		}
		cand := filepath.Join(base, sub)
		if canon, ok := canonicalNonSymlinkDir(cand); ok {
			if st, err := os.Stat(canon); err == nil && st.IsDir() {
				appendUniqueSamePath(&out, canon)
			}
		}
	}
	for _, root := range readOnlyModelRoots(paths) {
		tryAdd(root, "polystrata")
		tryAdd(root, "PolyStrata")
	}
	for _, root := range readOnlyEngineRoots(paths) {
		tryAdd(root, "PolyStrata-data")
		tryAdd(root, "polystrata-data")
	}
	return out
}
