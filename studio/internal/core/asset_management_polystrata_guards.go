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
	for _, item := range list {
		if item.workDir == nw && item.dataDir == nd && sameDirectoryEntry(item.cfg, cfg) {
			return true
		}
	}
	return false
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
					if pathWithinDirSameFS(targetDir, curNative) {
						return true
					}
					if c, cerr := canonical(curNative); cerr == nil && pathWithinDirSameFS(targetDir, c) {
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
		winBase := winningRefBase(ref, origBases)
		if rawPathTraversesDir(ref, winBase, installDir) {
			return true
		}
	}
	files, dirs := resolvePolystrataConfigRefsWithBases(cfg.Args, rawMap, cfgDir, origBases)
	for _, f := range files {
		if pathWithinDirSameFS(installDir, f.path) {
			return true
		}
	}
	for _, d := range dirs {
		if sameFileOrPath(d, installDir) || pathWithinDirSameFS(installDir, d) {
			return true
		}
	}

	pointsInsideInstall := func(rawDir string) bool {
		trimmed := strings.TrimSpace(rawDir)
		if trimmed == "" {
			return false
		}
		if sameFileOrPath(trimmed, installDir) || pathWithinDirSameFS(installDir, trimmed) {
			return true
		}
		canonDir, cerr := canonical(trimmed)
		return cerr == nil && (sameFileOrPath(canonDir, installDir) || pathWithinDirSameFS(installDir, canonDir))
	}
	postWorkDir := declWorkDir
	if pointsInsideInstall(postWorkDir) {
		postWorkDir = ""
	}
	postDataDir := declDataDir
	if pointsInsideInstall(postDataDir) {
		postDataDir = ""
	}
	rawPostBases := polystrataConfigBases(cfg.Cwd, postWorkDir, cfgDir, postDataDir)
	postBases := make([]string, 0, len(rawPostBases))
	for _, b := range rawPostBases {
		if !pointsInsideInstall(b) {
			postBases = append(postBases, b)
		}
	}

	origValidFiles, origValidDirs, origOK := validatePolystrataAssets(refs, cfgDir, origBases)
	if origOK {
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
		rawBytes, err := installationBytes(canonOther)
		if err != nil {
			continue
		}
		var decl struct {
			Executable       string   `json:"executable"`
			WorkingDirectory string   `json:"working_directory"`
			ModelsRoot       string   `json:"models_root"`
			DataDir          string   `json:"data_dir"`
			RuntimeRoots     []string `json:"runtime_roots"`
		}
		if json.Unmarshal(rawBytes, &decl) != nil {
			continue
		}
		refs := append([]string{decl.Executable, decl.WorkingDirectory, decl.ModelsRoot, decl.DataDir}, decl.RuntimeRoots...)
		for _, rawRef := range refs {
			trimmed := strings.TrimSpace(rawRef)
			if trimmed == "" {
				continue
			}
			resolved := filepath.Clean(trimmed)
			if c, cerr := canonical(trimmed); cerr == nil {
				resolved = c
			}
			if pathWithinDirSameFS(installDir, resolved) {
				return true
			}
		}
	}

	var seenContexts []polystrataCfgContext
	checkSurvivingDir := func(dir, declWorkDir, declDataDir string) bool {
		dirEntries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		for _, item := range dirEntries {
			name := item.Name()
			if item.IsDir() || !strings.HasPrefix(name, "strata-") || !strings.HasSuffix(name, ".json") {
				continue
			}
			full := filepath.Join(dir, name)
			if pathWithinDirSameFS(installDir, full) {
				continue
			}
			linfo, lerr := os.Lstat(full)
			info, err := os.Stat(full)
			if err != nil {
				if lerr == nil && linfo.Mode()&os.ModeSymlink == 0 && linfo.Mode().IsRegular() {
					return true
				}
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if info.Size() > maxStrataConfigBytes {
				return true
			}
			resolved, err := canonical(full)
			if err != nil {
				return true
			}
			if pathWithinDirSameFS(installDir, resolved) {
				continue
			}
			if seenCfgInContext(seenContexts, resolved, declWorkDir, declDataDir) {
				continue
			}
			seenContexts = append(seenContexts, polystrataCfgContext{
				cfg:     resolved,
				workDir: filepath.Clean(strings.TrimSpace(declWorkDir)),
				dataDir: filepath.Clean(strings.TrimSpace(declDataDir)),
			})
			if survivingPolystrataConfigDependsOnInstallDir(resolved, declWorkDir, declDataDir, installDir) {
				return true
			}
		}
		return false
	}

	for _, rawInst := range knownInstalls {
		rawBytes, err := installationBytes(rawInst)
		if err != nil {
			continue
		}
		var decl struct {
			Family           string `json:"family"`
			WorkingDirectory string `json:"working_directory"`
			DataDir          string `json:"data_dir"`
		}
		if json.Unmarshal(rawBytes, &decl) != nil || decl.Family != "polystrata" {
			continue
		}
		for _, dir := range polystrataConfigSearchDirs(decl.WorkingDirectory, decl.DataDir) {
			if checkSurvivingDir(dir, decl.WorkingDirectory, decl.DataDir) {
				return true
			}
		}
	}
	managedDataDirs := defaultManagedPolystrataDataDirs(u, paths, wsEnginesRoot)
	for _, dd := range managedDataDirs {
		for _, dir := range polystrataConfigSearchDirs("", dd) {
			if checkSurvivingDir(dir, "", dd) {
				return true
			}
		}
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
