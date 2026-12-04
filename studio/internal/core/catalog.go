package core

import (
	"inferyard/studio/internal/l10n"
	"runtime"
	"strings"
)

type CatalogKind string

const (
	CatalogEngine CatalogKind = "engine"
	CatalogModel  CatalogKind = "model"
)

type CatalogRuntimeArchive struct {
	URL    string
	Bytes  int64
	SHA256 string
}

type CatalogEntry struct {
	ID                 string
	Kind               CatalogKind
	Format             string
	Title              string
	Family             string
	Publisher          string
	Architecture       string
	Parameters         string
	Quantization       string
	RecommendedContext int64
	MinRAMBytes        int64
	HomepageURL        string
	Summary            string
	URL                string
	MirrorLabel        string
	MirrorURL          string
	Bytes              int64
	SHA256             string
	Profile            string
	RuntimeURL         string
	RuntimeBytes       int64
	RuntimeSHA256      string
	RuntimeArchives    []CatalogRuntimeArchive
	Revision           string
	Platform           string
	PolystrataFamily   string
	PolystrataModel    string
	Reason             string
	Note               string
}

func (e CatalogEntry) AllRuntimeArchives() []CatalogRuntimeArchive {
	if len(e.RuntimeArchives) > 0 {
		out := make([]CatalogRuntimeArchive, len(e.RuntimeArchives))
		copy(out, e.RuntimeArchives)
		return out
	}
	if e.RuntimeURL != "" {
		return []CatalogRuntimeArchive{{
			URL:    e.RuntimeURL,
			Bytes:  e.RuntimeBytes,
			SHA256: e.RuntimeSHA256,
		}}
	}
	return nil
}

func (e CatalogEntry) Downloadable() bool {
	if e.Reason != "" {
		return false
	}
	switch e.Kind {
	case CatalogEngine:
		return isSupportedCatalogEngineArchive(e.URL) && validEngineSource(e.URL)
	case CatalogModel:
		if e.Format == "strata_pack" {
			return strings.TrimSpace(e.PolystrataFamily) != "" && strings.TrimSpace(e.PolystrataModel) != ""
		}
		return validSource(e.URL) || (e.Format == "directory" && validDirectorySource(e.URL))
	}
	return false
}

func isLlamaArchive(source string) bool {
	lower := strings.ToLower(source)
	return strings.Contains(lower, "/llama.cpp/releases/") && isEngineArchive(lower)
}

func isSupportedCatalogEngineArchive(source string) bool {
	lower := strings.ToLower(source)
	return (strings.Contains(lower, "/llama.cpp/releases/") || strings.Contains(lower, "/kvmem/kvmem/releases/")) && isEngineArchive(lower)
}

const (
	catalogEngineBase               = "https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12232-f702476/"
	catalogEngineWindowsBase        = "https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b10743-adfffbe/"
	catalogEngineUpstreamB12973Base = "https://github.com/ggml-org/llama.cpp/releases/download/b12973/"
)

func (e CatalogEntry) RunsOnCurrentPlatform() bool {
	return e.Platform == "any" || e.Platform == CurrentPlatform()
}

func CatalogForPlatform(platform string) []CatalogEntry {
	var entries []CatalogEntry
	for _, entry := range catalogEntries() {
		if entry.Platform == "any" || entry.Platform == platform {
			entries = append(entries, entry)
		}
	}
	return entries
}

func Catalog() []CatalogEntry {
	return catalogEntries()
}

func CatalogEntryByID(id string) (CatalogEntry, bool) {
	for _, entry := range catalogEntries() {
		if entry.ID == id {
			return entry, true
		}
	}
	return CatalogEntry{}, false
}

func CatalogEntryByURL(url string) (CatalogEntry, bool) {
	if url == "" {
		return CatalogEntry{}, false
	}
	for _, entry := range catalogEntries() {
		if entry.URL == url || (entry.MirrorURL != "" && entry.MirrorURL == url) {
			return entry, true
		}
	}
	return CatalogEntry{}, false
}

func CatalogEngineForPlatform(goos, goarch string) string {
	wanted := goos + "/" + goarch
	for _, entry := range catalogEntries() {
		if entry.Kind != CatalogEngine || !entry.Downloadable() {
			continue
		}
		if entry.Family != "" && entry.Family != "llama-cpp" {
			continue
		}
		if entry.Platform == wanted {
			return entry.ID
		}
	}
	return ""
}

func CatalogEngineForCurrentPlatform() string {
	return CatalogEngineForPlatform(runtime.GOOS, runtime.GOARCH)
}

func CurrentPlatform() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}

func PlatformLabel(platform string) string {
	if platform == "any" {
		return l10n.TR("core.catalog.platform.any")
	}
	parts := strings.SplitN(platform, "/", 2)
	if len(parts) != 2 {
		return platform
	}
	labels := map[string]string{
		"darwin":  "macOS",
		"linux":   "Linux",
		"windows": "Windows",
	}
	name, ok := labels[parts[0]]
	if !ok {
		name = parts[0]
	}
	arch := parts[1]
	if arch == "amd64" {
		arch = "x64"
	}
	return name + " " + arch
}

func (e CatalogEntry) DisplayName() string {
	if e.SharesTitle() {
		return e.Title + " · " + PlatformLabel(e.Platform)
	}
	return e.Title
}

func (e CatalogEntry) SharesTitle() bool {
	count := 0
	for _, other := range catalogEntries() {
		if other.Kind == e.Kind && other.Title == e.Title {
			count++
		}
	}
	return count > 1
}

func DefaultModelURL() string {
	for _, id := range []string{"model-qwen3-0.6b-q8", "model-smollm2-135m"} {
		if entry, ok := CatalogEntryByID(id); ok && entry.Downloadable() {
			return entry.URL
		}
	}
	return ""
}

func DefaultEngineURL() string {
	id := CatalogEngineForCurrentPlatform()
	if id == "" {
		return ""
	}
	entry, _ := CatalogEntryByID(id)
	return entry.URL
}
