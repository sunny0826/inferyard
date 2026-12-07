package core

import (
	"context"
	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/core/sysproxy"
	"inferyard/studio/internal/core/version"
	"inferyard/studio/internal/l10n"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	installPython      = "3.15.2"
	uvRelease          = "0.13.6"
	maxFetchBytes      = 64 << 20
	cnPyPIDefaultIndex = "https://mirrors.aliyun.com/pypi/simple/"
	cnPyPIIndexStrategy = "unsafe-first-match"
)

type installProgress struct {
	Message  string
	Progress *float64
}

type installDownloadSourceCtxKey struct{}

func withInstallDownloadSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, installDownloadSourceCtxKey{}, NormalizeDownloadSource(source))
}

func installDownloadSourceFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(installDownloadSourceCtxKey{}).(string)
	return v
}

func hasNonEmptyEnv(environ []string, keys ...string) bool {
	for _, entry := range environ {
		if k, v, ok := strings.Cut(entry, "="); ok && strings.TrimSpace(v) != "" && slices.ContainsFunc(keys, func(w string) bool { return strings.EqualFold(k, w) }) {
			return true
		}
	}
	return false
}

func stripEmptyEnvKeys(environ []string, keys ...string) []string {
	out := make([]string, 0, len(environ))
	for _, entry := range environ {
		if k, v, ok := strings.Cut(entry, "="); ok && strings.TrimSpace(v) == "" && slices.ContainsFunc(keys, func(w string) bool { return strings.EqualFold(k, w) }) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func applyInstallMirrorEnv(environ []string, source, explicitProxy string) []string {
	return applyInstallMirrorEnvWithIndex(environ, source, explicitProxy, cnPyPIDefaultIndex)
}

func applyInstallMirrorEnvWithIndex(environ []string, source, explicitProxy, mirrorIndex string) []string {
	if NormalizeDownloadSource(source) != DownloadSourceModelScope || strings.TrimSpace(explicitProxy) != "" {
		return environ
	}
	if hasNonEmptyEnv(environ, "UV_DEFAULT_INDEX", "UV_INDEX_URL", "UV_INDEX", "UV_EXTRA_INDEX_URL") {
		return environ
	}
	out := stripEmptyEnvKeys(environ, "UV_INDEX", "UV_INDEX_STRATEGY")
	out = append(out, "UV_INDEX="+mirrorIndex)
	if !hasNonEmptyEnv(environ, "UV_INDEX_STRATEGY") {
		out = append(out, "UV_INDEX_STRATEGY="+cnPyPIIndexStrategy)
	}
	return out
}

var (
	installHTTPDo        = sysproxy.DefaultInstallHTTPDo
	installLookPath      = exec.LookPath
	installStat          = os.Stat
	installCommandOutput = func(ctx context.Context, path string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		proctree.ConfigureSubprocessGroup(cmd)
		proxy := sysproxy.InstallProxyFromContext(ctx)
		env := sysproxy.StripInstallColorEnv(sysproxy.ApplyInstallProxyConfigEnv(os.Environ(), sysproxy.EffectiveSubprocessConfig(proxy)))
		cmd.Env = applyInstallMirrorEnv(env, installDownloadSourceFromContext(ctx), proxy)
		return cmd.CombinedOutput()
	}
)

func (s *Service) runTrackedCommandOutput(
	ctx context.Context, fn func(context.Context, string, ...string) ([]byte, error), path string, args ...string,
) ([]byte, error) {
	if s != nil {
		if !s.beginExec() {
			return nil, context.Canceled
		}
		defer s.execWG.Done()
	}
	return fn(ctx, path, args...)
}

func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func cliBinaryName() string { return exeName("inferyard") }
func uvBinaryName() string  { return exeName("uv") }

func extraBinDirs() []string {
	if runtime.GOOS == "darwin" {
		return []string{"/opt/homebrew/bin", "/usr/local/bin"}
	}
	return nil
}

func dedupExistingFiles(prechecked, candidates []string, returnAbs bool) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		if seen[abs] {
			return
		}
		seen[abs] = true
		if returnAbs {
			out = append(out, abs)
		} else {
			out = append(out, p)
		}
	}
	for _, p := range prechecked {
		add(p)
	}
	for _, p := range candidates {
		if st, err := installStat(p); err == nil && !st.IsDir() {
			add(p)
		}
	}
	return out
}

func cliCandidatePaths(configured string) []string {
	var prechecked, cands []string
	if trimmed := strings.TrimSpace(configured); trimmed != "" {
		cands = append(cands, trimmed)
	}
	if p, err := installLookPath(cliBinaryName()); err == nil {
		prechecked = append(prechecked, p)
	}
	if home, err := os.UserHomeDir(); err == nil {
		cands = append(cands, filepath.Join(home, ".local", "bin", cliBinaryName()))
	}
	for _, dir := range extraBinDirs() {
		cands = append(cands, filepath.Join(dir, cliBinaryName()))
	}
	return dedupExistingFiles(prechecked, cands, true)
}

func uvCandidatePaths(toolsDir string) []string {
	var cands []string
	if p, err := installLookPath(uvBinaryName()); err == nil {
		cands = append(cands, p)
	}
	if strings.TrimSpace(toolsDir) != "" {
		cands = append(cands, filepath.Join(toolsDir, uvBinaryName()))
	}
	if home, err := os.UserHomeDir(); err == nil {
		cands = append(cands, filepath.Join(home, ".local", "bin", uvBinaryName()), filepath.Join(home, ".cargo", "bin", uvBinaryName()))
	}
	for _, dir := range extraBinDirs() {
		cands = append(cands, filepath.Join(dir, uvBinaryName()))
	}
	return dedupExistingFiles(nil, cands, false)
}

func FindUV(toolsDir string) string {
	if paths := uvCandidatePaths(toolsDir); len(paths) > 0 {
		return paths[0]
	}
	return ""
}

func parseUVVersion(raw string) (version.Semver, bool) {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) < 2 {
		return version.Semver{}, false
	}
	if exe := strings.ToLower(fields[0]); exe != "uv" && exe != "uv.exe" {
		return version.Semver{}, false
	}
	verToken, _, _ := strings.Cut(fields[1], "+")
	return version.ParseSemver(verToken)
}

func probeUVVersion(ctx context.Context, path string) (version.Semver, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := installCommandOutput(probeCtx, path, "--version")
	if err != nil {
		return version.Semver{}, false
	}
	return parseUVVersion(string(out))
}

func findCompatibleUV(ctx context.Context, toolsDir string) (string, bool) {
	minVer, hasMin := version.ParseSemver(uvRelease)
	sawIncompatible := false
	for _, cand := range uvCandidatePaths(toolsDir) {
		if !hasMin {
			return cand, false
		}
		if ver, ok := probeUVVersion(ctx, cand); ok && version.CompareSemver(ver, minVer) >= 0 {
			return cand, sawIncompatible
		}
		sawIncompatible = true
	}
	return "", sawIncompatible
}

func (s *Service) inspectCLIForInstall(u UserSettings) (string, *InferyardProbe) {
	var outdated *InferyardProbe
	for _, cand := range cliCandidatePaths(str(u.InferyardPath)) {
		p := s.probeCLI(cand)
		if p.Status == "ok" && p.Path != nil {
			return *p.Path, nil
		}
		if p.Status == "outdated" && outdated == nil {
			copyP := clone(p)
			outdated = &copyP
		}
	}
	return "", outdated
}

func (s *Service) installCLILocked(ctx context.Context, onProgress func(installProgress)) (string, *ApiError) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return "", Err("cancelled")
	}
	if s.paths != nil {
		p := s.probe(s.userSettings())
		if p.Status == "outdated" {
			return "", cliOutdatedError(p.Version)
		}
		if p.Status != "ok" || p.Path == nil || *p.Path != s.paths.CLI {
			return "", Conflict("cli_binding_failed")
		}
		return s.paths.CLI, nil
	}
	report := func(message string, progress *float64) {
		if onProgress != nil {
			onProgress(installProgress{Message: message, Progress: progress})
		}
	}
	reportMsg := func(message string) { report(message, nil) }
	toolsDir := filepath.Join(filepath.Dir(s.settingsPath), "tools")
	initialSettings := s.userSettings()
	ctx = sysproxy.WithInstallProxy(ctx, str(initialSettings.DownloadProxy))
	ctx = withInstallDownloadSource(ctx, initialSettings.DownloadSource)
	initialCLIPath := str(initialSettings.InferyardPath)
	reusable, outdated := s.inspectCLIForInstall(initialSettings)
	if reusable != "" {
		return s.finishInstall(ctx, initialCLIPath, reusable, reportMsg)
	}
	targetVersion := strings.TrimPrefix(strings.TrimSpace(Version), "v")
	if _, ok := version.ParseSemver(targetVersion); !ok {
		return "", &ApiError{Code: "install_version_unknown", Message: l10n.TR("core.install.err.version_unknown")}
	}
	if !s.beginExec() {
		return "", Err("cancelled")
	}
	uv, sawIncompatibleUV := findCompatibleUV(ctx, toolsDir)
	s.execWG.Done()
	if ctx.Err() != nil {
		return "", Err("cancelled")
	}
	if uv == "" {
		baseMsg := l10n.TR("core.install.status.uv_missing_downloading")
		if sawIncompatibleUV {
			baseMsg = l10n.TR("core.install.status.uv_outdated_downloading")
		}
		report(baseMsg, nil)
		var e *ApiError
		if uv, e = downloadUVProgress(ctx, toolsDir, func(done, total int64) {
			if total > 0 {
				frac := min(1.0, max(0.0, float64(done)/float64(total)))
				report(baseMsg, &frac)
			}
		}); e != nil {
			if ctx.Err() != nil {
				return "", Err("cancelled")
			}
			return "", e
		}
	}
	if outdated != nil {
		reportMsg(l10n.TRf("core.install.status.upgrading_cli", "version", targetVersion))
	} else {
		reportMsg(l10n.TRf("core.install.status.installing_cli", "version", targetVersion))
	}
	installCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	out, err := s.runTrackedCommandOutput(installCtx, installCommandOutput, uv, "tool", "install", "--color", "never", "--upgrade", "--force", "--managed-python", "--python", installPython, "inferyard=="+targetVersion)
	if err != nil {
		if ctx.Err() != nil {
			return "", Err("cancelled")
		}
		code, errMsg := "install_failed", l10n.TR("core.install.err.auto_install_failed")
		if outdated != nil {
			code, errMsg = "cli_upgrade_failed", l10n.TR("core.install.err.auto_upgrade_failed")
		}
		var details map[string]any
		if tail := summarizeLogTail(string(out), 8); tail != "" {
			details = map[string]any{"log_tail": tail}
		} else if detail := sanitizeErrorDetail(err.Error()); detail != "" {
			details = map[string]any{"detail": detail}
		}
		return "", &ApiError{Code: code, Message: errMsg, Details: details}
	}
	binOut, err := s.runTrackedCommandOutput(ctx, installCommandOutput, uv, "tool", "dir", "--color", "never", "--bin")
	if err != nil {
		if ctx.Err() != nil {
			return "", Err("cancelled")
		}
		return "", &ApiError{Code: "install_failed", Message: l10n.TR("core.install.err.locate_result_failed")}
	}
	installed := filepath.Join(strings.TrimSpace(string(binOut)), cliBinaryName())
	if st, err := installStat(installed); err != nil || st.IsDir() {
		return "", &ApiError{Code: "install_failed", Message: l10n.TR("core.install.err.result_missing")}
	}
	s.clearProbeCache()
	if p := s.probeCLI(installed); p.Status != "ok" {
		if p.Status == "outdated" {
			return "", cliOutdatedError(p.Version)
		}
		return "", &ApiError{Code: "install_failed", Message: l10n.TR("core.install.err.post_install_broken")}
	}
	return s.finishInstall(ctx, initialCLIPath, installed, reportMsg)
}

func (s *Service) saveInstalledCLIPathIfCurrent(ctx context.Context, initialPath, installed string) (string, *ApiError) {
	if !filepath.IsAbs(installed) || strings.ContainsRune(installed, 0) {
		return "", Err("invalid_request")
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	u := s.userSettings()
	if ctx.Err() != nil || (str(u.InferyardPath) != initialPath && s.probe(u).Status == "ok") {
		if p := s.probe(u); p.Status == "ok" && p.Path != nil {
			return *p.Path, nil
		}
		return "", Err("cancelled")
	}
	u.InferyardPath = ptr(installed)
	if _, e := s.persistSettings(u, true); e != nil {
		return "", e
	}
	return installed, nil
}

func (s *Service) finishInstall(ctx context.Context, initialPath, path string, onStatus func(string)) (string, *ApiError) {
	savedPath, e := s.saveInstalledCLIPathIfCurrent(ctx, initialPath, path)
	if e != nil {
		return "", e
	}
	if onStatus != nil {
		onStatus(l10n.TRf("core.install.status.cli_ready", "path", savedPath))
	}
	return savedPath, nil
}
