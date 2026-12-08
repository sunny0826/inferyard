package core

import (
	"slices"
	"testing"
)

func TestBuildFallbackModelCatalogSnapshotDelegatesToSharedCatalog(t *testing.T) {
	const gib = int64(1 << 30)

	// Windows RTX 3060 12 GiB + 64 GiB RAM should produce PolyStrata hybrid fits and 3 spotlight side picks.
	winSnap := BuildFallbackModelCatalogSnapshot("Windows", "cuda", 12*gib, 64*gib, 500*gib, "RTX 3060")
	if len(winSnap.Families) == 0 || winSnap.Spotlight.Primary == nil {
		t.Fatalf("expected populated Windows fallback snapshot, got families=%d primary=%+v", len(winSnap.Families), winSnap.Spotlight.Primary)
	}
	if len(winSnap.Spotlight.SidePicks) == 0 {
		t.Fatalf("expected spotlight side picks on Windows fallback snapshot")
	}
	foundHybrid, checkedMaxVRAM := false, false
	for _, fam := range winSnap.Families {
		for _, v := range fam.Variants {
			if v.Fit.Level == "hybrid" && v.Fit.ReasonCode == "hybrid_offload" {
				foundHybrid = true
			}
			// RecommendedArgsBackends filtering: cuda-only args should stay present on cuda.
			if v.ID == "model-qwen3-1.7b-q4km" && len(v.RecommendedArgs) == 0 {
				t.Fatalf("expected cuda recommended_args on %s", v.ID)
			}
			if v.ID == "model-lfm2-8b-a1b-q4km" {
				checkedMaxVRAM = true
				if v.Fit.Level != "fits" || v.Fit.ReasonCode != "smaller_tier_available" {
					t.Fatalf("expected max_vram cap on %s, got %+v", v.ID, v.Fit)
				}
			}
		}
	}
	if !foundHybrid || !checkedMaxVRAM {
		t.Fatalf("expected Windows hybrid (%v) and max_vram cap (%v)", foundHybrid, checkedMaxVRAM)
	}

	// macOS Metal should strip cuda-only recommended_args.
	macSnap := BuildFallbackModelCatalogSnapshot("Darwin", "metal", 48*gib, 64*gib, 500*gib, "Apple M3 Max")
	checkedSmallArgs := false
	for _, fam := range macSnap.Families {
		for _, v := range fam.Variants {
			if v.ID == "model-qwen3-1.7b-q4km" {
				checkedSmallArgs = true
				if len(v.RecommendedArgs) != 0 {
					t.Fatalf("metal must filter out cuda-only recommended_args on %s, got %v", v.ID, v.RecommendedArgs)
				}
			}
		}
	}
	if !checkedSmallArgs {
		t.Fatal("expected model-qwen3-1.7b-q4km in macOS catalog snapshot")
	}

	// Linux CPU-only should produce cpu_runs (never GPU optimal) and use cpu_recommended_args.
	cpuSnap := BuildFallbackModelCatalogSnapshot("Linux", "cpu", 0, 32*gib, 500*gib, "")
	for _, fam := range cpuSnap.Families {
		for _, v := range fam.Variants {
			if v.Fit.Level == "optimal" {
				t.Fatalf("CPU-only host must not yield GPU optimal fit: %s -> %+v", v.ID, v.Fit)
			}
			if v.ID == "model-lfm2-8b-a1b-q4km" && !slices.Equal(v.RecommendedArgs, []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"}) {
				t.Fatalf("expected cpu_recommended_args on %s, got %v", v.ID, v.RecommendedArgs)
			}
		}
	}
}
