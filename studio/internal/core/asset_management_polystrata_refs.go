package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func readPolystrataInstallDirs(canonInstPath string) (workDir, dataDir string) {
	rawBytes, err := installationBytes(canonInstPath)
	if err != nil {
		return "", ""
	}
	var decl struct {
		WorkingDirectory string `json:"working_directory"`
		DataDir          string `json:"data_dir"`
	}
	if json.Unmarshal(rawBytes, &decl) != nil {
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
		resolved := filepath.Clean(trimmed)
		if c, err := canonical(trimmed); err == nil {
			resolved = c
		}
		if !slices.ContainsFunc(out, func(prev string) bool { return sameDirectoryEntry(prev, resolved) }) {
			out = append(out, resolved)
		}
	}
	for _, rawInst := range u.EngineInstallations {
		addPath(rawInst)
		rawBytes, err := installationBytes(rawInst)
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
		for _, p := range append([]string{decl.Executable, decl.WorkingDirectory, decl.ModelsRoot, decl.DataDir}, decl.RuntimeRoots...) {
			addPath(p)
		}
	}
	return out
}

func writeFileAtomic(dir, destPath string, payload []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(dir, ".inferyard-atomic-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(payload); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := renameRetryWindows(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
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
				if !slices.ContainsFunc(dirs, func(prev string) bool { return sameFileOrPath(prev, d) }) {
					dirs = append(dirs, d)
				}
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
				canonPath = expandPolystrataAssetDir(canonPath)
				if !slices.ContainsFunc(dirs, func(prev string) bool { return sameFileOrPath(prev, canonPath) }) {
					dirs = append(dirs, canonPath)
				}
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
