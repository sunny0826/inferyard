package pages

import (
	"encoding/json"
	"testing"

	"inferyard/studio/internal/l10n"
)

func TestRemoteModelFitBadgeUsesSharedCatalogMath(t *testing.T) {
	const gib = int64(1 << 30)

	// Apple Silicon 16 GiB: effective unified budget is 0.75 * 16 = 12 GiB (NOT 100% RAM).
	apple16 := deviceObject{
		"platform":           "Darwin",
		"os_version":         "15.4",
		"apple_silicon":      true,
		"memory_total_bytes": json.Number("17179869184"),
		"gpu": map[string]any{
			"devices": []any{map[string]any{"vendor": "Apple", "name": "Apple M2", "metal_supported": true}},
		},
	}
	if text, kind := remoteModelFitBadge(nil, apple16, 6*gib); text != l10n.TR("nodes.lib.fit.vram") || kind != stateSuccess {
		t.Fatalf("apple16 6GiB = (%q, %v), want vram/success", text, kind)
	}
	if text, kind := remoteModelFitBadge(nil, apple16, 10*gib); text != l10n.TR("nodes.lib.fit.tight") || kind != stateWarning {
		t.Fatalf("apple16 10GiB = (%q, %v), want tight/warning", text, kind)
	}
	if text, kind := remoteModelFitBadge(nil, apple16, 12*gib); text != l10n.TR("nodes.lib.fit.oom") || kind != stateDanger {
		t.Fatalf("apple16 12GiB must be oom (no 100%% RAM or fake hybrid), got (%q, %v)", text, kind)
	}

	// Dual 12 GiB GPUs + 64 GiB RAM: single best GPU is 12 GiB (NOT summed 24 GiB).
	dualGPU := deviceObject{
		"platform":           "Linux",
		"memory_total_bytes": json.Number("68719476736"),
		"gpu": map[string]any{
			"devices": []any{
				map[string]any{"vendor": "NVIDIA", "name": "RTX 3060", "memory_total_bytes": json.Number("12884901888"), "compute_capability": "8.6"},
				map[string]any{"vendor": "NVIDIA", "name": "RTX 3060", "memory_total_bytes": json.Number("12884901888"), "compute_capability": "8.6"},
			},
		},
	}
	if text, kind := remoteModelFitBadge(nil, dualGPU, 15*gib); text != l10n.TR("nodes.lib.fit.hybrid") || kind != stateInfo {
		t.Fatalf("dual 12GiB GPUs must not sum VRAM to 24GiB; 15GiB model should be hybrid, got (%q, %v)", text, kind)
	}
	if text, kind := remoteModelFitBadge(nil, dualGPU, 60*gib); text != l10n.TR("nodes.lib.fit.oom") || kind != stateDanger {
		t.Fatalf("dualGPU 60GiB = (%q, %v), want oom/danger", text, kind)
	}

	// Empty hardware or non-positive bytes returns empty neutral badge.
	if text, kind := remoteModelFitBadge(nil, nil, 4*gib); text != "" || kind != stateNeutral {
		t.Fatalf("nil hw = (%q, %v), want empty/neutral", text, kind)
	}
	if text, kind := remoteModelFitBadge(nil, apple16, 0); text != "" || kind != stateNeutral {
		t.Fatalf("zero bytes = (%q, %v), want empty/neutral", text, kind)
	}
}

func TestModelCatalogFallbackUsesCanonicalHardwareExtractor(t *testing.T) {
	// Windows GTX 1080 Ti (compute_capability 6.1 < 7.5): must fall back to CPU with 0 VRAM,
	// matching catalog.ExtractHardwareProfile and Python fit.py (NOT CUDA / optimal).
	raw := json.RawMessage(`{
		"hardware": {
			"platform": "Windows",
			"architecture": "amd64",
			"memory_total_bytes": 17179869184,
			"models_disk_free_bytes": 214748364800,
			"gpu": {
				"devices": [
					{
						"vendor": "NVIDIA",
						"name": "NVIDIA GeForce GTX 1080 Ti",
						"memory_total_bytes": 11811160064,
						"compute_capability": "6.1"
					}
				]
			}
		}
	}`)
	s := readyState("models")
	snap := s.modelCatalogSnapshotFor("remote-win-gtx1080ti", raw)
	if snap.Hardware.Backend != "cpu" || snap.Hardware.VRAMBytes != 0 {
		t.Fatalf("expected GTX 1080 Ti compute 6.1 fallback to cpu/0 VRAM, got backend=%q vram=%d", snap.Hardware.Backend, snap.Hardware.VRAMBytes)
	}
	for _, fam := range snap.Families {
		if fam.ID != "qwen3-8b" && fam.ID != "qwen3.5-9b" {
			continue
		}
		for _, v := range fam.Variants {
			if v.Fit.Level == "optimal" {
				t.Fatalf("family %s variant %s must not be marked optimal on GTX 1080 Ti CPU fallback: %+v", fam.ID, v.ID, v.Fit)
			}
		}
	}
}
