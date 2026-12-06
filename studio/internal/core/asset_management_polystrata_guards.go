package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const maxStrataConfigBytes = 16 << 20

type polystrataCfgContext struct {
	cfg     string
	workDir string
	dataDir string
}

func seenCfgInContext(list []polystrataCfgContext, cfg, workDir, dataDir string) bool {
	nw := filepath.Clean(strings.TrimSpace(workDir))
	nd := filepath.Clean(strings.TrimSpace(dataDir))
	return slices.ContainsFunc(list, func(item polystrataCfgContext) bool {
		return item.workDir == nw && item.dataDir == nd && sameDirectoryEntry(item.cfg, cfg)
	})
}

func rawPathTraversesDir(rawRef string, bases []string, targetDir string) bool {
	trimmed := strings.TrimSpace(rawRef)
	if trimmed == "" || !slices.Contains(strings.Split(filepath.ToSlash(trimmed), "/"), "..") {
		return false
	}
	var candidates []string
	if filepath.IsAbs(trimmed) {
		candidates = []string{trimmed}
	} else {
		for _, base := range bases {
			if strings.TrimSpace(base) != "" {
				candidates = append(candidates, strings.TrimRight(base, "/\\")+"/"+trimmed)
			}
		}
	}
	for _, cand := range candidates {
		slash := filepath.ToSlash(cand)
		hasLeadingSlash := strings.HasPrefix(slash, "/")
		var stack []string
		for _, seg := range strings.Split(slash, "/") {
			if seg == "" || seg == "." {
				continue
			}
			if seg == ".." {
				cur := strings.Join(stack, "/")
				if hasLeadingSlash {
					cur = "/" + cur
				}
				if cur != "" {
					curNative := filepath.FromSlash(cur)
					if pathWithinDirSameFS(targetDir, curNative) || pathWithinDirSameFS(targetDir, cleanOrCanonical(curNative)) {
						return true
					}
				}
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
				continue
			}
			stack = append(stack, seg)
		}
	}
	return false
}

func survivingPolystrataConfigDependsOnInstallDir(cfgPath, declWorkDir, declDataDir, installDir string) bool {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return false
	}
	var cfg struct {
		Args []string `json:"args"`
		Cwd  string   `json:"cwd"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return false
	}
	var rawMap map[string]any
	_ = json.Unmarshal(raw, &rawMap)

	cfgDir := filepath.Dir(cfgPath)
	origBases := polystrataConfigBases(cfg.Cwd, declWorkDir, cfgDir, declDataDir)
	refs := extractPolystrataAssetRefs(cfg.Args, rawMap)
	cwdBase := strings.TrimSpace(declWorkDir)
	if cwdBase == "" {
		cwdBase = cfgDir
	}
	if rawPathTraversesDir(cfg.Cwd, []string{cwdBase}, installDir) {
		return true
	}
	for _, ref := range refs {
		if rawPathTraversesDir(ref, winningRefBase(ref, origBases), installDir) {
			return true
		}
	}
	files, dirs := resolvePolystrataConfigRefsWithBases(cfg.Args, rawMap, cfgDir, origBases)
	if slices.ContainsFunc(files, func(f assetFileSize) bool { return pathWithinDirSameFS(installDir, f.path) }) ||
		slices.ContainsFunc(dirs, func(d string) bool { return touchesSameOrWithin(installDir, d) }) {
		return true
	}

	pointsInsideInstall := func(rawDir string) bool {
		trimmed := strings.TrimSpace(rawDir)
		if trimmed == "" {
			return false
		}
		return touchesSameOrWithin(installDir, trimmed) || touchesSameOrWithin(installDir, cleanOrCanonical(trimmed))
	}
	postWorkDir, postDataDir := declWorkDir, declDataDir
	if pointsInsideInstall(postWorkDir) {
		postWorkDir = ""
	}
	if pointsInsideInstall(postDataDir) {
		postDataDir = ""
	}
	var postBases []string
	for _, b := range polystrataConfigBases(cfg.Cwd, postWorkDir, cfgDir, postDataDir) {
		if !pointsInsideInstall(b) {
			postBases = append(postBases, b)
		}
	}

	if origValidFiles, origValidDirs, origOK := validatePolystrataAssets(refs, cfgDir, origBases); origOK {
		postFiles, postDirs, postOK := validatePolystrataAssets(refs, cfgDir, postBases)
		if !postOK || !sameAssetFileSets(origValidFiles, postFiles) || !samePathSets(origValidDirs, postDirs) {
			return true
		}
	}
	postLenFiles, postLenDirs := resolvePolystrataConfigRefsWithBases(cfg.Args, rawMap, cfgDir, postBases)
	return !sameAssetFileSets(files, postLenFiles) || !samePathSets(dirs, postLenDirs)
}

func winningRefBase(ref string, bases []string) []string {
	if filepath.IsAbs(strings.TrimSpace(ref)) {
		return nil
	}
	for _, b := range bases {
		if _, _, ok := resolvePolystrataAssetRef(ref, []string{b}); ok {
			return []string{b}
		}
	}
	for _, b := range bases {
		if len(collectBrokenSplitGGUFShards(ref, []string{b})) > 0 {
			return []string{b}
		}
	}
	return bases
}

func allKnownEngineInstallations(u UserSettings, wsEnginesRoot string) []string {
	out := make([]string, 0, len(u.EngineInstallations)+4)
	for _, rawInst := range u.EngineInstallations {
		if strings.TrimSpace(rawInst) != "" && !containsSameDirEntry(out, rawInst) {
			out = append(out, rawInst)
		}
	}
	for _, disc := range discoverManagedEngineInstallations(wsEnginesRoot) {
		if !containsSameDirEntry(out, disc) {
			out = append(out, disc)
		}
	}
	return out
}

func polystrataInstallHasExternalDependents(u UserSettings, paths *BoundPaths, wsEnginesRoot, canonInstPath, installDir string, engines []registryEntry) bool {
	if otherEngineSharesInstallDir(installDir, canonInstPath, engines) {
		return true
	}
	knownInstalls := allKnownEngineInstallations(u, wsEnginesRoot)
	for _, rawInst := range knownInstalls {
		canonOther, err := canonical(rawInst)
		if err != nil || sameDirectoryEntry(canonOther, canonInstPath) {
			continue
		}
		if pathWithinDirSameFS(installDir, canonOther) {
			return true
		}
		decl, ok := readInstallationDecl(canonOther)
		if !ok {
			continue
		}
		for _, rawRef := range decl.referencedPaths() {
			if resolved := cleanOrCanonical(rawRef); resolved != "" && pathWithinDirSameFS(installDir, resolved) {
				return true
			}
		}
	}

	managedDataDirs := defaultManagedPolystrataDataDirs(u, paths, wsEnginesRoot)
	hasDependent := false
	walkPolystrataConfigFiles(
		knownInstalls,
		managedDataDirs,
		func(p string) bool { return pathWithinDirSameFS(installDir, p) },
		func() bool { hasDependent = true; return false },
		func(_, resolved, workDir, dataDir string) bool {
			if survivingPolystrataConfigDependsOnInstallDir(resolved, workDir, dataDir, installDir) {
				hasDependent = true
				return false
			}
			return true
		},
	)
	if hasDependent {
		return true
	}

	beforeModels, _ := scanPolystrataModelConfigs(knownInstalls, managedDataDirs)
	afterInstalls := make([]string, 0, len(knownInstalls))
	for _, rawInst := range knownInstalls {
		if c, err := canonical(rawInst); err == nil && (sameDirectoryEntry(c, canonInstPath) || pathWithinDirSameFS(installDir, c)) {
			continue
		}
		afterInstalls = append(afterInstalls, rawInst)
	}
	afterModels, _ := scanPolystrataModelConfigs(afterInstalls, managedDataDirs)
	for _, mb := range beforeModels {
		if pathWithinDirSameFS(installDir, mb.path) {
			continue
		}
		for _, ma := range afterModels {
			if sameDirectoryEntry(ma.path, mb.path) {
				if mb.model.Available != ma.model.Available || !sameAssetFileSets(mb.assetFiles, ma.assetFiles) {
					return true
				}
				break
			}
		}
	}
	return false
}
