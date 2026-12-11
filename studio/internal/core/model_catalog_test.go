package core

import (
	"context"
	"encoding/json"
	"errors"
	"inferyard/internal/catalog"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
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

func TestModelCatalogForHardwareUsesPureGoWithoutCLI(t *testing.T) {
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", t.TempDir())
	var execCalls atomic.Int32
	svc, err := New(t.Context(), Options{
		SettingsPath: filepath.Join(t.TempDir(), "settings.json"),
		Execute: func(_ context.Context, _ string, _ ...string) (inferyard.Execution, error) {
			execCalls.Add(1)
			return inferyard.Execution{}, errors.New("CLI must not be invoked on pure-Go bundled catalog fast path")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())

	hw := json.RawMessage(`{
		"platform":"Darwin","architecture":"arm64","os_version":"15.4","apple_silicon":true,
		"memory_total_bytes":68719476736,"memory_available_bytes":51539607552,
		"models_disk_free_bytes":549755813888,
		"gpu":{"devices":[{"vendor":"Apple","name":"Apple M3 Max","metal_supported":true}]}
	}`)
	snap, apiErr := svc.ModelCatalogForHardware(t.Context(), hw)
	if apiErr != nil {
		t.Fatalf("ModelCatalogForHardware failed: %+v", apiErr)
	}
	if execCalls.Load() != 0 {
		t.Fatalf("expected 0 CLI Execute calls, got %d", execCalls.Load())
	}
	if snap.SourceKind != "bundled" || snap.Hardware.Backend != "metal" || len(snap.Families) == 0 {
		t.Fatalf("unexpected bundled snapshot: source=%q backend=%q families=%d", snap.SourceKind, snap.Hardware.Backend, len(snap.Families))
	}
	foundQwen4MLX := false
	seenOn, seenOff := false, false
	for _, fam := range snap.Families {
		for _, v := range fam.Variants {
			if fam.ID == "qwen4-35b-a3b" && v.Engine == "mlx-lm" {
				foundQwen4MLX = true
			}
			if v.ID == "model-qwen3.8-27b-mlx-6bit" {
				if v.Evidence == nil || v.Evidence.ReasoningMode != "on" {
					t.Fatalf("expected reasoning_mode=on on %s, got %+v", v.ID, v.Evidence)
				}
				seenOn = true
			}
			if v.ID == "model-qwen3-0.6b-q8" {
				if v.Evidence == nil || v.Evidence.ReasoningMode != "off" {
					t.Fatalf("expected reasoning_mode=off on %s, got %+v", v.ID, v.Evidence)
				}
				seenOff = true
			}
		}
	}
	if !foundQwen4MLX || !seenOn || !seenOff {
		t.Fatalf("expected qwen4-35b-a3b mlx-lm (%v), reasoning_mode=on (%v), and reasoning_mode=off (%v)", foundQwen4MLX, seenOn, seenOff)
	}
}

func TestModelCatalogForHardwareFallsBackToCLIOnRefreshedCacheOrEmptyHardware(t *testing.T) {
	cliSnapJSON := `{"command":"catalog recommend","status":"recommended","details":{"schema_version":1,"definition":"model-catalog-recommendation.v1","source_kind":"cached","hardware":{"platform":"Linux","backend":"cpu","ram_total_bytes":34359738368},"families":[],"stats":{"family_count":0,"artifact_count":0,"verified_count":0,"pending_count":0,"compatible_count":0}}}`
	newMockService := func(t *testing.T, onArgs func([]string)) *Service {
		t.Helper()
		dir := t.TempDir()
		cliName := "inferyard"
		if runtime.GOOS == "windows" {
			cliName = "inferyard.exe"
		}
		fakeCLI := filepath.Join(dir, cliName)
		if err := os.WriteFile(fakeCLI, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		settingsPath := filepath.Join(dir, "settings.json")
		settingsBody, err := json.Marshal(UserSettings{InferyardPath: ptr(fakeCLI)})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(settingsPath, settingsBody, 0o600); err != nil {
			t.Fatal(err)
		}
		svc, err := New(t.Context(), Options{
			SettingsPath: settingsPath,
			Execute: func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
				if len(args) > 0 && args[0] == "--version" {
					return inferyard.Execution{Stdout: []byte("inferyard 0.0.45\n")}, nil
				}
				if onArgs != nil {
					onArgs(args)
				}
				return inferyard.Execution{Stdout: []byte(cliSnapJSON)}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { svc.Shutdown(context.Background()) })
		return svc
	}

	t.Run("refreshed catalog.bundle.json is evaluated in pure Go without CLI", func(t *testing.T) {
		cacheDir := t.TempDir()
		t.Setenv("INFERYARD_CATALOG_CACHE_DIR", cacheDir)
		repoDir := catalog.FindRepoModelsDir()
		if repoDir == "" {
			t.Skip("repo models/ directory not found")
		}
		catDoc, evMap, err := catalog.LoadFromDir(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		bundleBytes, err := json.Marshal(map[string]any{"catalog": catDoc, "evidence": evMap})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cacheDir, "catalog.bundle.json"), bundleBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		var called atomic.Int32
		svc := newMockService(t, func(_ []string) { called.Add(1) })
		snap, apiErr := svc.ModelCatalogForHardware(t.Context(), json.RawMessage(`{"platform":"Linux","memory_total_bytes":34359738368}`))
		if apiErr != nil {
			t.Fatalf("ModelCatalogForHardware failed: %+v", apiErr)
		}
		if snap.SourceKind != "cache" {
			t.Fatalf("expected pure-Go cache snapshot, got source_kind=%q", snap.SourceKind)
		}
		if called.Load() != 0 {
			t.Fatalf("expected 0 CLI calls when valid refreshed cache exists, got %d", called.Load())
		}
	})

	t.Run("corrupted catalog.bundle.json falls back to bundled catalog in pure Go", func(t *testing.T) {
		cacheDir := t.TempDir()
		t.Setenv("INFERYARD_CATALOG_CACHE_DIR", cacheDir)
		if err := os.WriteFile(filepath.Join(cacheDir, "catalog.bundle.json"), []byte(`{"catalog":{"models":[]}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		var called atomic.Int32
		svc := newMockService(t, func(_ []string) { called.Add(1) })
		snap, apiErr := svc.ModelCatalogForHardware(t.Context(), json.RawMessage(`{"platform":"Linux","memory_total_bytes":34359738368}`))
		if apiErr != nil {
			t.Fatalf("ModelCatalogForHardware failed: %+v", apiErr)
		}
		if snap.SourceKind != "bundled" {
			t.Fatalf("expected bundled fallback snapshot, got source_kind=%q", snap.SourceKind)
		}
		if called.Load() != 0 {
			t.Fatalf("expected 0 CLI calls on corrupted cache fallback, got %d", called.Load())
		}
	})

	t.Run("empty hardware evaluates local hardware in pure Go and updates live snapshot", func(t *testing.T) {
		t.Setenv("INFERYARD_CATALOG_CACHE_DIR", t.TempDir())
		prevLive := LiveModelCatalogSnapshot()
		t.Cleanup(func() { SetLiveModelCatalogSnapshot(prevLive) })
		SetLiveModelCatalogSnapshot(nil)

		var called atomic.Int32
		svc := newMockService(t, func(_ []string) { called.Add(1) })
		snap, apiErr := svc.ModelCatalogForHardware(t.Context(), nil)
		if apiErr != nil {
			t.Fatalf("ModelCatalogForHardware(nil) failed: %+v", apiErr)
		}
		if called.Load() != 0 || len(snap.Families) == 0 || snap.Hardware.Platform == "" {
			t.Fatalf("expected pure-Go local catalog evaluation with 0 CLI calls, got calls=%d families=%d hw=%+v",
				called.Load(), len(snap.Families), snap.Hardware)
		}
		if live := LiveModelCatalogSnapshot(); live == nil || len(live.Families) != len(snap.Families) {
			t.Fatalf("expected live snapshot updated on empty hardware call, got %+v", live)
		}
	})

	t.Run("non-object hardware JSON returns invalid_request without invoking CLI", func(t *testing.T) {
		t.Setenv("INFERYARD_CATALOG_CACHE_DIR", t.TempDir())
		var called atomic.Int32
		svc := newMockService(t, func(_ []string) { called.Add(1) })
		_, apiErr := svc.ModelCatalogForHardware(t.Context(), json.RawMessage(`["not-an-object"]`))
		if apiErr == nil || apiErr.Code != "invalid_request" {
			t.Fatalf("expected invalid_request for non-object hardware JSON, got %+v", apiErr)
		}
		if called.Load() != 0 {
			t.Fatalf("expected 0 CLI calls on invalid hardware JSON, got %d", called.Load())
		}
	})
}
