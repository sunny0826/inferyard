package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

func skipEngineBinaryScanDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch strings.ToLower(name) {
	case "venv", "site-packages", "__pycache__", "node_modules", "cmakefiles", "docs":
		return true
	default:
		return false
	}
}

func scanEngineBinaries(roots ...string) []registryEntry {
	entries := []registryEntry{}
	seen := map[string]bool{}
	for _, root := range roots {
		if root == "" {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return nil
			}
			if rel != "." && d.IsDir() && skipEngineBinaryScanDir(d.Name()) {
				return filepath.SkipDir
			}
			if strings.Count(rel, string(filepath.Separator)) > 4 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			name := strings.ToLower(d.Name())
			if d.IsDir() || (name != "llama-server" && name != "llama-server.exe") {
				return nil
			}
			info, err := d.Info()
			if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode()&0111 == 0) {
				return nil
			}
			identity, err := canonical(path)
			if err != nil || seen[identity] {
				return nil
			}
			seen[identity] = true
			entries = append(entries, registryEntry{
				path:        identity,
				source:      root,
				receipt:     engineReceipt(identity),
				displayName: engineReadableName(identity, "", ""),
				modified:    info.ModTime(),
			})
			return nil
		})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].modified.After(entries[j].modified) })
	return entries
}

func engineReadableName(enginePath, folder, sourceURL string) string {
	dir := filepath.Dir(enginePath)
	var mode, release, prepareOut, prepareURL string
	for _, root := range []string{dir, filepath.Dir(dir)} {
		if raw, err := os.ReadFile(filepath.Join(root, "runtime-receipt.json")); err == nil {
			var doc struct {
				Mode          string `json:"mode"`
				EngineRelease string `json:"engine_release"`
			}
			if json.Unmarshal(raw, &doc) == nil && (doc.Mode != "" || doc.EngineRelease != "") {
				mode, release = doc.Mode, doc.EngineRelease
				if folder == "" {
					folder = filepath.Base(root)
				}
			}
		}
		if raw, err := os.ReadFile(filepath.Join(root, "engine-prepare.json")); err == nil {
			var doc struct {
				SourceURL string `json:"source_url"`
				Out       string `json:"out"`
			}
			if json.Unmarshal(raw, &doc) == nil && (doc.SourceURL != "" || doc.Out != "") {
				prepareURL, prepareOut = doc.SourceURL, doc.Out
				if folder == "" {
					if prepareOut != "" {
						folder = filepath.Base(prepareOut)
					} else {
						folder = filepath.Base(root)
					}
				}
			}
		}
	}
	if sourceURL == "" {
		sourceURL = prepareURL
	}
	if folder == "" && sourceURL == "" {
		return ""
	}
	entry, inCatalog := CatalogEntryByURL(sourceURL)
	prefix := folder
	if prefix == "" || prefix == "engine" {
		switch {
		case release != "":
			prefix = release
		case inCatalog && entry.Revision != "":
			prefix = entry.Revision
		case sourceURL != "":
			prefix = SuggestDownloadSlug("engine", sourceURL)
		}
	}
	if prefix == "" {
		return ""
	}
	bin := filepath.Base(enginePath)
	cuda := strings.EqualFold(mode, "cuda") || (inCatalog && len(entry.AllRuntimeArchives()) > 0)
	if label, ok := llamaCppReadableLabel(prefix); ok {
		prefix = label
		if strings.EqualFold(strings.TrimSuffix(bin, ".exe"), "llama-server") {
			bin = ""
		}
	}
	parts := []string{prefix}
	if cuda {
		parts = append(parts, "CUDA")
	}
	if bin != "" {
		parts = append(parts, bin)
	}
	return strings.Join(parts, " · ")
}

var llamaCppBuildPattern = regexp.MustCompile(`^(?:llama-cpp-|llama-)?(?:upstream-)?(prism-)?(b\d+|v\d+(?:\.\d+)*)(?:-[0-9a-f]{7,40})?(?:-\d+)?$`)

// llamaCppReadableLabel unifies llama.cpp release folders (upstream and PrismML
// fork) into "llama.cpp · [PrismML ·] <build>"; ok is false for other names.
func llamaCppReadableLabel(folder string) (string, bool) {
	m := llamaCppBuildPattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(folder)))
	if m == nil {
		return "", false
	}
	if m[1] != "" {
		return "llama.cpp · PrismML · " + m[2], true
	}
	return "llama.cpp · " + m[2], true
}

func engineReceipt(enginePath string) string {
	dir := filepath.Dir(enginePath)
	for _, root := range []string{dir, filepath.Dir(dir)} {
		receipt := filepath.Join(root, "runtime-receipt.json")
		info, err := os.Stat(receipt)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if resolved, err := canonical(receipt); err == nil {
			return resolved
		}
	}
	return ""
}

func nameEntries(entries []registryEntry, engine bool) {
	counts := map[string]int{}
	for i := range entries {
		e := &entries[i]
		name := filepath.Base(e.path)
		if e.displayName != "" {
			name = e.displayName
		}
		if engine {
			name = filepath.Base(filepath.Dir(e.path)) + " · " + filepath.Base(e.path)
			if e.installation != "" {
				name = e.family + " · " + filepath.Base(e.installation)
			}
			if e.displayName != "" {
				name = e.displayName
			}
		}
		counts[name]++
		if engine {
			kind, family := "legacy_binary", "llama-cpp"
			if e.installation != "" {
				kind, family = "local_installation", e.family
			}
			e.engine = EngineAsset{Name: name, Source: e.source, Kind: kind, Family: family}
		} else {
			e.model.Name = name
		}
	}
	labels := make([]string, len(entries))
	duplicates := map[string]int{}
	for i, e := range entries {
		name := e.model.Name
		if engine {
			name = e.engine.Name
		}
		if counts[name] > 1 {
			name += " · " + e.source
		}
		labels[i] = name
		duplicates[name]++
	}
	for i := range entries {
		name := labels[i]
		if duplicates[name] > 1 {
			identity := sha256.Sum256([]byte(entries[i].path))
			name += fmt.Sprintf(" · %x", identity[:6])
		}
		if engine {
			entries[i].engine.Name = name
		} else {
			entries[i].model.Name = name
		}
	}
}

// RegistryAndEvidence computes both Registry and ModelBenchmarkEvidence from a
// single shared registryData scan, avoiding duplicate directory walks during refreshes.
func (s *Service) RegistryAndEvidence(summaries []ReportSummary, history RunHistoryResponse) (Registry, map[string]ModelEvidenceSummary) {
	data := s.registry()
	return s.buildRegistryFromData(data), s.modelBenchmarkEvidenceFromData(summaries, history, data)
}
