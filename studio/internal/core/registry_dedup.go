package core

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

func installationExecutables(paths []string) []string {
	var out []string
	for _, raw := range paths {
		rawBytes, err := installationBytes(raw)
		if err != nil {
			continue
		}
		var decl struct {
			Executable string `json:"executable"`
		}
		if json.Unmarshal(rawBytes, &decl) != nil || strings.TrimSpace(decl.Executable) == "" {
			continue
		}
		exe := strings.TrimSpace(decl.Executable)
		if !filepath.IsAbs(exe) {
			exe = filepath.Join(filepath.Dir(raw), exe)
		}
		if resolved, err := canonical(exe); err == nil && !containsSameDirEntry(out, resolved) {
			out = append(out, resolved)
		}
	}
	return out
}

func dropInstalledBareBinaries(entries []registryEntry, installations []string) []registryEntry {
	if len(installations) == 0 {
		return entries
	}
	executables := installationExecutables(installations)
	if len(executables) == 0 {
		return entries
	}
	out := make([]registryEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.installation == "" && entry.receipt == "" && containsSameDirEntry(executables, entry.path) {
			continue
		}
		out = append(out, entry)
	}
	return out
}
