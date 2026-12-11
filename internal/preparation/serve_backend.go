package preparation

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

func listMatchingDirNames(dir, pattern string, caseInsensitive bool) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	pat := pattern
	if caseInsensitive {
		pat = strings.ToLower(pattern)
	}
	var out []string
	for _, entry := range entries {
		name := entry.Name()
		candidate := name
		if caseInsensitive {
			candidate = strings.ToLower(name)
		}
		if ok, mErr := filepath.Match(pat, candidate); mErr == nil && ok {
			out = append(out, name)
		}
	}
	return out
}

// LlamaCppBundledBackends inspects shared ggml backend libraries colocated with a llama-server binary.
// It returns nil when no ggml backend libraries are present (e.g. statically linked or test binaries).
func LlamaCppBundledBackends(exePath, system string) map[string]bool {
	return llamaCppBundledBackends(exePath, system)
}

func llamaCppBundledBackends(exePath, system string) map[string]bool {
	if exePath == "" {
		return nil
	}
	parent, _ := splitRawParentBase(exePath)
	if system == "Darwin" {
		matches := listMatchingDirNames(parent, "libggml*.dylib", false)
		if len(matches) == 0 {
			return nil
		}
		out := map[string]bool{}
		for _, m := range matches {
			if strings.ToLower(m) == "libggml-metal.dylib" {
				out["metal"] = true
			}
		}
		return out
	}
	var libs []string
	if system == "Windows" {
		for _, m := range listMatchingDirNames(parent, "*ggml*.dll", true) {
			libs = append(libs, strings.ToLower(m))
		}
	} else {
		dirs := []string{parent}
		grandParent, parentName := splitRawParentBase(parent)
		if parentName == "bin" {
			dirs = append(dirs, evidence.JoinRaw(grandParent, "lib"))
		}
		for _, d := range dirs {
			if !isDir(d) {
				continue
			}
			for _, m := range listMatchingDirNames(d, "libggml*.so*", false) {
				libs = append(libs, strings.ToLower(m))
			}
		}
	}
	if len(libs) == 0 {
		return nil
	}
	out := map[string]bool{}
	for _, name := range libs {
		if strings.Contains(name, "cuda") {
			out["cuda"] = true
		}
		if strings.Contains(name, "hip") || strings.Contains(name, "rocm") {
			out["hip"] = true
		}
	}
	return out
}

func defaultLlamaCppBackend(ctx context.Context, exePath, system string, opts ServePrepareOptions) string {
	bundled := llamaCppBundledBackends(exePath, system)
	if system == "Darwin" {
		if (bundled != nil && !bundled["metal"]) || (exePath != "" && darwinConfirmedNoMetal(ctx, system, opts.DarwinNoMetal)) {
			return "cpu"
		}
		return "metal"
	}
	if ctx == nil {
		ctx = context.Background()
	}
	nvProbe := opts.NVIDIAProbe
	if nvProbe == nil {
		nvProbe = platforms.NVIDIASnapshot
	}
	if (bundled == nil || bundled["cuda"]) && strVal(nvProbe(ctx)["status"]) == "observed" {
		return "cuda"
	}
	amdProbe := opts.AMDProbe
	if amdProbe == nil {
		amdProbe = amdSnapshotHost
	}
	if (bundled == nil || bundled["hip"]) && strVal(amdProbe(ctx, system)["status"]) == "observed" {
		return "hip"
	}
	return "cpu"
}

func readPyvenvCfg(cfgPath string) map[string]string {
	if !isRegularFile(cfgPath) {
		return nil
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil || !utf8.Valid(raw) {
		return nil
	}
	text := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n")
	values := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		nk := strings.ToLower(strings.TrimSpace(key))
		if _, dup := values[nk]; dup {
			return nil
		}
		values[nk] = strings.TrimSpace(val)
	}
	return values
}

func allDigits(s string) bool {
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

func envSiteDirs(envDir, pyDirName string) []string {
	var found []string
	winSite := filepath.Join(envDir, "Lib", "site-packages")
	if isDir(winSite) {
		found = append(found, winSite)
	}
	for _, lib := range []string{"lib", "lib64"} {
		libPath := filepath.Join(envDir, lib)
		entries, err := os.ReadDir(libPath)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			name := ent.Name()
			if !strings.HasPrefix(strings.ToLower(name), "python") {
				continue
			}
			if pyDirName != "" && name != pyDirName {
				continue
			}
			site := filepath.Join(libPath, name, "site-packages")
			if isDir(site) {
				found = append(found, site)
			}
		}
	}
	sort.Strings(found)
	return found
}

func venvSitePackagesDirs(executable string) []string {
	parent, _ := splitRawParentBase(executable)
	grandParent, parentName := splitRawParentBase(parent)
	venvDir := parent
	if parentName == "bin" || parentName == "Scripts" {
		venvDir = grandParent
	}
	found := envSiteDirs(venvDir, "")
	seen := make(map[string]bool, len(found))
	for _, s := range found {
		seen[s] = true
	}
	cfg := readPyvenvCfg(filepath.Join(venvDir, "pyvenv.cfg"))
	if cfg != nil && strings.EqualFold(cfg["include-system-site-packages"], "true") {
		if homeRaw := cfg["home"]; homeRaw != "" && filepath.IsAbs(homeRaw) {
			pyDirName := venvPyDirName(venvDir, cfg)
			hParent, hBase := splitRawParentBase(homeRaw)
			roots := []string{homeRaw}
			if low := strings.ToLower(hBase); low == "bin" || low == "scripts" {
				roots = []string{hParent, homeRaw}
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

func venvPyDirName(venvDir string, cfg map[string]string) string {
	for _, key := range []string{"version", "version_info"} {
		parts := strings.Split(strings.TrimSpace(cfg[key]), ".")
		if len(parts) >= 2 && allDigits(parts[0]) && allDigits(parts[1]) {
			return "python" + parts[0] + "." + parts[1]
		}
	}
	names := map[string]bool{}
	for _, lib := range []string{"lib", "lib64"} {
		if entries, err := os.ReadDir(filepath.Join(venvDir, lib)); err == nil {
			for _, ent := range entries {
				if strings.HasPrefix(strings.ToLower(ent.Name()), "python") && isDir(filepath.Join(venvDir, lib, ent.Name())) {
					names[ent.Name()] = true
				}
			}
		}
	}
	if len(names) == 1 {
		for n := range names {
			return n
		}
	}
	return ""
}

// vllmVenvSupportsMetal returns "metal", "cpu", or "" (unknown), matching detect.py:vllm_venv_supports_metal.
func vllmVenvSupportsMetal(executable string) string {
	sites := venvSitePackagesDirs(executable)
	if len(sites) == 0 {
		return ""
	}
	for _, site := range sites {
		if isDir(filepath.Join(site, "vllm_metal")) {
			return "metal"
		}
		if entries, err := os.ReadDir(site); err == nil {
			for _, ent := range entries {
				name := ent.Name()
				if !strings.HasPrefix(name, ".") && strings.HasPrefix(name, "vllm_metal-") && strings.HasSuffix(name, ".dist-info") {
					return "metal"
				}
			}
		}
	}
	for _, site := range sites {
		if isRegularFile(filepath.Join(site, "vllm", "entrypoints", "openai", "api_server.py")) ||
			isRegularFile(filepath.Join(site, "vllm", "entrypoints", "openai", "api_server", "__init__.py")) ||
			isRegularFile(filepath.Join(site, "vllm", "__init__.py")) {
			return "cpu"
		}
	}
	return ""
}
