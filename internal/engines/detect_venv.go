package engines

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func venvPythonDirName(venvDir string, cfg map[string]string) string {
	if cfg != nil {
		for _, key := range []string{"version", "version_info"} {
			parts := strings.Split(strings.TrimSpace(cfg[key]), ".")
			if len(parts) >= 2 && isAllDigits(parts[0]) && isAllDigits(parts[1]) {
				return "python" + parts[0] + "." + parts[1]
			}
		}
	}
	names := map[string]bool{}
	for _, lib := range []string{"lib", "lib64"} {
		for _, c := range childDirs(nil, filepath.Join(venvDir, lib), "python", true) {
			names[filepath.Base(c)] = true
		}
	}
	if len(names) == 1 {
		for n := range names {
			return n
		}
	}
	return ""
}

func envSiteDirs(envDir, pythonDirName string) []string {
	var found []string
	winSite := filepath.Join(envDir, "Lib", "site-packages")
	if isDir(winSite) {
		found = append(found, winSite)
	}
	for _, lib := range []string{"lib", "lib64"} {
		for _, child := range childDirs(nil, filepath.Join(envDir, lib), "python", true) {
			if pythonDirName != "" && filepath.Base(child) != pythonDirName {
				continue
			}
			site := filepath.Join(child, "site-packages")
			if isDir(site) {
				found = append(found, site)
			}
		}
	}
	sort.Slice(found, func(i, j int) bool {
		return comparePathParts(found[i], found[j]) < 0
	})
	return found
}

func comparePathParts(a, b string) int {
	pa := strings.Split(filepath.ToSlash(filepath.Clean(a)), "/")
	pb := strings.Split(filepath.ToSlash(filepath.Clean(b)), "/")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(pa) < len(pb):
		return -1
	case len(pa) > len(pb):
		return 1
	default:
		return 0
	}
}

func sitePackagesDirs(venvDir string) []string {
	found := envSiteDirs(venvDir, "")
	seen := make(map[string]bool, len(found))
	for _, p := range found {
		seen[p] = true
	}
	cfg := readPyvenvCfg(filepath.Join(venvDir, "pyvenv.cfg"), true)
	if cfg != nil && strings.EqualFold(cfg["include-system-site-packages"], "true") {
		if homeRaw := cfg["home"]; homeRaw != "" && filepath.IsAbs(homeRaw) {
			pyDirName := venvPythonDirName(venvDir, cfg)
			base := strings.ToLower(filepath.Base(homeRaw))
			roots := []string{homeRaw}
			if base == "bin" || base == "scripts" {
				roots = []string{filepath.Dir(homeRaw), homeRaw}
			}
			for _, baseRoot := range roots {
				for _, extra := range envSiteDirs(baseRoot, pyDirName) {
					if !seen[extra] {
						seen[extra] = true
						found = append(found, extra)
					}
				}
			}
		}
	}
	return found
}

func hasPackageInSite(site, family string) bool {
	switch family {
	case "mlx-lm":
		return isRegularFile(filepath.Join(site, "mlx_lm", "__init__.py")) ||
			isRegularFile(filepath.Join(site, "mlx_lm.py"))
	case "vllm":
		return isRegularFile(filepath.Join(site, "vllm", "entrypoints", "openai", "api_server.py")) ||
			isRegularFile(filepath.Join(site, "vllm", "entrypoints", "openai", "api_server", "__init__.py")) ||
			isRegularFile(filepath.Join(site, "vllm", "__init__.py"))
	case "omlx":
		return isRegularFile(filepath.Join(site, "omlx", "cli.py")) ||
			isRegularFile(filepath.Join(site, "omlx", "__init__.py"))
	default:
		return false
	}
}

func isPythonEnvDir(dir string) bool {
	if isRegularFile(filepath.Join(dir, "pyvenv.cfg")) || isDir(filepath.Join(dir, "conda-meta")) {
		return true
	}
	hasPy := isRegularFile(filepath.Join(dir, "bin", "python")) ||
		isRegularFile(filepath.Join(dir, "Scripts", "python.exe"))
	return hasPy && len(sitePackagesDirs(dir)) > 0
}

func envRootForPython(p string) string {
	parent := filepath.Dir(p)
	if base := filepath.Base(parent); base == "bin" || base == "Scripts" {
		return filepath.Dir(parent)
	}
	return parent
}

func probePythonVenv(
	venvDir, preferred, system string,
	seen map[dedupeKey]bool,
	out *[]map[string]any,
) {
	resolved, ok := safeResolve(venvDir)
	if !ok || !isDir(resolved) {
		return
	}
	pythonExec := pickVenvPython(resolved, preferred, system, true, false)
	if pythonExec == "" {
		return
	}
	sites := sitePackagesDirs(resolved)
	if len(sites) == 0 {
		return
	}
	for _, family := range pythonPackageFamilies {
		hasPkg := false
		for _, site := range sites {
			if hasPackageInSite(site, family) {
				hasPkg = true
				break
			}
		}
		key := dedupeKey{family: family, target: resolved}
		if !hasPkg || seen[key] {
			continue
		}
		seen[key] = true
		*out = append(*out, map[string]any{
			"family":            family,
			"executable":        pythonExec,
			"working_directory": resolved,
			"runtime_roots":     []string{resolved},
			"label":             fmt.Sprintf("%s · %s (%s)", family, filepath.Base(resolved), resolved),
		})
	}
}

func shebangVenvTarget(scriptPath string) (string, string, bool) {
	if !isRegularFile(scriptPath) {
		return "", "", false
	}
	f, err := os.Open(scriptPath)
	if err != nil {
		return "", "", false
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 256)
	line, err := r.ReadSlice('\n')
	if err != nil && !errors.Is(err, bufio.ErrBufferFull) && len(line) == 0 {
		return "", "", false
	}
	if len(line) > 256 {
		line = line[:256]
	}
	if len(line) < 2 || line[0] != '#' || line[1] != '!' {
		return "", "", false
	}
	fields := strings.Fields(strings.ToValidUTF8(string(line[2:]), ""))
	if len(fields) == 0 {
		return "", "", false
	}
	interp := filepath.Clean(fields[0])
	if !filepath.IsAbs(interp) {
		return "", "", false
	}
	for _, cand := range []string{filepath.Dir(filepath.Dir(interp)), filepath.Dir(interp)} {
		if isPythonEnvDir(cand) {
			return cand, interp, true
		}
	}
	return "", "", false
}

func collectExtraTargets(ctx context.Context, extraPaths []string) (llamaPaths, omlxPaths []string, venvTargets []venvTarget) {
	for _, raw := range extraPaths {
		if ctxCancelled(ctx) {
			return nil, nil, nil
		}
		if raw == "" {
			continue
		}
		if isRegularFile(raw) {
			collectExtraFile(raw, &llamaPaths, &omlxPaths, &venvTargets)
		} else if isDir(raw) {
			if dirResolved, ok := safeResolve(raw); ok {
				collectExtraDir(ctx, dirResolved, &llamaPaths, &omlxPaths, &venvTargets)
			}
		}
	}
	return llamaPaths, omlxPaths, venvTargets
}

var extraStandaloneNames = map[string]string{
	"llama-server":     "llama-cpp",
	"llama-server.exe": "llama-cpp",
	"omlx":             "omlx",
	"omlx-cli":         "omlx",
}

func collectExtraFile(raw string, llamaPaths, omlxPaths *[]string, venvTargets *[]venvTarget) {
	parentRaw, baseName := splitParentBaseRaw(raw)
	if baseName == "" || baseName == "." || baseName == ".." {
		return
	}
	name := strings.ToLower(baseName)
	parentResolved, hasParent := safeResolve(parentRaw)
	targetPath := raw
	if hasParent {
		targetPath = filepath.Join(parentResolved, baseName)
	}
	switch extraStandaloneNames[name] {
	case "llama-cpp":
		*llamaPaths = append(*llamaPaths, targetPath)
		return
	case "omlx":
		*omlxPaths = append(*omlxPaths, targetPath)
		return
	}
	if hasParent {
		collectExtraFileVenv(name, targetPath, parentResolved, venvTargets)
	}
}

func collectExtraFileVenv(name, targetPath, parentResolved string, venvTargets *[]venvTarget) {
	switch {
	case isPythonBinaryName(name):
		*venvTargets = append(*venvTargets, venvTarget{dir: envRootForPython(targetPath), preferred: targetPath})
	case isPythonEnvDir(filepath.Dir(parentResolved)):
		*venvTargets = append(*venvTargets, venvTarget{dir: filepath.Dir(parentResolved)})
	case isPythonEnvDir(parentResolved):
		*venvTargets = append(*venvTargets, venvTarget{dir: parentResolved})
	}
}

func collectExtraDir(ctx context.Context, p string, llamaPaths, omlxPaths *[]string, venvTargets *[]venvTarget) {
	if ctxCancelled(ctx) {
		return
	}
	if isPythonEnvDir(p) {
		*venvTargets = append(*venvTargets, venvTarget{dir: p})
		return
	}
	if !collectExtraDirStandalone(ctx, p, llamaPaths, omlxPaths) {
		return
	}
	if appCLI := filepath.Join(p, "Contents", "MacOS", "omlx-cli"); isRegularFile(appCLI) {
		*omlxPaths = append(*omlxPaths, appCLI)
	}
	if !collectExtraDirPythons(ctx, p, venvTargets) {
		return
	}
	for _, child := range childDirs(ctx, p, "", true) {
		if ctxCancelled(ctx) {
			return
		}
		if isPythonEnvDir(child) {
			*venvTargets = append(*venvTargets, venvTarget{dir: child})
		}
	}
}

func collectExtraDirStandalone(ctx context.Context, p string, llamaPaths, omlxPaths *[]string) bool {
	for _, item := range []struct {
		rel  string
		dest *[]string
	}{
		{"llama-server", llamaPaths},
		{"llama-server.exe", llamaPaths},
		{"omlx", omlxPaths},
		{"omlx-cli", omlxPaths},
	} {
		if ctxCancelled(ctx) {
			return false
		}
		for _, cand := range []string{filepath.Join(p, item.rel), filepath.Join(p, "bin", item.rel)} {
			if isRegularFile(cand) {
				*item.dest = append(*item.dest, cand)
			}
		}
	}
	return !ctxCancelled(ctx)
}

func collectExtraDirPythons(ctx context.Context, p string, venvTargets *[]venvTarget) bool {
	for _, pyCand := range []string{
		filepath.Join(p, "python"),
		filepath.Join(p, "bin", "python"),
		filepath.Join(p, "Scripts", "python.exe"),
		filepath.Join(p, "python.exe"),
	} {
		if ctxCancelled(ctx) {
			return false
		}
		if !isRegularFile(pyCand) {
			continue
		}
		if envRoot := envRootForPython(pyCand); isPythonEnvDir(envRoot) {
			*venvTargets = append(*venvTargets, venvTarget{dir: envRoot, preferred: pyCand})
		}
	}
	return true
}

func omlxScriptVenv(p, resolved string) (venvTarget, bool) {
	for _, cand := range []string{p, resolved} {
		grandParent := filepath.Dir(filepath.Dir(cand))
		if isRegularFile(filepath.Join(grandParent, "pyvenv.cfg")) {
			return venvTarget{dir: grandParent}, true
		}
	}
	if dir, interp, ok := shebangVenvTarget(p); ok {
		return venvTarget{dir: dir, preferred: interp}, true
	}
	if dir, interp, ok := shebangVenvTarget(resolved); ok {
		return venvTarget{dir: dir, preferred: interp}, true
	}
	return venvTarget{}, false
}

func collectWhichVenvTargets(ctx context.Context, env detectEnv) []venvTarget {
	var targets []venvTarget
	for _, toolCmd := range []string{"mlx_lm.server", "vllm", "omlx"} {
		if ctxCancelled(ctx) {
			return nil
		}
		cmdPath := env.lookPath(toolCmd)
		if cmdPath == "" {
			continue
		}
		grandParent := filepath.Dir(filepath.Dir(cmdPath))
		if isRegularFile(filepath.Join(grandParent, "pyvenv.cfg")) {
			targets = append(targets, venvTarget{dir: grandParent})
		} else if dir, interp, ok := shebangVenvTarget(cmdPath); ok {
			targets = append(targets, venvTarget{dir: dir, preferred: interp})
		}
	}
	return targets
}
