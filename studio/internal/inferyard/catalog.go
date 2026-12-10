package inferyard

import (
	"encoding/json"
	"errors"
	"strings"
)

const ModelCatalogRecommendationDefinition = "model-catalog-recommendation.v1"

type LocalizedText struct {
	En     string `json:"en"`
	ZhHans string `json:"zh-Hans"`
}

func (lt LocalizedText) ForLocale(locale string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "zh") && strings.TrimSpace(lt.ZhHans) != "" {
		return lt.ZhHans
	}
	if strings.TrimSpace(lt.En) != "" {
		return lt.En
	}
	return lt.ZhHans
}

type ModelCatalogHardware struct {
	Platform          string `json:"platform"`
	Backend           string `json:"backend"`
	RAMTotalBytes     int64  `json:"ram_total_bytes"`
	RAMAvailableBytes *int64 `json:"ram_available_bytes"`
	VRAMBytes         int64  `json:"vram_bytes"`
	DiskFreeBytes     int64  `json:"disk_free_bytes"`
	GPULabel          string `json:"gpu_label"`
}

type ModelCatalogFit struct {
	Level        string  `json:"level"`
	Backend      string  `json:"backend"`
	ReasonCode   string  `json:"reason_code"`
	ReasonBytes  *int64  `json:"reason_bytes,omitempty"`
	ReasonText   string  `json:"reason_text,omitempty"`
	MemUsedBytes int64   `json:"mem_used_bytes"`
	MemCapBytes  int64   `json:"mem_cap_bytes"`
	MemRatio     float64 `json:"mem_ratio"`
}

type ModelCatalogEvidence struct {
	Engine        string   `json:"engine"`
	Backends      []string `json:"backends"`
	Suite         string   `json:"suite"`
	ReasoningMode string   `json:"reasoning_mode,omitempty"`
	BundleVersion string   `json:"bundle_version,omitempty"`
	ScorerVersion string   `json:"scorer_version,omitempty"`
	Passed        *int     `json:"passed"`
	Total         *int     `json:"total"`
	PassRate      *float64 `json:"pass_rate"`
	SpeedTPS      *float64 `json:"speed_tps"`
	SpeedMetric   *string  `json:"speed_metric"`
	PeakMemBytes  *int64   `json:"peak_mem_bytes"`
	HardwareLabel string   `json:"hardware_label"`
}

type ModelCatalogVariant struct {
	ID                 string                `json:"id"`
	Title              LocalizedText         `json:"title"`
	Summary            LocalizedText         `json:"summary"`
	Note               *LocalizedText        `json:"note,omitempty"`
	Format             string                `json:"format"`
	Quantization       string                `json:"quantization"`
	Publisher          string                `json:"publisher"`
	Platform           string                `json:"platform"`
	DownloadBytes      int64                 `json:"download_bytes"`
	SHA256             string                `json:"sha256"`
	Engine             string                `json:"engine"`
	RecommendedContext int64                 `json:"recommended_context"`
	RecommendedArgs    []string              `json:"recommended_args"`
	QualityRank        int                   `json:"quality_rank"`
	CurationTier       string                `json:"curation_tier"`
	URL                string                `json:"url"`
	MirrorLabel        string                `json:"mirror_label"`
	MirrorURL          string                `json:"mirror_url"`
	HomepageURL        string                `json:"homepage_url"`
	PolystrataFamily   string                `json:"polystrata_family"`
	PolystrataModel    string                `json:"polystrata_model"`
	Fit                ModelCatalogFit       `json:"fit"`
	Evidence           *ModelCatalogEvidence `json:"evidence"`
}

type ModelCatalogFamily struct {
	ID           string                `json:"id"`
	Title        string                `json:"title"`
	Publisher    string                `json:"publisher"`
	Architecture string                `json:"architecture"`
	Params       string                `json:"params"`
	License      string                `json:"license"`
	MaxContext   int64                 `json:"max_context"`
	Intents      []string              `json:"intents"`
	Capabilities []string              `json:"capabilities"`
	FeaturedRank int                   `json:"featured_rank"`
	CurationTier string                `json:"curation_tier"`
	Summary      LocalizedText         `json:"summary"`
	BestVariant  ModelCatalogVariant   `json:"best_variant"`
	Variants     []ModelCatalogVariant `json:"variants"`
}

type ModelCatalogSpotlightPick struct {
	Role       string `json:"role"`
	FamilyID   string `json:"family_id"`
	ArtifactID string `json:"artifact_id"`
}

type ModelCatalogSpotlight struct {
	Primary   *ModelCatalogSpotlightPick  `json:"primary"`
	SidePicks []ModelCatalogSpotlightPick `json:"side_picks"`
}

type ModelCatalogPendingItem struct {
	FamilyID      string          `json:"family_id"`
	FamilyTitle   string          `json:"family_title"`
	ArtifactID    string          `json:"artifact_id"`
	Quantization  string          `json:"quantization"`
	Engine        string          `json:"engine"`
	DownloadBytes int64           `json:"download_bytes"`
	Fit           ModelCatalogFit `json:"fit"`
}

type ModelCatalogStats struct {
	FamilyCount     int `json:"family_count"`
	ArtifactCount   int `json:"artifact_count"`
	VerifiedCount   int `json:"verified_count"`
	PendingCount    int `json:"pending_count"`
	CompatibleCount int `json:"compatible_count"`
}

type ModelCatalogSnapshot struct {
	SchemaVersion      int                       `json:"schema_version"`
	Definition         string                    `json:"definition"`
	SourceKind         string                    `json:"source_kind"`
	Hardware           ModelCatalogHardware      `json:"hardware"`
	Spotlight          ModelCatalogSpotlight     `json:"spotlight"`
	Families           []ModelCatalogFamily      `json:"families"`
	PendingForHardware []ModelCatalogPendingItem `json:"pending_for_hardware"`
	Stats              ModelCatalogStats         `json:"stats"`
}

func ParseModelCatalogRecommendation(raw []byte) (ModelCatalogSnapshot, error) {
	invalid := errors.New("invalid model catalog recommendation result")
	var env struct {
		Command string          `json:"command"`
		Status  string          `json:"status"`
		Details json.RawMessage `json:"details"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || len(env.Details) == 0 {
		return ModelCatalogSnapshot{}, invalid
	}
	if env.Command != "catalog recommend" && env.Command != "catalog list" {
		return ModelCatalogSnapshot{}, invalid
	}
	var out ModelCatalogSnapshot
	if err := json.Unmarshal(env.Details, &out); err != nil || out.Definition != ModelCatalogRecommendationDefinition {
		return ModelCatalogSnapshot{}, invalid
	}
	return out, nil
}
