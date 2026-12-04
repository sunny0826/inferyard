package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type persistedCLIProbeCache struct {
	StudioVersion  string `json:"studio_version"`
	Path           string `json:"path"`
	Size           int64  `json:"size"`
	ModTime        int64  `json:"mod_time"`
	CLIVersion     string `json:"cli_version"`
	Source         string `json:"source,omitempty"`
	ServeSupported bool   `json:"serve_supported,omitempty"`
}

func (s *Service) prewarmCLI(cliPath string) {
	if s == nil || s.workerPool == nil || cliPath == "" {
		return
	}
	s.mu.Lock()
	closing := s.closing
	s.mu.Unlock()
	if closing {
		return
	}
	s.workerPool.Prewarm(cliPath)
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
	if json.Unmarshal(raw, &entry) != nil {
		return
	}
	if entry.Path == "" || entry.CLIVersion == "" || entry.StudioVersion != Version {
		return
	}
	st, err := os.Stat(entry.Path)
	if err != nil || st.IsDir() || st.Size() != entry.Size || st.ModTime().UnixNano() != entry.ModTime {
		return
	}
	nowTime := time.Now()
	pCopy := entry.Path
	vCopy := entry.CLIVersion
	s.probeMu.Lock()
	s.probePath = entry.Path
	s.probeVersion = Version
	s.probeSize = entry.Size
	s.probeModTime = entry.ModTime
	s.probeCheckedAt = nowTime
	s.probeResult = InferyardProbe{
		Path:    &pCopy,
		Version: &vCopy,
		Source:  entry.Source,
		Status:  "ok",
	}
	s.lastProbeVersion = entry.CLIVersion
	if entry.ServeSupported {
		s.serveProbePath = entry.Path
		s.serveProbeVersion = Version
		s.serveProbeSize = entry.Size
		s.serveProbeModTime = entry.ModTime
		s.serveProbeChecked = nowTime
		s.serveSupported = true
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
	serveOK := s.serveSupported &&
		s.serveProbePath == s.probePath &&
		s.serveProbeVersion == s.probeVersion &&
		s.serveProbeSize == s.probeSize &&
		s.serveProbeModTime == s.probeModTime
	entry := persistedCLIProbeCache{
		StudioVersion:  s.probeVersion,
		Path:           s.probePath,
		Size:           s.probeSize,
		ModTime:        s.probeModTime,
		CLIVersion:     *s.probeResult.Version,
		Source:         s.probeResult.Source,
		ServeSupported: serveOK,
	}
	s.probeMu.Unlock()

	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	s.probeCacheDiskMu.Lock()
	defer s.probeCacheDiskMu.Unlock()
	dir := filepath.Dir(s.probeCachePath)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	_ = writeFileAtomic(dir, s.probeCachePath, raw, 0o600)
}

func (s *Service) removePersistedProbeCache() {
	if s == nil || s.probeCachePath == "" {
		return
	}
	s.probeCacheDiskMu.Lock()
	defer s.probeCacheDiskMu.Unlock()
	_ = os.Remove(s.probeCachePath)
}
