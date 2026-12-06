package core

import (
	"runtime/debug"
	"strings"
)

var (
	BuildTime = ""
	GitCommit = ""

	readBuildInfo = debug.ReadBuildInfo
)

type BuildInfo struct {
	Version   string
	BuildTime string
	GitCommit string
	Dirty     bool
}

func CurrentBuildInfo() BuildInfo {
	info := BuildInfo{
		Version:   strings.TrimSpace(Version),
		BuildTime: strings.TrimSpace(BuildTime),
		GitCommit: strings.TrimSpace(GitCommit),
	}
	if info.GitCommit != "" {
		return info
	}
	bi, ok := readBuildInfo()
	if !ok || bi == nil {
		return info
	}
	var modified bool
	for _, setting := range bi.Settings {
		switch setting.Key {
		case "vcs.revision":
			info.GitCommit = strings.TrimSpace(setting.Value)
		case "vcs.modified":
			modified = strings.EqualFold(strings.TrimSpace(setting.Value), "true")
		}
	}
	if info.GitCommit != "" && modified {
		info.Dirty = true
	}
	return info
}
