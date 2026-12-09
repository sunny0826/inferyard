package catalog

import (
	"slices"
	"sort"
)

// BuildRecommendationSnapshot loads modelsDir and evaluates all curated models for hardwareJSON.
func BuildRecommendationSnapshot(modelsDir string, hardwareJSON []byte, opts RecommendOptions) (RecommendationSnapshot, error) {
	return BuildRecommendationSnapshotFromProfile(modelsDir, ExtractHardwareProfile(hardwareJSON), opts)
}

// BuildRecommendationSnapshotFromProfile loads modelsDir and evaluates for a pre-extracted profile.
func BuildRecommendationSnapshotFromProfile(modelsDir string, hw HardwareProfile, opts RecommendOptions) (RecommendationSnapshot, error) {
	cat, evMap, err := LoadFromDir(modelsDir)
	if err != nil {
		return RecommendationSnapshot{}, err
	}
	return RecommendCatalog(cat, evMap, hw, opts), nil
}

// RecommendCatalog evaluates all active catalog models for hw matching fit.py:recommend_catalog.
func RecommendCatalog(cat *RawCatalog, evidence map[string][]RawEvidence, hw HardwareProfile, opts RecommendOptions) RecommendationSnapshot {
	opts = normalizeOptions(opts, cat)
	snap := RecommendationSnapshot{
		SchemaVersion:      1,
		Definition:         RecommendationDefinition,
		SourceKind:         opts.SourceKind,
		Hardware:           hw,
		Spotlight:          Spotlight{SidePicks: []SpotlightPick{}},
		Families:           []RecommendedModel{},
		PendingForHardware: []PendingItem{},
	}
	if cat == nil {
		return snap
	}
	for _, fam := range cat.Models {
		if fam.Status != "" && fam.Status != "active" {
			continue
		}
		allVariants, famVerified := evaluateFamilyVariants(fam, evidence, hw)
		snap.Stats.ArtifactCount += len(allVariants)
		variants := filterVariantsByEngine(allVariants, opts.Engine)
		if len(variants) == 0 {
			continue
		}
		sortVariants(variants, hw.Platform)
		best := variants[0]
		snap.PendingForHardware = append(snap.PendingForHardware, collectPendingVariants(fam, variants)...)
		famTier := curationTierFromVerified(famVerified)
		updateCatalogCounts(&snap.Stats, famTier, best.Fit.Level)
		if matchesFamilyFilters(fam, famTier, best, opts) {
			snap.Families = append(snap.Families, buildFamilyEntry(fam, famTier, best, variants))
		}
	}
	sortFamilies(snap.Families, opts.Intent)
	snap.Stats.FamilyCount = len(snap.Families)
	snap.Spotlight = buildSpotlight(snap.Families)
	return snap
}

func normalizeOptions(opts RecommendOptions, cat *RawCatalog) RecommendOptions {
	if opts.Intent == "" {
		opts.Intent = "all"
	}
	if opts.Curation == "" {
		opts.Curation = "all"
	}
	if opts.Engine == "" {
		opts.Engine = "all"
	}
	if opts.SourceKind == "" {
		if cat != nil && cat.SourceKind != "" {
			opts.SourceKind = cat.SourceKind
		} else {
			opts.SourceKind = "bundled"
		}
	}
	return opts
}

func curationTierFromVerified(verified bool) string {
	if verified {
		return "verified"
	}
	return "pending"
}

func evaluateFamilyVariants(fam RawModel, evidence map[string][]RawEvidence, hw HardwareProfile) ([]RecommendedVariant, bool) {
	allVariants := make([]RecommendedVariant, 0, len(fam.Artifacts))
	famVerified := false
	for _, art := range fam.Artifacts {
		entries := evidence[art.ID]
		artVerified := false
		for _, e := range entries {
			if IsValidEvidenceEntry(e) {
				artVerified = true
				break
			}
		}
		if artVerified {
			famVerified = true
		}
		allVariants = append(allVariants, evaluateVariant(art, entries, curationTierFromVerified(artVerified), hw))
	}
	return allVariants, famVerified
}

func evaluateVariant(art RawArtifact, evEntries []RawEvidence, tier string, hw HardwareProfile) RecommendedVariant {
	var profile RawProfile
	if len(art.Profiles) > 0 {
		profile = art.Profiles[0]
	}
	fit := EvaluateArtifactFit(art, profile, hw)
	fitBackend := fit.Backend
	if fitBackend == "" {
		fitBackend = "cpu"
	}
	engine := profile.Engine
	if engine == "" {
		engine = "llama-cpp"
	}
	urlStr, mirrorLabel, mirrorURL, homepage := ArtifactURLs(art)
	psFam, psModel := "", ""
	if art.Sources.Polystrata != nil {
		psFam, psModel = art.Sources.Polystrata.Family, art.Sources.Polystrata.Size
	}
	return RecommendedVariant{
		ID:                 art.ID,
		Title:              art.Title,
		Summary:            art.Summary,
		Note:               art.Note,
		Format:             art.Format,
		Quantization:       art.Quantization,
		Publisher:          art.Publisher,
		Platform:           art.Platform,
		DownloadBytes:      art.DownloadBytes,
		SHA256:             art.SHA256,
		Engine:             engine,
		RecommendedContext: profile.EffectiveRecommendedContext(),
		RecommendedArgs:    profileArgsForBackend(profile, fitBackend),
		QualityRank:        profile.QualityRank,
		CurationTier:       tier,
		URL:                urlStr,
		MirrorLabel:        mirrorLabel,
		MirrorURL:          mirrorURL,
		HomepageURL:        homepage,
		PolystrataFamily:   psFam,
		PolystrataModel:    psModel,
		Fit:                fit,
		Evidence:           bestEvidenceForBackend(evEntries, fitBackend),
	}
}

func filterVariantsByEngine(variants []RecommendedVariant, engine string) []RecommendedVariant {
	if engine == "all" {
		return variants
	}
	out := make([]RecommendedVariant, 0, len(variants))
	for _, v := range variants {
		if engine == "strata" && (v.Engine == "strata" || v.Engine == "strata-poly") {
			out = append(out, v)
		} else if v.Engine == engine {
			out = append(out, v)
		}
	}
	return out
}

func evidenceSpeedTPS(ev *RawEvidence) float64 {
	if ev != nil && ev.SpeedTPS != nil {
		return *ev.SpeedTPS
	}
	return 0
}

func evidencePassRate(ev *RawEvidence) float64 {
	if ev != nil && ev.PassRate != nil {
		return *ev.PassRate
	}
	return 0
}

func sortVariants(variants []RecommendedVariant, system string) {
	sort.SliceStable(variants, func(i, j int) bool {
		a, b := variants[i], variants[j]
		if ra, rb := fitRank(a.Fit.Level), fitRank(b.Fit.Level); ra != rb {
			return ra > rb
		}
		if va, vb := a.CurationTier == "verified", b.CurationTier == "verified"; va != vb {
			return va
		}
		if ma, mb := system == "Darwin" && (a.Engine == "mlx-lm" || a.Engine == "omlx"), system == "Darwin" && (b.Engine == "mlx-lm" || b.Engine == "omlx"); ma != mb {
			return ma
		}
		if sa, sb := evidenceSpeedTPS(a.Evidence), evidenceSpeedTPS(b.Evidence); sa != sb {
			return sa > sb
		}
		return a.QualityRank > b.QualityRank
	})
}

func collectPendingVariants(fam RawModel, variants []RecommendedVariant) []PendingItem {
	var out []PendingItem
	for _, v := range variants {
		if v.CurationTier == "pending" && v.Fit.Level != FitIncompatible {
			out = append(out, PendingItem{
				FamilyID:      fam.ID,
				FamilyTitle:   fam.Title,
				ArtifactID:    v.ID,
				Quantization:  v.Quantization,
				Engine:        v.Engine,
				DownloadBytes: v.DownloadBytes,
				Fit:           v.Fit,
			})
		}
	}
	return out
}

func updateCatalogCounts(stats *CatalogStats, famTier string, bestLevel FitTier) {
	if famTier == "verified" {
		stats.VerifiedCount++
	} else {
		stats.PendingCount++
	}
	if bestLevel != FitIncompatible {
		stats.CompatibleCount++
	}
}

func matchesFamilyFilters(fam RawModel, famTier string, best RecommendedVariant, opts RecommendOptions) bool {
	if opts.Intent != "all" && !slices.Contains(fam.Intents, opts.Intent) {
		return false
	}
	if opts.Curation != "all" && famTier != opts.Curation {
		return false
	}
	return !(opts.OnlyCompatible && best.Fit.Level == FitIncompatible)
}

func buildFamilyEntry(fam RawModel, famTier string, best RecommendedVariant, variants []RecommendedVariant) RecommendedModel {
	return RecommendedModel{
		ID:           fam.ID,
		Title:        fam.Title,
		Publisher:    fam.Publisher,
		Architecture: fam.Architecture,
		Params:       fam.Params,
		License:      fam.License,
		MaxContext:   fam.MaxContext,
		Intents:      copyStringsOrEmpty(fam.Intents),
		Capabilities: copyStringsOrEmpty(fam.Capabilities),
		FeaturedRank: fam.FeaturedRank,
		CurationTier: famTier,
		Summary:      fam.Summary,
		BestVariant:  best,
		Variants:     variants,
	}
}

func sortFamilies(families []RecommendedModel, intent string) {
	sort.SliceStable(families, func(i, j int) bool {
		a, b := families[i], families[j]
		if va, vb := a.CurationTier == "verified", b.CurationTier == "verified"; va != vb {
			return va
		}
		if ra, rb := fitRank(a.BestVariant.Fit.Level), fitRank(b.BestVariant.Fit.Level); ra != rb {
			return ra > rb
		}
		if intent == "fast" {
			if sa, sb := evidenceSpeedTPS(a.BestVariant.Evidence), evidenceSpeedTPS(b.BestVariant.Evidence); sa != sb {
				return sa > sb
			}
		}
		return a.FeaturedRank > b.FeaturedRank
	})
}

func buildSpotlight(families []RecommendedModel) Spotlight {
	eligible := make([]RecommendedModel, 0, len(families))
	for _, fam := range families {
		if fam.CurationTier == "verified" && fam.BestVariant.Fit.Level != FitIncompatible {
			eligible = append(eligible, fam)
		}
	}
	if len(eligible) == 0 {
		return Spotlight{SidePicks: []SpotlightPick{}}
	}
	sortSpotlightEligible(eligible)
	used := map[string]bool{eligible[0].ID: true}
	primary := SpotlightPick{Role: "primary", FamilyID: eligible[0].ID, ArtifactID: eligible[0].BestVariant.ID}
	sidePicks := make([]SpotlightPick, 0, 3)
	pickRole := func(role string, pred func(RecommendedModel) bool) {
		for _, fam := range eligible {
			if !used[fam.ID] && pred(fam) {
				used[fam.ID] = true
				sidePicks = append(sidePicks, SpotlightPick{Role: role, FamilyID: fam.ID, ArtifactID: fam.BestVariant.ID})
				return
			}
		}
	}
	pickRole("coding", func(f RecommendedModel) bool { return slices.Contains(f.Intents, "coding") })
	pickRole("fast", func(f RecommendedModel) bool { return slices.Contains(f.Intents, "fast") })
	pickRole("stretch", func(f RecommendedModel) bool {
		return f.BestVariant.Fit.Level == FitHybrid || slices.Contains(f.Intents, "quality")
	})
	for _, fam := range eligible {
		if len(sidePicks) >= 3 {
			break
		}
		if !used[fam.ID] {
			used[fam.ID] = true
			sidePicks = append(sidePicks, SpotlightPick{Role: "balanced", FamilyID: fam.ID, ArtifactID: fam.BestVariant.ID})
		}
	}
	return Spotlight{Primary: &primary, SidePicks: sidePicks}
}

func sortSpotlightEligible(eligible []RecommendedModel) {
	sort.SliceStable(eligible, func(i, j int) bool {
		a, b := eligible[i], eligible[j]
		if ta, tb := min(fitRank(a.BestVariant.Fit.Level), 3), min(fitRank(b.BestVariant.Fit.Level), 3); ta != tb {
			return ta > tb
		}
		if ha, hb := a.BestVariant.Evidence != nil, b.BestVariant.Evidence != nil; ha != hb {
			return ha
		}
		if pa, pb := evidencePassRate(a.BestVariant.Evidence), evidencePassRate(b.BestVariant.Evidence); pa != pb {
			return pa > pb
		}
		return a.FeaturedRank > b.FeaturedRank
	})
}
