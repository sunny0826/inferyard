package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	polystrataPinnedTag          = "v0.2.20-poly.5"
	polystrataLegacyPinnedTag    = "v0.1.45-poly.10"
	polystrataLegacyPinnedCommit = "3e1642161198c50ff1abed4046f4e4f476099dbb"
)

var polystrataArchiveTagPattern = regexp.MustCompile(`(?i)/archive/(?:refs/tags/)?([^/]+?)(?:\.tar\.gz|\.tgz|\.zip)$`)

func hasExtractedPolystrataFiles(dir string) bool {
	if isRegularNonSymlink(filepath.Join(dir, "setup.py")) &&
		isRegularNonSymlink(filepath.Join(dir, "serve", "server.py")) {
		return true
	}
	termDir := filepath.Join(dir, "terminal")
	info, err := os.Lstat(termDir)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false
	}
	return isRegularNonSymlink(filepath.Join(termDir, "setup.py")) &&
		isRegularNonSymlink(filepath.Join(termDir, "serve", "server.py"))
}

func polystrataBuildJSONSubpaths() []string {
	dirs := []string{
		filepath.Join("terminal", "engine-poly"),
		filepath.Join("terminal", "engine"),
		filepath.Join("terminal", "engine-cuda12"),
		filepath.Join("engine", "build-metal"),
		"engine-poly",
		"engine",
		"build-metal",
		"",
	}
	names := []string{"BUILD.json", "BUILD-poly.json", "BUILD-q36.json"}
	out := make([]string, 0, len(dirs)*len(names))
	for _, d := range dirs {
		for _, n := range names {
			if d == "" {
				out = append(out, n)
			} else {
				out = append(out, filepath.Join(d, n))
			}
		}
	}
	return out
}

func readPolystrataReceiptVersion(dir string) string {
	receiptPath := filepath.Join(dir, ".inferyard-runtime.json")
	if !isRegularNonSymlink(receiptPath) {
		return ""
	}
	raw, err := os.ReadFile(receiptPath)
	if err != nil {
		return ""
	}
	var doc struct {
		Definition string `json:"definition"`
		Source     string `json:"source"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Definition != polystrataRuntimeDefinition {
		return ""
	}
	src := strings.TrimSpace(doc.Source)
	switch {
	case src == "":
		return ""
	case src == polystrataDefaultSourceURL || strings.Contains(src, polystrataPinnedCommit):
		return polystrataPinnedTag
	case strings.Contains(src, polystrataLegacyPinnedCommit):
		return polystrataLegacyPinnedTag
	}
	m := polystrataArchiveTagPattern.FindStringSubmatch(src)
	if len(m) < 2 {
		return ""
	}
	tag := strings.TrimSpace(m[1])
	if _, ok := parseSemverVersion(tag); ok {
		return tag
	}
	return ""
}
