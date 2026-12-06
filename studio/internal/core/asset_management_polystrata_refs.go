package core

import (
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type installationDecl struct {
	Family           string   `json:"family"`
	Version          string   `json:"version"`
	Executable       string   `json:"executable"`
	WorkingDirectory string   `json:"working_directory"`
	ModelsRoot       string   `json:"models_root"`
	DataDir          string   `json:"data_dir"`
	RuntimeRoots     []string `json:"runtime_roots"`
}

func readInstallationDecl(path string) (installationDecl, bool) {
	raw, err := installationBytes(path)
	if err != nil {
		return installationDecl{}, false
	}
	var decl installationDecl
	if json.Unmarshal(raw, &decl) != nil {
		return installationDecl{}, false
	}
	return decl, true
}

func (d installationDecl) referencedPaths() []string {
	return append([]string{d.Executable, d.WorkingDirectory, d.ModelsRoot, d.DataDir}, d.RuntimeRoots...)
}

func readPolystrataInstallDirs(canonInstPath string) (workDir, dataDir string) {
	decl, ok := readInstallationDecl(canonInstPath)
	if !ok {
		return "", ""
	}
	return strings.TrimSpace(decl.WorkingDirectory), strings.TrimSpace(decl.DataDir)
}

func registeredInstallationProtectedPaths(u UserSettings, paths *BoundPaths, wsEnginesRoot string) []string {
	out := protectedPolystrataDataDirs(u, paths, wsEnginesRoot)
	addPath := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.ContainsRune(trimmed, 0) {
			return
		}
		resolved := cleanOrCanonical(trimmed)
		if !containsSameDirEntry(out, resolved) {
			out = append(out, resolved)
		}
	}
	for _, rawInst := range u.EngineInstallations {
		addPath(rawInst)
		if decl, ok := readInstallationDecl(rawInst); ok {
			for _, p := range decl.referencedPaths() {
				addPath(p)
			}
		}
	}
	return out
}

func walkPolystrataSearchDirs(installs, extraDataDirs []string, strataFamily bool, fn func(dir, workDir, dataDir string) bool) {
	for _, rawInst := range installs {
		decl, ok := readInstallationDecl(rawInst)
		if !ok {
			continue
		}
		if strataFamily {
			if !inferyard.IsStrataServerFamily(decl.Family) {
				continue
			}
		} else if decl.Family != "polystrata" {
			continue
		}
		for _, dir := range polystrataConfigSearchDirs(decl.WorkingDirectory, decl.DataDir) {
			if !fn(dir, decl.WorkingDirectory, decl.DataDir) {
				return
			}
		}
	}
	for _, dd := range extraDataDirs {
		for _, dir := range polystrataConfigSearchDirs("", dd) {
			if !fn(dir, "", dd) {
				return
			}
		}
	}
}

func walkPolystrataConfigFiles(
	installs, extraDataDirs []string,
	skip func(path string) bool,
	onUnreadable func() bool,
	onConfig func(full, resolved, workDir, dataDir string) bool,
) {
	var seen []polystrataCfgContext
	walkPolystrataSearchDirs(installs, extraDataDirs, false, func(dir, workDir, dataDir string) bool {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return true
		}
		for _, item := range entries {
			name := item.Name()
			if item.IsDir() || !strings.HasPrefix(name, "strata-") || !strings.HasSuffix(name, ".json") {
				continue
			}
			full := filepath.Join(dir, name)
			if skip != nil && skip(full) {
				continue
			}
			linfo, lerr := os.Lstat(full)
			info, err := os.Stat(full)
			if err != nil {
				if lerr == nil && linfo.Mode().IsRegular() && !onUnreadable() {
					return false
				}
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if info.Size() > maxStrataConfigBytes {
				if !onUnreadable() {
					return false
				}
				continue
			}
			resolved, err := canonical(full)
			if err != nil {
				if !onUnreadable() {
					return false
				}
				continue
			}
			if skip != nil && skip(resolved) {
				continue
			}
			if seenCfgInContext(seen, resolved, workDir, dataDir) {
				continue
			}
			seen = append(seen, polystrataCfgContext{
				cfg:     resolved,
				workDir: filepath.Clean(strings.TrimSpace(workDir)),
				dataDir: filepath.Clean(strings.TrimSpace(dataDir)),
			})
			if !onConfig(full, resolved, workDir, dataDir) {
				return false
			}
		}
		return true
	})
}

func parseAndResolvePolystrataRefs(cfgPath, declWorkDir, declDataDir string, includeNonRelCwd bool) ([]assetFileSize, []string, bool) {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil, nil, false
	}
	var cfg struct {
		Args []string `json:"args"`
		Cwd  string   `json:"cwd"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return nil, nil, true
	}
	var rawMap map[string]any
	_ = json.Unmarshal(raw, &rawMap)

	cfgDir := filepath.Dir(cfgPath)
	files, dirs := resolvePolystrataConfigRefsWithBases(cfg.Args, rawMap, cfgDir, polystrataConfigBases(cfg.Cwd, declWorkDir, cfgDir, declDataDir))
	if includeNonRelCwd {
		if trimmedCwd := strings.TrimSpace(cfg.Cwd); trimmedCwd != "" && !filepath.IsAbs(trimmedCwd) {
			cliFiles, cliDirs := resolvePolystrataConfigRefsWithBases(cfg.Args, rawMap, cfgDir, polystrataConfigBases("", declWorkDir, cfgDir, declDataDir))
			for _, f := range cliFiles {
				appendUniqueAssetFile(&files, f)
			}
			for _, d := range cliDirs {
				appendUniqueSamePath(&dirs, d)
			}
		}
	}
	return files, dirs, true
}

func resolvePolystrataConfigRefsProtected(cfgPath, declWorkDir, declDataDir string) ([]assetFileSize, []string, bool) {
	return parseAndResolvePolystrataRefs(cfgPath, declWorkDir, declDataDir, true)
}

func resolvePolystrataConfigRefsLenient(cfgPath, declWorkDir, declDataDir string) ([]assetFileSize, []string) {
	files, dirs, _ := parseAndResolvePolystrataRefs(cfgPath, declWorkDir, declDataDir, false)
	return files, dirs
}

func resolvePolystrataConfigRefsWithBases(args []string, rawMap map[string]any, cfgDir string, bases []string) ([]assetFileSize, []string) {
	refs := extractPolystrataAssetRefs(args, rawMap)

	var files []assetFileSize
	var dirs []string
	if len(refs) == 0 {
		if hasPackFallbackMarker(cfgDir) {
			if canonDir, cerr := canonical(cfgDir); cerr == nil {
				dirs = append(dirs, canonDir)
			}
		}
	} else {
		for _, ref := range refs {
			canonPath, isDir, ok := resolvePolystrataAssetRef(ref, bases)
			if !ok {
				for _, f := range collectBrokenSplitGGUFShards(ref, bases) {
					appendUniqueAssetFile(&files, f)
				}
				continue
			}
			if isDir {
				appendUniqueSamePath(&dirs, expandPolystrataAssetDir(canonPath))
				continue
			}
			for _, f := range expandSplitGGUFShardsLenient(canonPath) {
				appendUniqueAssetFile(&files, f)
			}
		}
	}
	slices.SortFunc(files, func(a, b assetFileSize) int { return strings.Compare(a.path, b.path) })
	slices.Sort(dirs)
	return files, dirs
}
