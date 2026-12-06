package core

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

// installationExecutables lists the canonical executables declared by every known
// installation.json, so a bare binary scan entry pointing at one of them can be dropped.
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

// dropInstalledBareBinaries removes scan entries that only duplicate an authoritative
// local_installation entry: an unmanaged bare binary whose executable is already declared
// by a registered installation.json must not shadow that installation in the registry.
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
