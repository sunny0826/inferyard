package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/catalog"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"io"
	"os"
	"strings"
	"sync"
)

var (
	liveCatalogMu       sync.RWMutex
	liveCatalogSnapshot *inferyard.ModelCatalogSnapshot
	repoCatalogOnce     sync.Once
	repoCatalogRaw      *catalog.RawCatalog
	repoEvidenceRaw     map[string][]catalog.RawEvidence
)

func SetLiveModelCatalogSnapshot(snap *inferyard.ModelCatalogSnapshot) {
	liveCatalogMu.Lock()
	if snap == nil {
		liveCatalogSnapshot = nil
	} else {
		cp := *snap
		liveCatalogSnapshot = &cp
	}
	bumpLiveCatalogGen()
	liveCatalogMu.Unlock()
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

func loadRepoModelsOnce() (*catalog.RawCatalog, map[string][]catalog.RawEvidence) {
	repoCatalogOnce.Do(func() {
		dir := catalog.FindRepoModelsDir()
		if dir == "" {
			return
		}
		doc, evMap, err := catalog.LoadFromDir(dir)
		if err != nil {
			return
		}
		repoCatalogRaw = doc
		repoEvidenceRaw = evMap
	})
	return repoCatalogRaw, repoEvidenceRaw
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

func catalogEntryFromRepoArtifact(fam catalog.RawModel, art catalog.RawArtifact, locale string) (CatalogEntry, bool) {
	urlStr, mirrorLabel, mirrorURL, homepage := catalog.ArtifactURLs(art)
	if urlStr == "" && art.Format != "strata_pack" {
		return CatalogEntry{}, false
	}
	var prof catalog.RawProfile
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
		Quantization: art.Quantization, RecommendedContext: prof.EffectiveRecommendedContext(), MinRAMBytes: prof.MinRAMBytes,
		Bytes: art.DownloadBytes, HomepageURL: homepage, Summary: art.Summary.ForLocale(locale),
		URL: urlStr, MirrorLabel: mirrorLabel, MirrorURL: mirrorURL, SHA256: art.SHA256,
		Revision: rev, Platform: art.Platform, PolystrataFamily: psFam, PolystrataModel: psModel, Note: note,
	}, true
}

func catalogEntriesFromRepo(repo *catalog.RawCatalog, locale string) []CatalogEntry {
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

func decodeHardwareJSONObject(raw json.RawMessage) (map[string]any, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, false
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil || doc == nil {
		return nil, false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, false
	}
	return doc, true
}

// CatalogCacheFingerprint returns the current refreshed catalog.bundle.json fingerprint, or "".
func CatalogCacheFingerprint() string {
	return catalog.CachedBundleFingerprint()
}

// EvaluateBundledModelCatalog evaluates the bundled root models/ catalog in pure Go when
// hardwareJSON is a valid JSON object, models/catalog.json is readable, and no user-refreshed
// catalog.bundle.json cache overrides the bundled catalog.
func EvaluateBundledModelCatalog(hardwareJSON json.RawMessage) (inferyard.ModelCatalogSnapshot, bool) {
	if catalog.HasCachedBundle() {
		return inferyard.ModelCatalogSnapshot{}, false
	}
	doc, ok := decodeHardwareJSONObject(hardwareJSON)
	if !ok {
		return inferyard.ModelCatalogSnapshot{}, false
	}
	repo, evMap := loadRepoModelsOnce()
	if repo == nil {
		return inferyard.ModelCatalogSnapshot{}, false
	}
	hw := catalog.ExtractHardwareProfileFromMap(doc)
	snap := catalog.RecommendCatalog(repo, evMap, hw, catalog.RecommendOptions{SourceKind: "bundled"})
	return convertCatalogSnapshot(snap), true
}

func (s *Service) ModelCatalogForHardware(ctx context.Context, hardwareJSON json.RawMessage) (inferyard.ModelCatalogSnapshot, *ApiError) {
	if snap, ok := EvaluateBundledModelCatalog(hardwareJSON); ok {
		return snap, nil
	}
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
