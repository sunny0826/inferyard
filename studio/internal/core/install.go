package core

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"inferyard/studio/internal/l10n"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	installPython = "3.15.2"
	uvRelease     = "0.13.6"
	maxFetchBytes = 64 << 20
)

var (
	installHTTPDo        = defaultInstallHTTPDo
	installLookPath      = exec.LookPath
	installStat          = os.Stat
	installCommandOutput = func(ctx context.Context, path string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = stripInstallColorEnv(applyInstallProxyConfigEnv(os.Environ(), effectiveSubprocessProxyConfig(installProxyFromContext(ctx))))
		return cmd.CombinedOutput()
	}
)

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
	path, apiErr := s.installCLILocked(ctx, onStatus)
	if apiErr == nil {
		s.finishDirectCLIInstall(ctx)
	}
	return path, apiErr
}

func (s *Service) installCLILocked(ctx context.Context, onStatus func(string)) (string, *ApiError) {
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
	report := func(message string) {
		if onStatus != nil {
			onStatus(message)
		}
	}
	toolsDir := filepath.Join(filepath.Dir(s.settingsPath), "tools")
	initialSettings := s.userSettings()
	ctx = withInstallProxy(ctx, str(initialSettings.DownloadProxy))
	initialCLIPath := str(initialSettings.InferyardPath)
	reusable, outdated := s.inspectCLIForInstall(initialSettings)
	if reusable != "" {
		return s.finishInstall(ctx, initialCLIPath, reusable, report)
	}
	targetVersion := strings.TrimPrefix(strings.TrimSpace(Version), "v")
	if _, ok := parseSemver(targetVersion); !ok {
		return "", &ApiError{Code: "install_version_unknown", Message: l10n.TR("core.install.err.version_unknown")}
	}
	uv, sawIncompatibleUV := findCompatibleUV(ctx, toolsDir)
	if uv == "" {
		if sawIncompatibleUV {
			report(l10n.TR("core.install.status.uv_outdated_downloading"))
		} else {
			report(l10n.TR("core.install.status.uv_missing_downloading"))
		}
		var e *ApiError
		if uv, e = downloadUV(ctx, toolsDir); e != nil {
			return "", e
		}
	}
	if outdated != nil {
		report(l10n.TRf("core.install.status.upgrading_cli", "version", targetVersion))
	} else {
		report(l10n.TRf("core.install.status.installing_cli", "version", targetVersion))
	}
	installCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	out, err := installCommandOutput(installCtx, uv, "tool", "install", "--color", "never", "--upgrade", "--force", "--managed-python", "--python", installPython, "inferyard=="+targetVersion)
	if err != nil {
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
	binOut, err := installCommandOutput(ctx, uv, "tool", "dir", "--color", "never", "--bin")
	if err != nil {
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
	return s.finishInstall(ctx, initialCLIPath, installed, report)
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

func uvAsset() (string, *ApiError) {
	assets := map[string]string{
		"darwin/arm64": "uv-aarch64-apple-darwin.tar.gz", "darwin/amd64": "uv-x86_64-apple-darwin.tar.gz",
		"linux/amd64": "uv-x86_64-unknown-linux-gnu.tar.gz", "linux/arm64": "uv-aarch64-unknown-linux-gnu.tar.gz",
		"windows/amd64": "uv-x86_64-pc-windows-msvc.zip",
	}
	plat := runtime.GOOS + "/" + runtime.GOARCH
	if name, ok := assets[plat]; ok {
		return name, nil
	}
	return "", &ApiError{Code: "install_unsupported", Message: l10n.TR("core.install.err.unsupported_platform"), Limitations: []string{"platform:" + plat}}
}

func httpGet(ctx context.Context, rawURL string) (*http.Response, *ApiError) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, Err("internal_error")
	}
	resp, err := installHTTPDo(req)
	if err != nil {
		return nil, &ApiError{Code: "download_failed", Message: l10n.TR("core.install.err.download_failed"), Details: map[string]any{"url": rawURL, "error": err.Error()}}
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &ApiError{Code: "download_failed", Message: l10n.TR("core.install.err.download_failed"), Details: map[string]any{"url": rawURL, "status": resp.StatusCode}}
	}
	return resp, nil
}

func fetchURL(ctx context.Context, rawURL string) ([]byte, *ApiError) {
	resp, e := httpGet(ctx, rawURL)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.ContentLength > maxFetchBytes {
		return nil, &ApiError{Code: "download_too_large", Message: l10n.TR("core.install.err.download_too_large"), Details: map[string]any{"url": rawURL, "content_length": resp.ContentLength}}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBytes+1))
	if err != nil {
		return nil, &ApiError{Code: "download_failed", Message: l10n.TR("core.install.err.download_interrupted"), Details: map[string]any{"url": rawURL}}
	}
	if len(body) > maxFetchBytes {
		return nil, &ApiError{Code: "download_too_large", Message: l10n.TR("core.install.err.download_too_large"), Details: map[string]any{"url": rawURL}}
	}
	return body, nil
}

func downloadUV(ctx context.Context, toolsDir string) (string, *ApiError) {
	asset, e := uvAsset()
	if e != nil {
		return "", e
	}
	base := "https://github.com/astral-sh/uv/releases/download/" + uvRelease + "/"
	archive, e := fetchURL(ctx, base+asset)
	if e != nil {
		return "", e
	}
	sumText, e := fetchURL(ctx, base+asset+".sha256")
	if e != nil {
		return "", e
	}
	want := strings.Fields(string(sumText))
	if len(want) == 0 {
		return "", &ApiError{Code: "install_checksum_failed", Message: l10n.TR("core.install.err.checksum_file_invalid")}
	}
	sum := sha256.Sum256(archive)
	if !strings.EqualFold(want[0], hex.EncodeToString(sum[:])) {
		return "", &ApiError{Code: "install_checksum_failed", Message: l10n.TR("core.install.err.checksum_mismatch")}
	}
	if os.MkdirAll(toolsDir, 0700) != nil {
		return "", Err("internal_error")
	}
	target := filepath.Join(toolsDir, uvBinaryName())
	if strings.HasSuffix(asset, ".zip") {
		e = unpackUVZip(archive, target)
	} else {
		e = unpackUVTarGz(archive, target)
	}
	if e != nil {
		return "", e
	}
	if os.Chmod(target, 0755) != nil {
		return "", Err("internal_error")
	}
	return target, nil
}

func unpackUVTarGz(archive []byte, target string) *ApiError {
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return &ApiError{Code: "install_unpack_failed", Message: l10n.TR("core.install.err.archive_corrupted")}
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return &ApiError{Code: "install_unpack_failed", Message: l10n.TR("core.install.err.uv_binary_missing")}
		}
		if err != nil {
			return &ApiError{Code: "install_unpack_failed", Message: l10n.TR("core.install.err.archive_corrupted")}
		}
		if filepath.Base(h.Name) == uvBinaryName() && h.Typeflag == tar.TypeReg {
			return writeBinary(tr, target)
		}
	}
}

func unpackUVZip(archive []byte, target string) *ApiError {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return &ApiError{Code: "install_unpack_failed", Message: l10n.TR("core.install.err.archive_corrupted")}
	}
	for _, f := range zr.File {
		if filepath.Base(f.Name) != uvBinaryName() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return &ApiError{Code: "install_unpack_failed", Message: l10n.TR("core.install.err.archive_corrupted")}
		}
		defer rc.Close()
		return writeBinary(rc, target)
	}
	return &ApiError{Code: "install_unpack_failed", Message: l10n.TR("core.install.err.uv_binary_missing")}
}

func writeBinary(src io.Reader, target string) *ApiError {
	return writeBinaryTo(src, target, "install_unpack_failed", l10n.TR("core.install.err.write_tools_failed"))
}

func writeBinaryTo(src io.Reader, target, code, message string) *ApiError {
	tmp := target + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return Err("internal_error")
	}
	_, copyErr := io.Copy(f, src)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		os.Remove(tmp)
		return &ApiError{Code: code, Message: message}
	}
	if os.Rename(tmp, target) != nil {
		os.Remove(tmp)
		return Err("internal_error")
	}
	return nil
}
