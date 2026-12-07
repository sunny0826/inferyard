package core

import (
	"inferyard/studio/internal/inferyard"
	"sort"
)

type fallbackHardware struct {
	platform      string
	backend       string
	vramBytes     int64
	ramBytes      int64
	diskFreeBytes int64
}

// BuildFallbackModelCatalogSnapshot evaluates root models/ in-memory for tests and preview mode.
func BuildFallbackModelCatalogSnapshot(platform, backend string, vramBytes, ramBytes, diskFreeBytes int64, gpuLabel string) inferyard.ModelCatalogSnapshot {
	repo, evMap := loadRepoModelsOnce()
	snap := inferyard.ModelCatalogSnapshot{
		SchemaVersion: 1,
		Definition:    inferyard.ModelCatalogRecommendationDefinition,
		SourceKind:    "bundled",
		Hardware: inferyard.ModelCatalogHardware{
			Platform:      platform,
			Backend:       backend,
			RAMTotalBytes: ramBytes,
			VRAMBytes:     vramBytes,
			DiskFreeBytes: diskFreeBytes,
			GPULabel:      gpuLabel,
		},
	}
	if repo == nil {
		return snap
	}
	hw := fallbackHardware{
		platform:      platform,
		backend:       backend,
		vramBytes:     vramBytes,
		ramBytes:      ramBytes,
		diskFreeBytes: diskFreeBytes,
	}
	for _, fam := range repo.Models {
		if fam.Status != "" && fam.Status != "active" {
			continue
		}
		built, ok := buildFallbackFamily(fam, evMap, hw)
		if !ok {
			continue
		}
		recordFallbackFamily(&snap, built)
	}
	snap.Stats.FamilyCount = len(snap.Families)
	populateFallbackSpotlight(&snap)
	return snap
}

func evidenceSuiteRank(suite string) int {
	if suite == "zh-core" {
		return 2
	}
	if suite != "" {
		return 1
	}
	return 0
}

func evidenceMatchesBackend(ev inferyard.ModelCatalogEvidence, backend string) bool {
	for _, b := range ev.Backends {
		if b == backend {
			return true
		}
	}
	return false
}

func firstValidEvidence(evs []inferyard.ModelCatalogEvidence, backend string) (*inferyard.ModelCatalogEvidence, string) {
	hasAnyValid := false
	var best *inferyard.ModelCatalogEvidence
	bestRank := -1
	for i := range evs {
		ev := evs[i]
		if ev.Passed == nil || ev.Total == nil || *ev.Total <= 0 || ev.SpeedTPS == nil || *ev.SpeedTPS <= 0 {
			continue
		}
		hasAnyValid = true
		if backend != "" && !evidenceMatchesBackend(ev, backend) {
			continue
		}
		rank := evidenceSuiteRank(ev.Suite)
		if rank > bestRank {
			cp := ev
			best, bestRank = &cp, rank
		}
	}
	if hasAnyValid {
		return best, "verified"
	}
	return nil, "pending"
}

func buildFallbackVariant(art rawRepoArtifact, evs []inferyard.ModelCatalogEvidence, hw fallbackHardware) inferyard.ModelCatalogVariant {
	urlStr, mirrorLabel, mirrorURL, homepage := buildRepoArtifactURLs(art)
	var prof rawRepoProfile
	if len(art.Profiles) > 0 {
		prof = art.Profiles[0]
	}
	evPtr, tier := firstValidEvidence(evs, hw.backend)
	fit := evalFallbackFit(art, prof, hw)
	psFam, psModel := "", ""
	if art.Sources.Polystrata != nil {
		psFam, psModel = art.Sources.Polystrata.Family, art.Sources.Polystrata.Size
	}
	return inferyard.ModelCatalogVariant{
		ID: art.ID, Title: art.Title, Summary: art.Summary, Note: art.Note,
		Format: art.Format, Quantization: art.Quantization, Publisher: art.Publisher,
		Platform: art.Platform, DownloadBytes: art.DownloadBytes, SHA256: art.SHA256,
		Engine: prof.Engine, RecommendedContext: prof.RecommendedContext,
		RecommendedArgs: prof.RecommendedArgs, QualityRank: prof.QualityRank,
		CurationTier: tier, URL: urlStr, MirrorLabel: mirrorLabel, MirrorURL: mirrorURL,
		HomepageURL: homepage, PolystrataFamily: psFam, PolystrataModel: psModel,
		Fit: fit, Evidence: evPtr,
	}
}

func sortFallbackVariants(variants []inferyard.ModelCatalogVariant) {
	sort.SliceStable(variants, func(i, j int) bool {
		ri, rj := fitRankScore(variants[i].Fit.Level), fitRankScore(variants[j].Fit.Level)
		if ri != rj {
			return ri > rj
		}
		if (variants[i].CurationTier == "verified") != (variants[j].CurationTier == "verified") {
			return variants[i].CurationTier == "verified"
		}
		return variants[i].QualityRank > variants[j].QualityRank
	})
}

func buildFallbackFamily(fam rawRepoModelFamily, evMap map[string][]inferyard.ModelCatalogEvidence, hw fallbackHardware) (inferyard.ModelCatalogFamily, bool) {
	var variants []inferyard.ModelCatalogVariant
	famVerified := false
	for _, art := range fam.Artifacts {
		v := buildFallbackVariant(art, evMap[art.ID], hw)
		if v.CurationTier == "verified" {
			famVerified = true
		}
		variants = append(variants, v)
	}
	if len(variants) == 0 {
		return inferyard.ModelCatalogFamily{}, false
	}
	sortFallbackVariants(variants)
	fTier := "pending"
	if famVerified {
		fTier = "verified"
	}
	return inferyard.ModelCatalogFamily{
		ID: fam.ID, Title: fam.Title, Publisher: fam.Publisher, Architecture: fam.Architecture,
		Params: fam.Params, License: fam.License, MaxContext: fam.MaxContext,
		Intents: fam.Intents, Capabilities: fam.Capabilities, FeaturedRank: fam.FeaturedRank,
		CurationTier: fTier, Summary: fam.Summary, BestVariant: variants[0], Variants: variants,
	}, true
}

func recordFallbackFamily(snap *inferyard.ModelCatalogSnapshot, fam inferyard.ModelCatalogFamily) {
	if fam.CurationTier == "verified" {
		snap.Stats.VerifiedCount++
	} else {
		snap.Stats.PendingCount++
	}
	if fam.BestVariant.Fit.Level != "incompatible" {
		snap.Stats.CompatibleCount++
	}
	for _, v := range fam.Variants {
		if v.CurationTier == "pending" && v.Fit.Level != "incompatible" {
			snap.PendingForHardware = append(snap.PendingForHardware, inferyard.ModelCatalogPendingItem{
				FamilyID: fam.ID, FamilyTitle: fam.Title, ArtifactID: v.ID,
				Quantization: v.Quantization, Engine: v.Engine,
				DownloadBytes: v.DownloadBytes, Fit: v.Fit,
			})
		}
	}
	snap.Families = append(snap.Families, fam)
	snap.Stats.ArtifactCount += len(fam.Variants)
}

func fitRankScore(level string) int {
	switch level {
	case "optimal":
		return 4
	case "fits":
		return 3
	case "tight", "hybrid":
		return 2
	default:
		return 0
	}
}

func fallbackEstimatedMem(art rawRepoArtifact, prof rawRepoProfile) int64 {
	if prof.EstimatedMemBytes > 0 {
		return prof.EstimatedMemBytes
	}
	return int64(float64(art.DownloadBytes)*1.2) + giB
}

func fallbackCapBytes(hw fallbackHardware, isHybrid bool) int64 {
	if isHybrid || hw.backend == "cpu" {
		return hw.ramBytes
	}
	return hw.vramBytes
}

func clampedMemRatio(est, capBytes int64) float64 {
	if capBytes <= 0 {
		return 1.0
	}
	ratio := float64(est) / float64(capBytes)
	if ratio > 1.0 {
		return 1.0
	}
	return ratio
}

func checkFallbackPlatform(platforms map[string][]string, platform, backend string) (string, bool) {
	if len(platforms) == 0 {
		return "", true
	}
	allowed := platforms[platform]
	if len(allowed) == 0 {
		return "platform_unsupported", false
	}
	for _, b := range allowed {
		if b == backend {
			return "", true
		}
	}
	return "backend_unsupported", false
}

func evalHybridFallbackFit(fit inferyard.ModelCatalogFit, prof rawRepoProfile, ramBytes int64) inferyard.ModelCatalogFit {
	if ramBytes > 0 && ramBytes >= prof.MinRAMBytes {
		fit.Level, fit.ReasonCode = "hybrid", "hybrid_offload"
		return fit
	}
	b := prof.MinRAMBytes
	fit.Level, fit.ReasonCode, fit.ReasonBytes = "incompatible", "insufficient_ram", &b
	return fit
}

func checkFallbackMemMinimums(prof rawRepoProfile, hw fallbackHardware) (string, *int64, bool) {
	if prof.MinVRAMBytes > 0 && hw.backend != "cpu" && hw.vramBytes+512*1024*1024 < prof.MinVRAMBytes {
		b := prof.MinVRAMBytes
		return "insufficient_vram", &b, false
	}
	if hw.ramBytes > 0 && prof.MinRAMBytes > 0 && hw.ramBytes < prof.MinRAMBytes {
		b := prof.MinRAMBytes
		return "insufficient_ram", &b, false
	}
	return "", nil, true
}

func classifyFallbackHeadroom(capBytes, est int64) (string, string, *int64) {
	if capBytes >= int64(float64(est)*1.35) {
		return "optimal", "optimal_headroom", nil
	}
	if capBytes >= int64(float64(est)*1.05) {
		return "fits", "fits_recommended_context", nil
	}
	if capBytes >= int64(float64(est)*0.90) {
		return "tight", "tight_memory", nil
	}
	b := est
	return "incompatible", "insufficient_vram", &b
}

func evalFallbackFit(art rawRepoArtifact, prof rawRepoProfile, hw fallbackHardware) inferyard.ModelCatalogFit {
	isHybrid := prof.Engine == "strata" || prof.Engine == "strata-poly"
	est := fallbackEstimatedMem(art, prof)
	capBytes := fallbackCapBytes(hw, isHybrid)
	fit := inferyard.ModelCatalogFit{
		Backend: hw.backend, MemUsedBytes: est, MemCapBytes: capBytes, MemRatio: clampedMemRatio(est, capBytes),
	}
	if reason, ok := checkFallbackPlatform(prof.Platforms, hw.platform, hw.backend); !ok {
		fit.Level, fit.ReasonCode = "incompatible", reason
		return fit
	}
	if hw.diskFreeBytes > 0 && prof.MinDiskBytes > 0 && hw.diskFreeBytes < prof.MinDiskBytes {
		b := prof.MinDiskBytes
		fit.Level, fit.ReasonCode, fit.ReasonBytes = "incompatible", "insufficient_disk", &b
		return fit
	}
	if isHybrid {
		return evalHybridFallbackFit(fit, prof, hw.ramBytes)
	}
	if reason, rb, ok := checkFallbackMemMinimums(prof, hw); !ok {
		fit.Level, fit.ReasonCode, fit.ReasonBytes = "incompatible", reason, rb
		return fit
	}
	fit.Level, fit.ReasonCode, fit.ReasonBytes = classifyFallbackHeadroom(capBytes, est)
	return fit
}

func populateFallbackSpotlight(snap *inferyard.ModelCatalogSnapshot) {
	var eligible []inferyard.ModelCatalogFamily
	for _, fam := range snap.Families {
		if fam.CurationTier == "verified" && fam.BestVariant.Fit.Level != "incompatible" {
			eligible = append(eligible, fam)
		}
	}
	if len(eligible) == 0 {
		return
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		ti, tj := min(fitRankScore(eligible[i].BestVariant.Fit.Level), 3), min(fitRankScore(eligible[j].BestVariant.Fit.Level), 3)
		if ti != tj {
			return ti > tj
		}
		si, sj := 0, 0
		if eligible[i].BestVariant.Evidence != nil {
			si = evidenceSuiteRank(eligible[i].BestVariant.Evidence.Suite)
		}
		if eligible[j].BestVariant.Evidence != nil {
			sj = evidenceSuiteRank(eligible[j].BestVariant.Evidence.Suite)
		}
		if si != sj {
			return si > sj
		}
		return eligible[i].FeaturedRank > eligible[j].FeaturedRank
	})
	used := map[string]bool{eligible[0].ID: true}
	snap.Spotlight.Primary = &inferyard.ModelCatalogSpotlightPick{
		Role: "primary", FamilyID: eligible[0].ID, ArtifactID: eligible[0].BestVariant.ID,
	}
	pick := func(role string, pred func(inferyard.ModelCatalogFamily) bool) {
		for _, fam := range eligible {
			if !used[fam.ID] && pred(fam) {
				used[fam.ID] = true
				snap.Spotlight.SidePicks = append(snap.Spotlight.SidePicks, inferyard.ModelCatalogSpotlightPick{
					Role: role, FamilyID: fam.ID, ArtifactID: fam.BestVariant.ID,
				})
				return
			}
		}
	}
	hasIntent := func(f inferyard.ModelCatalogFamily, want string) bool {
		for _, it := range f.Intents {
			if it == want {
				return true
			}
		}
		return false
	}
	pick("coding", func(f inferyard.ModelCatalogFamily) bool { return hasIntent(f, "coding") })
	pick("fast", func(f inferyard.ModelCatalogFamily) bool { return hasIntent(f, "fast") })
	pick("stretch", func(f inferyard.ModelCatalogFamily) bool {
		return f.BestVariant.Fit.Level == "hybrid" || hasIntent(f, "quality")
	})
}
