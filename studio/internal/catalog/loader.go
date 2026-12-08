package catalog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FindRepoModelsDir walks up from the current working directory looking for models/catalog.json.
func FindRepoModelsDir() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for i := 0; i < 8; i++ {
		cand := filepath.Join(dir, "models", "catalog.json")
		if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() {
			return filepath.Join(dir, "models")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

// LoadFromDir loads catalog.json and evidence/*.json from modelsDir.
func LoadFromDir(modelsDir string) (*RawCatalog, map[string][]RawEvidence, error) {
	catalogPath := filepath.Join(modelsDir, "catalog.json")
	raw, err := os.ReadFile(catalogPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read model catalog %s: %w", catalogPath, err)
	}
	var doc RawCatalog
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, fmt.Errorf("parse model catalog %s: %w", catalogPath, err)
	}
	doc.SourceKind = "dir"
	evMap, err := LoadEvidenceMap(filepath.Join(modelsDir, "evidence"))
	if err != nil {
		return nil, nil, err
	}
	return &doc, evMap, nil
}

// LoadEvidenceMap loads all *.json evidence files from evidenceDir (missing dir yields empty map).
func LoadEvidenceMap(evidenceDir string) (map[string][]RawEvidence, error) {
	evMap := map[string][]RawEvidence{}
	entries, err := os.ReadDir(evidenceDir)
	if err != nil {
		if os.IsNotExist(err) {
			return evMap, nil
		}
		return nil, fmt.Errorf("read evidence dir %s: %w", evidenceDir, err)
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(evidenceDir, ent.Name()))
		if readErr != nil {
			return nil, fmt.Errorf("read evidence file %s: %w", ent.Name(), readErr)
		}
		var doc RawEvidenceDoc
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse evidence file %s: %w", ent.Name(), err)
		}
		if doc.ArtifactID != "" && doc.Entries != nil {
			evMap[doc.ArtifactID] = doc.Entries
		}
	}
	return evMap, nil
}

// IsValidEvidenceEntry matches loader.py:_is_valid_evidence_entry.
func IsValidEvidenceEntry(ev RawEvidence) bool {
	return ev.Passed != nil && ev.Total != nil && *ev.Total > 0 && ev.SpeedTPS != nil && *ev.SpeedTPS > 0
}

func buildSourceURL(src *RawSource, host, seg, homepagePrefix string) (string, string) {
	if src == nil || src.Repo == "" || src.Revision == "" {
		return "", ""
	}
	suffix := ""
	if src.Path != "" {
		suffix = "/" + src.Path
	}
	return "https://" + host + "/" + src.Repo + seg + src.Revision + suffix,
		"https://" + host + "/" + homepagePrefix + src.Repo
}

// ArtifactURLs builds pinned HuggingFace/ModelScope URLs matching loader.py:artifact_urls.
func ArtifactURLs(art RawArtifact) (urlStr, mirrorLabel, mirrorURL, homepage string) {
	seg := "/blob/"
	if art.Format == "directory" {
		seg = "/tree/"
	}
	hfURL, hfHome := buildSourceURL(art.Sources.HF, "huggingface.co", seg, "")
	msURL, msHome := buildSourceURL(art.Sources.ModelScope, "modelscope.cn", seg, "models/")
	homepage = hfHome
	if homepage == "" {
		homepage = msHome
	}
	if homepage == "" && art.Sources.Polystrata != nil && art.Sources.Polystrata.GGUFSources != nil {
		gguf := art.Sources.Polystrata.GGUFSources
		if gguf.HuggingFaceRepo != "" {
			homepage = "https://huggingface.co/" + gguf.HuggingFaceRepo
		} else if gguf.ModelScopeRepo != "" {
			homepage = "https://modelscope.cn/models/" + gguf.ModelScopeRepo
		}
	}
	if msURL != "" {
		mirrorLabel = "ModelScope"
	}
	return hfURL, mirrorLabel, msURL, homepage
}
