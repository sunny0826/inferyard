package core

import (
	"cmp"
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const probeTTL = 10 * time.Second

type persistedCLIProbeCache struct {
	StudioVersion  string `json:"studio_version"`
	Path           string `json:"path"`
	Size           int64  `json:"size"`
	ModTime        int64  `json:"mod_time"`
	CLIVersion     string `json:"cli_version"`
	Source         string `json:"source,omitempty"`
	ServeSupported bool   `json:"serve_supported,omitempty"`
}

func parseCLISemver(raw string) (ver semver, prerelease bool, ok bool) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if trimmed == "" {
		return semver{}, false, false
	}
	if base, build, hasBuild := strings.Cut(trimmed, "+"); hasBuild {
		if !validBuildMetadata(build) {
			return semver{}, false, false
		}
		trimmed = base
	}
	if base, pre, hasPre := strings.Cut(trimmed, "-"); hasPre {
		if pre == "" {
			return semver{}, false, false
		}
		prerelease, trimmed = true, base
	} else {
		parts := strings.Split(trimmed, ".")
		if len(parts) == 4 && strings.HasPrefix(parts[3], "dev") && allDigits(parts[3][3:]) {
			prerelease, trimmed = true, strings.Join(parts[:3], ".")
		} else if len(parts) == 3 {
			if corePatch, okSuffix := splitPEP440Prerelease(parts[2]); okSuffix {
				prerelease, parts[2] = true, corePatch
				trimmed = strings.Join(parts, ".")
			}
		}
	}
	ver, ok = parseSemver(trimmed)
	return ver, prerelease, ok
}

func validBuildMetadata(s string) bool {
	if s == "" {
		return false
	}
	for seg := range strings.SplitSeq(s, ".") {
		if seg == "" {
			return false
		}
		for i := range len(seg) {
			c := seg[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-') {
				return false
			}
		}
	}
	return true
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func splitPEP440Prerelease(patch string) (string, bool) {
	idx := 0
	for idx < len(patch) && patch[idx] >= '0' && patch[idx] <= '9' {
		idx++
	}
	if idx == 0 || idx == len(patch) {
		return "", false
	}
	suffix := patch[idx:]
	for _, tag := range []string{"rc", "a", "b"} {
		if strings.HasPrefix(suffix, tag) && allDigits(suffix[len(tag):]) {
			return patch[:idx], true
		}
	}
	return "", false
}

func cliOutdatedError(cliVersion *string) *ApiError {
	details := map[string]any{}
	cur := strings.TrimSpace(str(cliVersion))
	req := strings.TrimPrefix(strings.TrimSpace(Version), "v")
	if cur != "" {
		details["cli_version"] = cur
	}
	if _, ok := parseSemver(req); ok {
		details["required_version"] = req
	} else {
		req = ""
	}
	msg := l10n.TR("core.cli.err.outdated")
	if cur != "" && req != "" {
		msg = l10n.TRf("core.cli.err.outdated_with_required", "current", cur, "required", req)
	} else if cur != "" {
		msg = l10n.TRf("core.cli.err.outdated_with_current", "current", cur)
	}
	if len(details) == 0 {
		details = nil
	}
	return &ApiError{Code: "cli_outdated", Message: msg, Limitations: []string{}, Details: details}
}

func cliProbeError(p InferyardProbe) *ApiError {
	if p.Status == "outdated" {
		return cliOutdatedError(p.Version)
	}
	return Err("cli_unavailable")
}

func (s *Service) probe(u UserSettings) InferyardProbe {
	path := str(u.InferyardPath)
	if s.paths != nil {
		path = s.paths.CLI
	}
	path = cmp.Or(path, "inferyard")
	s.probeMu.Lock()
	gen := s.probeGen
	s.probeMu.Unlock()
	result := s.probeCLI(path)
	if result.Status == "ok" || result.Status == "outdated" {
		s.recordObservedCLIVersion(gen, str(result.Version))
	} else {
		s.recordObservedCLIVersion(gen, "")
	}
	return result
}

func (s *Service) probeCLI(path string) InferyardProbe {
	p, e := exec.LookPath(path)
	if e != nil {
		status := "not_found"
		if _, err := os.Stat(path); err == nil {
			status = "not_executable"
		}
		return InferyardProbe{Status: status}
	}
	p, _ = filepath.Abs(p)
	st, statErr := os.Stat(p)
	if cached, ok := s.cachedProbe(p, st, statErr); ok {
		s.prewarmCLI(p)
		return cached
	}
	s.probeExecMu.Lock()
	defer s.probeExecMu.Unlock()
	st, statErr = os.Stat(p)
	if cached, ok := s.cachedProbe(p, st, statErr); ok {
		s.prewarmCLI(p)
		return cached
	}
	s.probeMu.Lock()
	gen := s.probeGen
	s.probeMu.Unlock()
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	out, e := s.exec(ctx, p, "--version")
	if e != nil || out.ExitCode != 0 {
		return InferyardProbe{Path: &p, Status: "version_failed"}
	}
	v, source, e := inferyard.ParseVersion(out.Stdout)
	if e != nil {
		return InferyardProbe{Path: &p, Status: "version_failed"}
	}
	if studioVer, ok := parseSemver(Version); ok {
		cliVer, pre, ok := parseCLISemver(v)
		if !ok {
			return InferyardProbe{Path: &p, Version: &v, Source: source, Status: "version_failed"}
		}
		if c := compareSemver(cliVer, studioVer); c < 0 || (c == 0 && pre) {
			return InferyardProbe{Path: &p, Version: &v, Source: source, Status: "outdated"}
		}
	}
	result := InferyardProbe{Path: &p, Version: &v, Source: source, Status: "ok"}
	s.rememberProbe(gen, p, st, statErr, result)
	s.prewarmCLI(p)
	return result
}

func (s *Service) cachedProbe(p string, st os.FileInfo, statErr error) (InferyardProbe, bool) {
	if statErr != nil {
		return InferyardProbe{}, false
	}
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if s.probeResult.Status != "ok" || s.probePath != p || s.probeVersion != Version || s.probeSize != st.Size() || s.probeModTime != st.ModTime().UnixNano() {
		return InferyardProbe{}, false
	}
	return clone(s.probeResult), true
}

func (s *Service) rememberProbe(gen uint64, p string, st os.FileInfo, statErr error, result InferyardProbe) {
	if statErr != nil || result.Status != "ok" {
		return
	}
	s.probeMu.Lock()
	if s.probeGen != gen {
		s.probeMu.Unlock()
		return
	}
	s.probePath, s.probeVersion, s.probeSize, s.probeModTime, s.probeCheckedAt, s.probeResult =
		p, Version, st.Size(), st.ModTime().UnixNano(), time.Now(), clone(result)
	s.probeMu.Unlock()
	s.savePersistedProbeCache()
}

func (s *Service) CLIGeneration() uint64 {
	if s == nil {
		return 0
	}
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	return s.probeGen
}

func (s *Service) recordObservedCLIVersion(gen uint64, version string) {
	if s == nil {
		return
	}
	s.probeMu.Lock()
	if s.probeGen == gen {
		s.lastProbeVersion = strings.TrimSpace(version)
	}
	s.probeMu.Unlock()
}

func (s *Service) lastKnownCLIVersion() string {
	if s == nil {
		return ""
	}
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	return s.lastProbeVersion
}

func (s *Service) clearProbeCache() {
	if s == nil {
		return
	}
	s.probeMu.Lock()
	s.probeGen++
	s.probePath, s.probeVersion, s.probeSize, s.probeModTime, s.probeCheckedAt = "", "", 0, 0, time.Time{}
	s.probeResult, s.lastProbeVersion = InferyardProbe{}, ""
	s.serveProbePath, s.serveProbeVersion, s.serveProbeSize, s.serveProbeModTime, s.serveProbeChecked, s.serveSupported =
		"", "", 0, 0, time.Time{}, false
	s.probeMu.Unlock()
	s.removePersistedProbeCache()
	if s.workerPool != nil {
		s.workerPool.Reset()
	}
	s.resetEngineChecks()
}

func (s *Service) prewarmCLI(cliPath string) {
	if s == nil || s.workerPool == nil || cliPath == "" {
		return
	}
	s.mu.Lock()
	closing := s.closing
	s.mu.Unlock()
	if !closing {
		s.workerPool.Prewarm(cliPath)
	}
}

func (s *Service) loadPersistedProbeCache() {
	if s == nil || s.probeCachePath == "" {
		return
	}
	raw, err := os.ReadFile(s.probeCachePath)
	if err != nil {
		return
	}
	var entry persistedCLIProbeCache
	if json.Unmarshal(raw, &entry) != nil || entry.Path == "" || entry.CLIVersion == "" || entry.StudioVersion != Version {
		return
	}
	st, err := os.Stat(entry.Path)
	if err != nil || st.IsDir() || st.Size() != entry.Size || st.ModTime().UnixNano() != entry.ModTime {
		return
	}
	nowTime := time.Now()
	s.probeMu.Lock()
	s.probePath, s.probeVersion, s.probeSize, s.probeModTime, s.probeCheckedAt =
		entry.Path, Version, entry.Size, entry.ModTime, nowTime
	s.probeResult = InferyardProbe{Path: ptr(entry.Path), Version: ptr(entry.CLIVersion), Source: entry.Source, Status: "ok"}
	s.lastProbeVersion = entry.CLIVersion
	if entry.ServeSupported {
		s.serveProbePath, s.serveProbeVersion, s.serveProbeSize, s.serveProbeModTime, s.serveProbeChecked, s.serveSupported =
			entry.Path, Version, entry.Size, entry.ModTime, nowTime, true
	}
	s.probeMu.Unlock()
}

func (s *Service) savePersistedProbeCache() {
	if s == nil || s.probeCachePath == "" {
		return
	}
	s.probeMu.Lock()
	if s.probeResult.Status != "ok" || s.probePath == "" || s.probeResult.Version == nil || *s.probeResult.Version == "" {
		s.probeMu.Unlock()
		return
	}
	serveOK := s.serveSupported && s.serveProbePath == s.probePath && s.serveProbeVersion == s.probeVersion &&
		s.serveProbeSize == s.probeSize && s.serveProbeModTime == s.probeModTime
	entry := persistedCLIProbeCache{
		StudioVersion: s.probeVersion, Path: s.probePath, Size: s.probeSize, ModTime: s.probeModTime,
		CLIVersion: *s.probeResult.Version, Source: s.probeResult.Source, ServeSupported: serveOK,
	}
	s.probeMu.Unlock()
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	s.probeCacheDiskMu.Lock()
	defer s.probeCacheDiskMu.Unlock()
	dir := filepath.Dir(s.probeCachePath)
	if os.MkdirAll(dir, 0o700) == nil {
		_ = writeFileAtomic(dir, s.probeCachePath, raw, 0o600)
	}
}

func (s *Service) removePersistedProbeCache() {
	if s == nil || s.probeCachePath == "" {
		return
	}
	s.probeCacheDiskMu.Lock()
	defer s.probeCacheDiskMu.Unlock()
	_ = os.Remove(s.probeCachePath)
}
