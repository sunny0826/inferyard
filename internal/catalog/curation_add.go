package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"inferyard/internal/evidence"
)

// CatalogAddOptions configures AddCatalogEntry, matching catalog/curation.py:CatalogAddOptions.
type CatalogAddOptions struct {
	ArtifactID            string
	Title                 string
	Engine                string
	Quantization          string
	SummaryEN             string
	SummaryZH             string
	TokenEnv              string
	ProxyOrigin           string
	MirrorSourceURL       string
	NoMirrorProbe         bool
	Timeout               time.Duration
	HFEndpoint            string
	ModelScopeEndpoint    string
	HTTPClient            *http.Client
	Resolver              ModelURLResolver
}

// PreferredSource identifies the preferred download source selected by AddCatalogEntry.
type PreferredSource struct {
	Platform    string `json:"platform"`
	PinnedURL   string `json:"pinned_url"`
	DownloadURL string `json:"download_url"`
}

// CatalogAddResult mirrors the return payload of catalog/curation.py:add_catalog_entry.
type CatalogAddResult struct {
	Status          string          `json:"status"`
	FamilyID        string          `json:"family_id"`
	ArtifactID      string          `json:"artifact_id"`
	Resolved        map[string]any  `json:"resolved"`
	MirrorResolved  map[string]any  `json:"mirror_resolved"`
	MirrorProbe     map[string]any  `json:"mirror_probe"`
	PreferredSource PreferredSource `json:"preferred_source"`
}

func sourceEntryFromResolved(resolved map[string]any) (string, string, map[string]any) {
	repo := asString(resolved["repository"])
	rev := asString(resolved["revision"])
	srcKey := "hf"
	if asString(resolved["platform"]) == "modelscope" {
		srcKey = "modelscope"
	}
	srcObj := map[string]any{"repo": repo, "revision": rev}
	if relPath := asString(resolved["path"]); relPath != "" {
		srcObj["path"] = relPath
	}
	return srcKey, repo, srcObj
}

func buildCurationSourceMap(resolved, mirrorResolved map[string]any) (string, map[string]any, error) {
	primaryKey, primaryRepo, primaryObj := sourceEntryFromResolved(resolved)
	sources := map[string]map[string]any{primaryKey: primaryObj}
	if mirrorResolved != nil {
		mirrorKey, _, mirrorObj := sourceEntryFromResolved(mirrorResolved)
		if mirrorKey == primaryKey {
			return "", nil, &evidence.ContractError{
				Field:  "catalog_add",
				Reason: "mirror source must use the complementary platform (hf vs modelscope)",
			}
		}
		sources[mirrorKey] = mirrorObj
	}
	ordered := map[string]any{}
	for _, key := range []string{"hf", "modelscope"} {
		if src, ok := sources[key]; ok {
			ordered[key] = src
		}
	}
	hfRepo := ""
	if hfSrc, ok := sources["hf"]; ok {
		hfRepo = asString(hfSrc["repo"])
	}
	if hfRepo != "" {
		return hfRepo, ordered, nil
	}
	return primaryRepo, ordered, nil
}

func defaultCurationArtifactID(modelID string, opts CatalogAddOptions) string {
	if opts.ArtifactID != "" {
		return opts.ArtifactID
	}
	engine := opts.Engine
	if engine == "" {
		engine = "llama-cpp"
	}
	tail := opts.Quantization
	if tail == "" {
		tail = engine
	}
	slugModel := curationSlugRE.ReplaceAllString(strings.ToLower(modelID), "-")
	slugTail := curationSlugRE.ReplaceAllString(strings.ToLower(tail), "-")
	return fmt.Sprintf("model-%s-%s", slugModel, slugTail)
}

func normalizeCurationEngine(engine string) (string, bool) {
	if engine == "" {
		engine = "llama-cpp"
	}
	if engine == "vllm-metal" {
		return "vllm", true
	}
	return engine, engine == "mlx-lm" || engine == "omlx"
}

// BuildNewCatalogArtifact builds the L1 catalog artifact map from resolved primary and optional mirror payloads,
// matching catalog/curation.py:_build_new_artifact.
func BuildNewCatalogArtifact(
	resolved map[string]any,
	modelID string,
	opts CatalogAddOptions,
	mirrorResolved map[string]any,
) (map[string]any, error) {
	repo, sources, err := buildCurationSourceMap(resolved, mirrorResolved)
	if err != nil {
		return nil, err
	}
	kind := ResolvedKind(resolved)
	var sizeBytes int64
	if p := optInt64(resolved["bytes"]); p != nil && *p > 0 {
		sizeBytes = *p
	} else if mirrorResolved != nil {
		if m := optInt64(mirrorResolved["bytes"]); m != nil && *m > 0 {
			sizeBytes = *m
		}
	}
	disp := opts.Title
	if disp == "" {
		disp = modelID
	}
	estMem := int64(4) * GiB
	if sizeBytes > 0 {
		estMem = EstimateMemoryBytes(sizeBytes)
	}
	catalogEngine, isAppleOnly := normalizeCurationEngine(opts.Engine)
	profile := map[string]any{
		"engine":              catalogEngine,
		"min_ram_bytes":       max(estMem, 2*GiB),
		"min_disk_bytes":      DefaultMinDiskBytes(sizeBytes),
		"estimated_mem_bytes": estMem,
		"recommended_context": int64(8192),
		"quality_rank":        50,
	}
	if isAppleOnly {
		profile["platforms"] = map[string][]string{"Darwin": {"metal"}}
	}
	sumEN := opts.SummaryEN
	if sumEN == "" {
		sumEN = fmt.Sprintf("%s (L1 listed, pending benchmark verification).", disp)
	}
	sumZH := opts.SummaryZH
	if sumZH == "" {
		sumZH = fmt.Sprintf("%s（L1 新收录，待批量测评验证）。", disp)
	}
	format := "gguf"
	if kind == "gguf" || kind == "directory" || kind == "ninfer" {
		format = kind
	}
	quant := opts.Quantization
	if quant == "" {
		quant = "default"
	}
	publisher := "community"
	if idx := strings.IndexByte(repo, '/'); idx >= 0 {
		publisher = repo[:idx]
	}
	platform := "any"
	if isAppleOnly {
		platform = "darwin/arm64"
	}
	return map[string]any{
		"id":             defaultCurationArtifactID(modelID, opts),
		"title":          map[string]string{"en": disp, "zh-Hans": disp},
		"summary":        map[string]string{"en": sumEN, "zh-Hans": sumZH},
		"format":         format,
		"quantization":   quant,
		"publisher":      publisher,
		"platform":       platform,
		"download_bytes": sizeBytes,
		"sources":        sources,
		"profiles":       []any{profile},
	}, nil
}

func resolveMirrorForAdd(
	ctx context.Context,
	resolved map[string]any,
	opts CatalogAddOptions,
) (map[string]any, map[string]any, error) {
	resolver := opts.Resolver
	if resolver == nil {
		resolver = ResolveModelURL
	}
	if opts.MirrorSourceURL != "" {
		mirror, err := resolver(ctx, ModelResolveRequest{
			URL:                opts.MirrorSourceURL,
			Kind:               "auto",
			Timeout:            opts.Timeout,
			ProxyOrigin:        opts.ProxyOrigin,
			HFEndpoint:         opts.HFEndpoint,
			ModelScopeEndpoint: opts.ModelScopeEndpoint,
			HTTPClient:         opts.HTTPClient,
		})
		if err != nil {
			return nil, nil, err
		}
		if asString(mirror["platform"]) == asString(resolved["platform"]) {
			return nil, nil, &evidence.ContractError{
				Field:  "catalog_add",
				Reason: "mirror source must use the complementary platform (hf vs modelscope)",
			}
		}
		if mismatch := VerifyMirrorEquivalence(resolved, mirror, opts.MirrorSourceURL); mismatch != nil {
			detailJSON, _ := json.Marshal(mismatch)
			return nil, nil, &evidence.ContractError{
				Field:  "catalog_add",
				Reason: fmt.Sprintf("mirror verification failed (%s): %s", asString(mismatch["status"]), string(detailJSON)),
			}
		}
		return mirror, map[string]any{
			"status":      "explicit",
			"checked_url": opts.MirrorSourceURL,
			"pinned_url":  mirror["pinned_url"],
		}, nil
	}
	if opts.NoMirrorProbe {
		return nil, map[string]any{"status": "disabled"}, nil
	}
	return ProbeModelScopeMirror(ctx, resolved, MirrorProbeOptions{
		Timeout:            opts.Timeout,
		ProxyOrigin:        opts.ProxyOrigin,
		ModelScopeEndpoint: opts.ModelScopeEndpoint,
		HTTPClient:         opts.HTTPClient,
		Resolver:           resolver,
	})
}

func selectPreferredSource(resolved, mirrorResolved map[string]any) map[string]any {
	if asString(resolved["platform"]) == "modelscope" {
		return resolved
	}
	if mirrorResolved != nil && asString(mirrorResolved["platform"]) == "modelscope" {
		return mirrorResolved
	}
	return resolved
}

func appendArtifactToCatalogDoc(doc map[string]any, modelID string, newArtifact map[string]any, opts CatalogAddOptions) {
	models, ok := doc["models"].([]any)
	if !ok {
		models = []any{}
	}
	for _, rawFam := range models {
		fam, ok := rawFam.(map[string]any)
		if !ok || asString(fam["id"]) != modelID {
			continue
		}
		if arts, ok := fam["artifacts"].([]any); ok {
			fam["artifacts"] = append(arts, newArtifact)
		}
		doc["models"] = models
		return
	}
	disp := opts.Title
	if disp == "" {
		disp = modelID
	}
	params := opts.Quantization
	if params == "" {
		params = "custom"
	}
	models = append(models, map[string]any{
		"id":            modelID,
		"title":         disp,
		"publisher":     newArtifact["publisher"],
		"architecture":  disp,
		"params":        params,
		"max_context":   32768,
		"intents":       []string{"balanced"},
		"capabilities":  []string{},
		"featured_rank": 50,
		"status":        "active",
		"summary":       newArtifact["summary"],
		"artifacts":     []any{newArtifact},
	})
	doc["models"] = models
}

// AddCatalogEntry resolves a HuggingFace or ModelScope URL (probing ModelScope mirrors by default)
// and atomically appends an L1 pending entry to <modelsDir>/catalog.json,
// matching catalog/curation.py:add_catalog_entry.
func AddCatalogEntry(
	ctx context.Context,
	sourceURL, modelID, modelsDir string,
	opts CatalogAddOptions,
) (CatalogAddResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CatalogAddResult{}, err
	}
	if sourceURL == "" || modelID == "" {
		return CatalogAddResult{}, &evidence.ContractError{
			Field:  "catalog_add",
			Reason: "add requires --source and --model",
		}
	}
	targetDir := modelsDir
	if targetDir == "" {
		targetDir = FindRepoModelsDir()
	}
	if targetDir == "" {
		return CatalogAddResult{}, fmt.Errorf("model catalog directory not found")
	}
	resolver := opts.Resolver
	if resolver == nil {
		resolver = ResolveModelURL
	}
	resolved, err := resolver(ctx, ModelResolveRequest{
		URL:                sourceURL,
		Kind:               "auto",
		TokenEnv:           opts.TokenEnv,
		Timeout:            opts.Timeout,
		ProxyOrigin:        opts.ProxyOrigin,
		HFEndpoint:         opts.HFEndpoint,
		ModelScopeEndpoint: opts.ModelScopeEndpoint,
		HTTPClient:         opts.HTTPClient,
	})
	if err != nil {
		return CatalogAddResult{}, err
	}
	mirrorResolved, mirrorProbe, err := resolveMirrorForAdd(ctx, resolved, opts)
	if err != nil {
		return CatalogAddResult{}, err
	}

	catPath := filepath.Join(targetDir, "catalog.json")
	rawCat, err := os.ReadFile(catPath)
	if err != nil {
		return CatalogAddResult{}, err
	}
	doc, err := decodeJSONObjectUseNumber(rawCat)
	if err != nil {
		return CatalogAddResult{}, fmt.Errorf("parse %s: %w", catPath, err)
	}

	newArtifact, err := BuildNewCatalogArtifact(resolved, modelID, opts, mirrorResolved)
	if err != nil {
		return CatalogAddResult{}, err
	}
	aid := asString(newArtifact["id"])
	if catalogHasArtifact(doc, aid) {
		return CatalogAddResult{}, &evidence.ContractError{
			Field:  "catalog_add",
			Reason: "artifact already exists in catalog: " + aid,
		}
	}
	appendArtifactToCatalogDoc(doc, modelID, newArtifact, opts)

	encoded, err := marshalIndentedJSON(doc)
	if err != nil {
		return CatalogAddResult{}, err
	}
	if err := writeFileAtomic(catPath, encoded); err != nil {
		return CatalogAddResult{}, err
	}

	preferred := selectPreferredSource(resolved, mirrorResolved)
	return CatalogAddResult{
		Status:         "added",
		FamilyID:       modelID,
		ArtifactID:     aid,
		Resolved:       resolved,
		MirrorResolved: mirrorResolved,
		MirrorProbe:    mirrorProbe,
		PreferredSource: PreferredSource{
			Platform:    asString(preferred["platform"]),
			PinnedURL:   asString(preferred["pinned_url"]),
			DownloadURL: asString(preferred["download_url"]),
		},
	}, nil
}
