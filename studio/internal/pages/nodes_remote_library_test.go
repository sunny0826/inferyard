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
