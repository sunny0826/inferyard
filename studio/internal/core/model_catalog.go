package core

import (
	"context"
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type rawRepoCatalog struct {
	Models []rawRepoModelFamily `json:"models"`
}

type rawRepoModelFamily struct {
	ID           string                  `json:"id"`
	Title        string                  `json:"title"`
	Publisher    string                  `json:"publisher"`
	Architecture string                  `json:"architecture"`
	Params       string                  `json:"params"`
	License      string                  `json:"license"`
	MaxContext   int64                   `json:"max_context"`
	Intents      []string                `json:"intents"`
	Capabilities []string                `json:"capabilities"`
	FeaturedRank int                     `json:"featured_rank"`
	Status       string                  `json:"status"`
	Summary      inferyard.LocalizedText `json:"summary"`
	Artifacts    []rawRepoArtifact       `json:"artifacts"`
}

type rawRepoSource struct {
	Repo     string `json:"repo"`
	Revision string `json:"revision"`
	Path     string `json:"path"`
}

type rawRepoPolystrata struct {
	Family     string `json:"family"`
	Size       string `json:"size"`
	EngineCore string `json:"engine_core"`
}

type rawRepoSources struct {
	HF         *rawRepoSource     `json:"hf"`
	ModelScope *rawRepoSource     `json:"modelscope"`
	Polystrata *rawRepoPolystrata `json:"polystrata"`
}

type rawRepoProfile struct {
	Engine             string              `json:"engine"`
	Platforms          map[string][]string `json:"platforms"`
	MinRAMBytes        int64               `json:"min_ram_bytes"`
	MinDiskBytes       int64               `json:"min_disk_bytes"`
	MinVRAMBytes       int64               `json:"min_vram_bytes"`
	EstimatedMemBytes  int64               `json:"estimated_mem_bytes"`
	RecommendedContext int64               `json:"recommended_context"`
	RecommendedArgs    []string            `json:"recommended_args"`
	QualityRank        int                 `json:"quality_rank"`
}

type rawRepoArtifact struct {
	ID            string                   `json:"id"`
	Title         inferyard.LocalizedText  `json:"title"`
	Summary       inferyard.LocalizedText  `json:"summary"`
	Note          *inferyard.LocalizedText `json:"note"`
	Format        string                   `json:"format"`
	Quantization  string                   `json:"quantization"`
	Publisher     string                   `json:"publisher"`
	Platform      string                   `json:"platform"`
	DownloadBytes int64                    `json:"download_bytes"`
	SHA256        string                   `json:"sha256"`
	Sources       rawRepoSources           `json:"sources"`
	Profiles      []rawRepoProfile         `json:"profiles"`
}

type rawRepoEvidenceDoc struct {
	ArtifactID string                           `json:"artifact_id"`
	Entries    []inferyard.ModelCatalogEvidence `json:"entries"`
}

var (
	liveCatalogMu       sync.RWMutex
	liveCatalogSnapshot *inferyard.ModelCatalogSnapshot
	repoCatalogOnce     sync.Once
	repoCatalogRaw      *rawRepoCatalog
	repoEvidenceRaw     map[string][]inferyard.ModelCatalogEvidence
)

func SetLiveModelCatalogSnapshot(snap *inferyard.ModelCatalogSnapshot) {
	liveCatalogMu.Lock()
	defer liveCatalogMu.Unlock()
	if snap == nil {
		liveCatalogSnapshot = nil
		return
	}
	cp := *snap
	liveCatalogSnapshot = &cp
}

func LiveModelCatalogSnapshot() *inferyard.ModelCatalogSnapshot {
	liveCatalogMu.RLock()
	defer liveCatalogMu.RUnlock()
	if liveCatalogSnapshot == nil {
		return nil
	}
	cp := *liveCatalogSnapshot
	return &cp
}

func findRepoModelsDir() string {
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

func loadRepoModelsOnce() (*rawRepoCatalog, map[string][]inferyard.ModelCatalogEvidence) {
	repoCatalogOnce.Do(func() {
		dir := findRepoModelsDir()
		if dir == "" {
			return
		}
		raw, err := os.ReadFile(filepath.Join(dir, "catalog.json"))
		if err != nil {
			return
		}
		var doc rawRepoCatalog
		if json.Unmarshal(raw, &doc) != nil {
			return
		}
		evMap := map[string][]inferyard.ModelCatalogEvidence{}
		if entries, readErr := os.ReadDir(filepath.Join(dir, "evidence")); readErr == nil {
			for _, ent := range entries {
				if !strings.HasSuffix(ent.Name(), ".json") {
					continue
				}
				b, fErr := os.ReadFile(filepath.Join(dir, "evidence", ent.Name()))
				if fErr != nil {
					continue
				}
				var evDoc rawRepoEvidenceDoc
				if json.Unmarshal(b, &evDoc) == nil && evDoc.ArtifactID != "" {
					evMap[evDoc.ArtifactID] = evDoc.Entries
				}
			}
		}
		repoCatalogRaw = &doc
		repoEvidenceRaw = evMap
	})
	return repoCatalogRaw, repoEvidenceRaw
}

func buildRepoArtifactURLs(art rawRepoArtifact) (urlStr, mirrorLabel, mirrorURL, homepage string) {
	seg := "/blob/"
	if art.Format == "directory" {
		seg = "/tree/"
	}
	if art.Sources.HF != nil && art.Sources.HF.Repo != "" && art.Sources.HF.Revision != "" {
		suffix := ""
		if art.Sources.HF.Path != "" {
			suffix = "/" + art.Sources.HF.Path
		}
		urlStr = "https://huggingface.co/" + art.Sources.HF.Repo + seg + art.Sources.HF.Revision + suffix
		homepage = "https://huggingface.co/" + art.Sources.HF.Repo
	}
	if art.Sources.ModelScope != nil && art.Sources.ModelScope.Repo != "" && art.Sources.ModelScope.Revision != "" {
		suffix := ""
		if art.Sources.ModelScope.Path != "" {
			suffix = "/" + art.Sources.ModelScope.Path
		}
		mirrorLabel = "ModelScope"
		mirrorURL = "https://modelscope.cn/" + art.Sources.ModelScope.Repo + seg + art.Sources.ModelScope.Revision + suffix
		if homepage == "" {
			homepage = "https://modelscope.cn/models/" + art.Sources.ModelScope.Repo
		}
	}
	return
}

func CatalogEntryFromVariant(fam inferyard.ModelCatalogFamily, v inferyard.ModelCatalogVariant, locale string) CatalogEntry {
	note := ""
	if v.Note != nil {
		note = v.Note.ForLocale(locale)
	}
	rev := ""
	if idx := strings.Index(v.URL, "/blob/"); idx >= 0 {
		rev, _, _ = strings.Cut(v.URL[idx+len("/blob/"):], "/")
	} else if idx := strings.Index(v.URL, "/tree/"); idx >= 0 {
		rev, _, _ = strings.Cut(v.URL[idx+len("/tree/"):], "/")
	}
	family := v.Engine
	homepage := v.HomepageURL
	if v.Format == "strata_pack" {
		family = "polystrata"
		if homepage == "" {
			homepage = "https://github.com/simplexai-labs/PolyStrata"
		}
	}
	return CatalogEntry{
		ID: v.ID, Kind: CatalogModel, Format: v.Format, Title: v.Title.ForLocale(locale),
		Family: family, Publisher: v.Publisher, Architecture: fam.Architecture, Parameters: fam.Params,
		Quantization: v.Quantization, RecommendedContext: v.RecommendedContext, MinRAMBytes: v.Fit.MemUsedBytes,
		Bytes: v.DownloadBytes, HomepageURL: homepage, Summary: v.Summary.ForLocale(locale),
		URL: v.URL, MirrorLabel: v.MirrorLabel, MirrorURL: v.MirrorURL, SHA256: v.SHA256,
		Revision: rev, Platform: v.Platform, PolystrataFamily: v.PolystrataFamily,
		PolystrataModel: v.PolystrataModel, Note: note,
	}
}

func catalogEntriesFromSnapshot(snap *inferyard.ModelCatalogSnapshot, locale string) []CatalogEntry {
	var out []CatalogEntry
	for _, fam := range snap.Families {
		for _, v := range fam.Variants {
			if v.URL == "" && v.Format != "strata_pack" {
				continue
			}
			out = append(out, CatalogEntryFromVariant(fam, v, locale))
		}
	}
	return out
}

func catalogEntryFromRepoArtifact(fam rawRepoModelFamily, art rawRepoArtifact, locale string) (CatalogEntry, bool) {
	urlStr, mirrorLabel, mirrorURL, homepage := buildRepoArtifactURLs(art)
	if urlStr == "" && art.Format != "strata_pack" {
		return CatalogEntry{}, false
	}
	var prof rawRepoProfile
	if len(art.Profiles) > 0 {
		prof = art.Profiles[0]
	}
	note := ""
	if art.Note != nil {
		note = art.Note.ForLocale(locale)
	}
	psFam, psModel, rev := "", "", ""
	if art.Sources.Polystrata != nil {
		psFam, psModel = art.Sources.Polystrata.Family, art.Sources.Polystrata.Size
	}
	if art.Sources.HF != nil {
		rev = art.Sources.HF.Revision
	}
	family := prof.Engine
	if art.Format == "strata_pack" {
		family = "polystrata"
		if homepage == "" {
			homepage = "https://github.com/simplexai-labs/PolyStrata"
		}
	}
	return CatalogEntry{
		ID: art.ID, Kind: CatalogModel, Format: art.Format, Title: art.Title.ForLocale(locale),
		Family: family, Publisher: art.Publisher, Architecture: fam.Architecture, Parameters: fam.Params,
		Quantization: art.Quantization, RecommendedContext: prof.RecommendedContext, MinRAMBytes: prof.MinRAMBytes,
		Bytes: art.DownloadBytes, HomepageURL: homepage, Summary: art.Summary.ForLocale(locale),
		URL: urlStr, MirrorLabel: mirrorLabel, MirrorURL: mirrorURL, SHA256: art.SHA256,
		Revision: rev, Platform: art.Platform, PolystrataFamily: psFam, PolystrataModel: psModel, Note: note,
	}, true
}

func catalogEntriesFromRepo(repo *rawRepoCatalog, locale string) []CatalogEntry {
	var out []CatalogEntry
	for _, fam := range repo.Models {
		for _, art := range fam.Artifacts {
			if entry, ok := catalogEntryFromRepoArtifact(fam, art, locale); ok {
				out = append(out, entry)
			}
		}
	}
	return out
}

func unifiedModelCatalogEntries() []CatalogEntry {
	locale := l10n.CurrentLocale()
	if snap := LiveModelCatalogSnapshot(); snap != nil && len(snap.Families) > 0 {
		if out := catalogEntriesFromSnapshot(snap, locale); len(out) > 0 {
			return out
		}
	}
	repo, _ := loadRepoModelsOnce()
	if repo == nil {
		return nil
	}
	return catalogEntriesFromRepo(repo, locale)
}

func (s *Service) ModelCatalogForHardware(ctx context.Context, hardwareJSON json.RawMessage) (inferyard.ModelCatalogSnapshot, *ApiError) {
	p := s.probe(s.userSettings())
	if p.Status != "ok" {
		return inferyard.ModelCatalogSnapshot{}, cliProbeError(p)
	}
	args := []string{"catalog", "recommend"}
	if len(hardwareJSON) > 0 {
		tmp, err := os.CreateTemp("", "inferyard-hw-*.json")
		if err != nil {
			return inferyard.ModelCatalogSnapshot{}, &ApiError{Code: "io_error", Message: err.Error()}
		}
		tmpPath := tmp.Name()
		defer os.Remove(tmpPath)
		_, writeErr := tmp.Write(hardwareJSON)
		_ = tmp.Close()
		if writeErr != nil {
			return inferyard.ModelCatalogSnapshot{}, &ApiError{Code: "io_error", Message: writeErr.Error()}
		}
		args = append(args, "--hardware-json", tmpPath)
	}
	res, err := s.exec(ctx, str(p.Path), args...)
	if err != nil {
		return inferyard.ModelCatalogSnapshot{}, &ApiError{Code: "cli_exec_failed", Message: err.Error()}
	}
	snap, parseErr := inferyard.ParseModelCatalogRecommendation(res.Stdout)
	if parseErr != nil {
		return inferyard.ModelCatalogSnapshot{}, &ApiError{Code: "invalid_catalog_response", Message: fmt.Sprintf("%v", parseErr)}
	}
	if len(hardwareJSON) == 0 {
		SetLiveModelCatalogSnapshot(&snap)
	}
	return snap, nil
}
