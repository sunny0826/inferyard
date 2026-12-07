package core

import (
	"context"
	"inferyard/studio/internal/l10n"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	installPython      = "3.15.2"
	uvRelease          = "0.13.6"
	maxFetchBytes      = 64 << 20
	cnPyPIDefaultIndex = "https://mirrors.aliyun.com/pypi/simple/"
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

func applyInstallMirrorEnv(environ []string, source, explicitProxy string) []string {
	if NormalizeDownloadSource(source) != DownloadSourceModelScope || strings.TrimSpace(explicitProxy) != "" {
		return environ
	}
	for _, entry := range environ {
		if k, v, ok := strings.Cut(entry, "="); ok && strings.TrimSpace(v) != "" {
			switch strings.ToUpper(k) {
			case "UV_DEFAULT_INDEX", "UV_INDEX_URL", "UV_INDEX", "UV_EXTRA_INDEX_URL":
				return environ
			}
		}
	}
	return append(environ, "UV_EXTRA_INDEX_URL="+cnPyPIDefaultIndex)
}

var (
	installHTTPDo        = defaultInstallHTTPDo
	installLookPath      = exec.LookPath
	installStat          = os.Stat
	installCommandOutput = func(ctx context.Context, path string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		configureSubprocessGroup(cmd)
		proxy := installProxyFromContext(ctx)
		env := stripInstallColorEnv(applyInstallProxyConfigEnv(os.Environ(), effectiveSubprocessProxyConfig(proxy)))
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

func parseUVVersion(raw string) (semver, bool) {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) < 2 {
		return semver{}, false
	}
	if exe := strings.ToLower(fields[0]); exe != "uv" && exe != "uv.exe" {
		return semver{}, false
	}
	verToken, _, _ := strings.Cut(fields[1], "+")
	return parseSemver(verToken)
}

func probeUVVersion(ctx context.Context, path string) (semver, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := installCommandOutput(probeCtx, path, "--version")
	if err != nil {
		return semver{}, false
	}
	return parseUVVersion(string(out))
}

func findCompatibleUV(ctx context.Context, toolsDir string) (string, bool) {
	minVer, hasMin := parseSemver(uvRelease)
	sawIncompatible := false
	for _, cand := range uvCandidatePaths(toolsDir) {
		if !hasMin {
			return cand, false
		}
		if ver, ok := probeUVVersion(ctx, cand); ok && compareSemver(ver, minVer) >= 0 {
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

func (s *Service) InstallCLI(ctx context.Context, onStatus func(string)) (string, *ApiError) {
	s.cliInstallMu.Lock()
	defer s.cliInstallMu.Unlock()
	var onProgress func(installProgress)
	if onStatus != nil {
		onProgress = func(p installProgress) {
			if p.Message != "" {
				onStatus(p.Message)
			}
		}
	}
	path, apiErr := s.installCLILocked(ctx, onProgress)
	if apiErr == nil {
		s.finishDirectCLIInstall(ctx)
	}
	return path, apiErr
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
	ctx = withInstallProxy(ctx, str(initialSettings.DownloadProxy))
	ctx = withInstallDownloadSource(ctx, initialSettings.DownloadSource)
	initialCLIPath := str(initialSettings.InferyardPath)
	reusable, outdated := s.inspectCLIForInstall(initialSettings)
	if reusable != "" {
		return s.finishInstall(ctx, initialCLIPath, reusable, reportMsg)
	}
	targetVersion := strings.TrimPrefix(strings.TrimSpace(Version), "v")
	if _, ok := parseSemver(targetVersion); !ok {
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
