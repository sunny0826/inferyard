package core

import (
	"encoding/json"
	"inferyard/studio/internal/catalog"
	"inferyard/studio/internal/inferyard"
)

// BuildFallbackModelCatalogSnapshotFromDevice evaluates root models/ in-memory using the
// canonical studio/internal/catalog hardware extractor on the raw device snapshot JSON.
func BuildFallbackModelCatalogSnapshotFromDevice(rawDeviceJSON json.RawMessage) inferyard.ModelCatalogSnapshot {
	repo, evMap := loadRepoModelsOnce()
	hw := catalog.ExtractHardwareProfile(rawDeviceJSON)
	snap := catalog.RecommendCatalog(repo, evMap, hw, catalog.RecommendOptions{SourceKind: "bundled"})
	return convertCatalogSnapshot(snap)
}

// BuildFallbackModelCatalogSnapshot evaluates root models/ in-memory for tests and preview mode
// by delegating directly to the shared studio/internal/catalog evaluator.
func BuildFallbackModelCatalogSnapshot(platform, backend string, vramBytes, ramBytes, diskFreeBytes int64, gpuLabel string) inferyard.ModelCatalogSnapshot {
	repo, evMap := loadRepoModelsOnce()
	hw := catalog.HardwareProfile{
		Platform:      platform,
		Backend:       backend,
		RAMTotalBytes: ramBytes,
		VRAMBytes:     vramBytes,
		GPULabel:      gpuLabel,
	}
	if diskFreeBytes > 0 {
		hw.DiskFreeBytes = &diskFreeBytes
	}
	snap := catalog.RecommendCatalog(repo, evMap, hw, catalog.RecommendOptions{SourceKind: "bundled"})
	return convertCatalogSnapshot(snap)
}

func convertCatalogSnapshot(in catalog.RecommendationSnapshot) inferyard.ModelCatalogSnapshot {
	var diskFree int64
	if in.Hardware.DiskFreeBytes != nil {
		diskFree = *in.Hardware.DiskFreeBytes
	}
	out := inferyard.ModelCatalogSnapshot{
		SchemaVersion: in.SchemaVersion,
		Definition:    in.Definition,
		SourceKind:    in.SourceKind,
		Hardware: inferyard.ModelCatalogHardware{
			Platform:          in.Hardware.Platform,
			Backend:           in.Hardware.Backend,
			RAMTotalBytes:     in.Hardware.RAMTotalBytes,
			RAMAvailableBytes: in.Hardware.RAMAvailableBytes,
			VRAMBytes:         in.Hardware.VRAMBytes,
			DiskFreeBytes:     diskFree,
			GPULabel:          in.Hardware.GPULabel,
		},
		Spotlight: convertCatalogSpotlight(in.Spotlight),
		Stats: inferyard.ModelCatalogStats{
			FamilyCount:     in.Stats.FamilyCount,
			ArtifactCount:   in.Stats.ArtifactCount,
			VerifiedCount:   in.Stats.VerifiedCount,
			PendingCount:    in.Stats.PendingCount,
			CompatibleCount: in.Stats.CompatibleCount,
		},
	}
	if len(in.Families) > 0 {
		out.Families = make([]inferyard.ModelCatalogFamily, len(in.Families))
		for i, fam := range in.Families {
			out.Families[i] = convertCatalogFamily(fam)
		}
	}
	if len(in.PendingForHardware) > 0 {
		out.PendingForHardware = make([]inferyard.ModelCatalogPendingItem, len(in.PendingForHardware))
		for i, item := range in.PendingForHardware {
			out.PendingForHardware[i] = inferyard.ModelCatalogPendingItem{
				FamilyID:      item.FamilyID,
				FamilyTitle:   item.FamilyTitle,
				ArtifactID:    item.ArtifactID,
				Quantization:  item.Quantization,
				Engine:        item.Engine,
				DownloadBytes: item.DownloadBytes,
				Fit:           convertCatalogFit(item.Fit),
			}
		}
	}
	return out
}

func convertCatalogSpotlight(in catalog.Spotlight) inferyard.ModelCatalogSpotlight {
	var out inferyard.ModelCatalogSpotlight
	if in.Primary != nil {
		out.Primary = &inferyard.ModelCatalogSpotlightPick{
			Role:       in.Primary.Role,
			FamilyID:   in.Primary.FamilyID,
			ArtifactID: in.Primary.ArtifactID,
		}
	}
	if len(in.SidePicks) > 0 {
		out.SidePicks = make([]inferyard.ModelCatalogSpotlightPick, len(in.SidePicks))
		for i, pick := range in.SidePicks {
			out.SidePicks[i] = inferyard.ModelCatalogSpotlightPick{
				Role:       pick.Role,
				FamilyID:   pick.FamilyID,
				ArtifactID: pick.ArtifactID,
			}
		}
	}
	return out
}

func convertCatalogFamily(in catalog.RecommendedModel) inferyard.ModelCatalogFamily {
	variants := make([]inferyard.ModelCatalogVariant, len(in.Variants))
	for i, v := range in.Variants {
		variants[i] = convertCatalogVariant(v)
	}
	return inferyard.ModelCatalogFamily{
		ID:           in.ID,
		Title:        in.Title,
		Publisher:    in.Publisher,
		Architecture: in.Architecture,
		Params:       in.Params,
		License:      in.License,
		MaxContext:   in.MaxContext,
		Intents:      in.Intents,
		Capabilities: in.Capabilities,
		FeaturedRank: in.FeaturedRank,
		CurationTier: in.CurationTier,
		Summary:      convertLocalizedText(in.Summary),
		BestVariant:  convertCatalogVariant(in.BestVariant),
		Variants:     variants,
	}
}

func convertCatalogVariant(in catalog.RecommendedVariant) inferyard.ModelCatalogVariant {
	var note *inferyard.LocalizedText
	if in.Note != nil {
		lt := convertLocalizedText(*in.Note)
		note = &lt
	}
	return inferyard.ModelCatalogVariant{
		ID:                 in.ID,
		Title:              convertLocalizedText(in.Title),
		Summary:            convertLocalizedText(in.Summary),
		Note:               note,
		Format:             in.Format,
		Quantization:       in.Quantization,
		Publisher:          in.Publisher,
		Platform:           in.Platform,
		DownloadBytes:      in.DownloadBytes,
		SHA256:             in.SHA256,
		Engine:             in.Engine,
		RecommendedContext: in.RecommendedContext,
		RecommendedArgs:    in.RecommendedArgs,
		QualityRank:        in.QualityRank,
		CurationTier:       in.CurationTier,
		URL:                in.URL,
		MirrorLabel:        in.MirrorLabel,
		MirrorURL:          in.MirrorURL,
		HomepageURL:        in.HomepageURL,
		PolystrataFamily:   in.PolystrataFamily,
		PolystrataModel:    in.PolystrataModel,
		Fit:                convertCatalogFit(in.Fit),
		Evidence:           convertCatalogEvidence(in.Evidence),
	}
}

func convertLocalizedText(in catalog.LocalizedText) inferyard.LocalizedText {
	return inferyard.LocalizedText{En: in.En, ZhHans: in.ZhHans}
}

func convertCatalogFit(in catalog.FitResult) inferyard.ModelCatalogFit {
	return inferyard.ModelCatalogFit{
		Level:        string(in.Level),
		Backend:      in.Backend,
		ReasonCode:   in.ReasonCode,
		ReasonBytes:  in.ReasonBytes,
		ReasonText:   in.ReasonText,
		MemUsedBytes: in.MemUsedBytes,
		MemCapBytes:  in.MemCapBytes,
		MemRatio:     in.MemRatio,
	}
}

func convertCatalogEvidence(in *catalog.RawEvidence) *inferyard.ModelCatalogEvidence {
	if in == nil {
		return nil
	}
	return &inferyard.ModelCatalogEvidence{
		Engine:        in.Engine,
		Backends:      in.Backends,
		Suite:         in.Suite,
		ReasoningMode: in.ReasoningMode,
		BundleVersion: in.BundleVersion,
		ScorerVersion: in.ScorerVersion,
		Passed:        in.Passed,
		Total:         in.Total,
		PassRate:      in.PassRate,
		SpeedTPS:      in.SpeedTPS,
		SpeedMetric:   in.SpeedMetric,
		PeakMemBytes:  in.PeakMemBytes,
		HardwareLabel: in.HardwareLabel,
	}
}
