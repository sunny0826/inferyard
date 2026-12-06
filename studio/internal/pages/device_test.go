package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"inferyard/studio/internal/l10n"
)

func TestDeviceGPUVRAMSharedHostMemoryOmitsUnknownPrefix(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			t.Cleanup(l10n.SetTestLocale(locale))
			wantShared := l10n.TR("device.label.shared_host_memory")
			wantMissing := l10n.TR("common.unknown")
			wantNotMeasured := l10n.TR("device.label.not_measured")

			appleWithMissing := deviceObject{
				"name":               "Apple M4 Pro",
				"memory_kind":        "shared_host",
				"memory_total_bytes": nil,
				"missing": map[string]any{
					"memory_total_bytes": "shared_host_memory",
				},
			}
			if got := deviceGPUVRAMFor(nil, appleWithMissing); got != wantShared {
				t.Fatalf("[%s] apple GPU VRAM = %q, want %q", locale, got, wantShared)
			}
			if got := deviceMeasurement(appleWithMissing, "memory_total_bytes", true); got != wantShared {
				t.Fatalf("[%s] deviceMeasurement(shared_host_memory) = %q, want %q", locale, got, wantShared)
			}

			previewFixture := deviceObject{
				"name": "Apple M4 Pro",
				"missing": map[string]any{
					"memory_total_bytes": "shared_host_memory",
				},
			}
			if got := deviceGPUVRAMFor(nil, previewFixture); got != wantShared || strings.Contains(got, wantMissing) {
				t.Fatalf("[%s] preview fixture VRAM = %q, want %q without %q", locale, got, wantShared, wantMissing)
			}

			sharedKindOnly := deviceObject{
				"name":        "Apple M4 Pro",
				"memory_kind": "shared_host",
			}
			if got := deviceGPUVRAMFor(nil, sharedKindOnly); got != wantShared {
				t.Fatalf("[%s] shared_host memory_kind VRAM = %q, want %q", locale, got, wantShared)
			}

			unmeasured := deviceObject{
				"name":               "Intel UHD",
				"memory_kind":        "unmeasured",
				"memory_total_bytes": nil,
				"missing": map[string]any{
					"memory_total_bytes": "not_measured",
				},
			}
			wantUnmeasured := wantMissing + " — " + wantNotMeasured
			if got := deviceGPUVRAMFor(nil, unmeasured); got != wantUnmeasured {
				t.Fatalf("[%s] unmeasured GPU VRAM = %q, want %q", locale, got, wantUnmeasured)
			}

			discrete := deviceObject{
				"name":               "NVIDIA GeForce RTX 4090",
				"memory_total_bytes": json.Number("25769803776"),
			}
			if got := deviceGPUVRAMFor(nil, discrete); got != "24.00 GiB" {
				t.Fatalf("[%s] discrete GPU VRAM = %q, want 24.00 GiB", locale, got)
			}
		})
	}
}
