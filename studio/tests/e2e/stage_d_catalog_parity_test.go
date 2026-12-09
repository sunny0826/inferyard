package e2e

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"inferyard/studio/internal/catalog"
)

type catalogParityCase struct {
	Name         string                   `json:"name"`
	HardwareJSON json.RawMessage          `json:"hardware"`
	Options      catalogParityCaseOptions `json:"options"`
}

type catalogParityCaseOptions struct {
	Intent         string `json:"intent"`
	Curation       string `json:"curation"`
	Engine         string `json:"engine"`
	OnlyCompatible bool   `json:"only_compatible"`
}

const pythonCatalogParityDriver = `
import json, sys
from pathlib import Path
from inferyard.catalog.fit import recommend_catalog
from inferyard.catalog.loader import load_catalog

payload = json.loads(sys.stdin.read())
cat = load_catalog(models_dir=Path(payload["models_dir"]), use_cache=False)
out = {}
for case in payload["cases"]:
    hw = case["hardware"]
    if isinstance(hw, dict) and isinstance(hw.get("hardware"), dict):
        hw = hw["hardware"]
    opts = case["options"]
    out[case["name"]] = recommend_catalog(
        cat,
        hw,
        intent=opts.get("intent") or "all",
        curation=opts.get("curation") or "all",
        engine=opts.get("engine") or "all",
        only_compatible=bool(opts.get("only_compatible", False)),
    )
sys.stdout.write(json.dumps(out))
`

func runPythonCatalogParity(t *testing.T, modelsDir string, cases []catalogParityCase) map[string]catalog.RecommendationSnapshot {
	t.Helper()
	project := filepath.Join(repoRoot(t), "cli")
	inputBytes, err := json.Marshal(map[string]any{"models_dir": modelsDir, "cases": cases})
	if err != nil {
		t.Fatal(err)
	}
	var cmd *exec.Cmd
	for _, rel := range []string{filepath.Join(".venv", "bin", "python"), filepath.Join(".venv", "Scripts", "python.exe")} {
		cand := filepath.Join(project, rel)
		if _, statErr := os.Stat(cand); statErr == nil {
			cmd = exec.CommandContext(t.Context(), cand, "-c", pythonCatalogParityDriver)
			break
		}
	}
	if cmd == nil {
		uv, err := resolvePath("uv")
		if err != nil {
			skipOrFailOnCI(t, "python venv or uv required for catalog parity test")
		}
		cmd = exec.CommandContext(t.Context(), uv, "run", "--project", project, "--frozen", "python", "-c", pythonCatalogParityDriver)
	}
	cmd.Dir = project
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	cmd.Stdin = bytes.NewReader(inputBytes)
	stdout, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			t.Fatalf("python parity runner failed: %v\nstderr: %s", err, exitErr.Stderr)
		}
		t.Fatalf("python parity runner failed: %v", err)
	}
	var parsed map[string]catalog.RecommendationSnapshot
	if err := json.Unmarshal(stdout, &parsed); err != nil {
		t.Fatalf("decode python parity output: %v", err)
	}
	return parsed
}

func stageDCatalogParityCases() []catalogParityCase {
	return []catalogParityCase{
		{
			Name: "apple_m3_max_64gb",
			HardwareJSON: json.RawMessage(`{
				"platform":"Darwin","architecture":"arm64","os_version":"15.4","apple_silicon":true,
				"memory_total_bytes":68719476736,"memory_available_bytes":51539607552,
				"models_disk_free_bytes":549755813888,
				"gpu":{"devices":[{"vendor":"Apple","name":"Apple M3 Max","metal_supported":true}]}
			}`),
		},
		{
			Name: "apple_m2_16gb",
			HardwareJSON: json.RawMessage(`{
				"platform":"Darwin","architecture":"arm64","os_version":"15.2","apple_silicon":true,
				"memory_total_bytes":17179869184,"memory_available_bytes":11811160064,
				"models_disk_free_bytes":107374182400,
				"gpu":{"devices":[{"vendor":"Apple","name":"Apple M2","metal_supported":true}]}
			}`),
		},
		{
			Name: "linux_rtx4090_24gb_64gb_ram",
			HardwareJSON: json.RawMessage(`{
				"platform":"Linux","architecture":"amd64",
				"memory_total_bytes":68719476736,"memory_available_bytes":55834574848,
				"disk_free_bytes":1099511627776,
				"gpu":{"devices":[{"vendor":"NVIDIA","name":"NVIDIA GeForce RTX 4090","memory_total_bytes":25769803776,"compute_capability":"8.9"}]}
			}`),
		},
		{
			Name: "windows_rtx3060_12gb_32gb_ram",
			HardwareJSON: json.RawMessage(`{
				"platform":"Windows","architecture":"amd64",
				"memory_total_bytes":34359738368,"memory_available_bytes":25769803776,
				"models_disk_free_bytes":536870912000,
				"gpu":{"devices":[{"vendor":"NVIDIA","name":"NVIDIA GeForce RTX 3060","memory_total_bytes":12884901888,"compute_capability":"8.6"}]}
			}`),
		},
		{
			Name: "linux_amd_radeon_16gb",
			HardwareJSON: json.RawMessage(`{
				"platform":"Linux","architecture":"amd64",
				"memory_total_bytes":68719476736,"memory_available_bytes":53687091200,
				"disk_free_bytes":549755813888,
				"gpu":{"devices":[{"vendor":"AMD","name":"AMD Radeon RX 7800 XT","memory_total_bytes":17179869184,"arch_family":"gfx1101"}]}
			}`),
		},
		{
			Name: "linux_cpu_only_32gb",
			HardwareJSON: json.RawMessage(`{
				"platform":"Linux","architecture":"amd64",
				"memory_total_bytes":34359738368,"memory_available_bytes":27917287424,
				"disk_free_bytes":214748364800,
				"gpu":{"devices":[]}
			}`),
		},
		{
			Name: "linux_rtx4090_fast_compatible_filter",
			HardwareJSON: json.RawMessage(`{
				"hardware":{
					"platform":"Linux","architecture":"amd64",
					"memory_total_bytes":68719476736,"disk_free_bytes":214748364800,
					"gpu":{"devices":[{"vendor":"NVIDIA","name":"NVIDIA GeForce RTX 4090","memory_total_bytes":25769803776,"compute_capability":"8.9"}]}
				}
			}`),
			Options: catalogParityCaseOptions{Intent: "fast", Curation: "verified", OnlyCompatible: true},
		},
		{
			Name: "windows_low_disk_and_old_nvidia_fallback",
			HardwareJSON: json.RawMessage(`{
				"platform":"Windows","architecture":"amd64",
				"memory_total_bytes":68719476736,"disk_free_bytes":10737418240,
				"gpu":{"devices":[{"vendor":"NVIDIA","name":"GTX 1080 Ti","memory_total_bytes":11811160064,"compute_capability":"6.1"}]}
			}`),
		},
		{
			Name: "apple_m3_max_64gb_mlx_filter",
			HardwareJSON: json.RawMessage(`{
				"platform":"Darwin","architecture":"arm64","os_version":"15.4","apple_silicon":true,
				"memory_total_bytes":68719476736,"memory_available_bytes":51539607552,
				"models_disk_free_bytes":549755813888,
				"gpu":{"devices":[{"vendor":"Apple","name":"Apple M3 Max","metal_supported":true}]}
			}`),
			Options: catalogParityCaseOptions{Engine: "mlx-lm", OnlyCompatible: true},
		},
	}
}

func assertCatalogSnapshotParity(t *testing.T, name string, got, want catalog.RecommendationSnapshot) {
	t.Helper()
	if !reflect.DeepEqual(got.Hardware, want.Hardware) {
		t.Fatalf("[%s] hardware mismatch:\n got=%+v\nwant=%+v", name, got.Hardware, want.Hardware)
	}
	if !reflect.DeepEqual(got.Stats, want.Stats) {
		t.Fatalf("[%s] stats mismatch:\n got=%+v\nwant=%+v", name, got.Stats, want.Stats)
	}
	if !reflect.DeepEqual(got.Spotlight, want.Spotlight) {
		t.Fatalf("[%s] spotlight mismatch:\n got=%+v\nwant=%+v", name, got.Spotlight, want.Spotlight)
	}
	if !reflect.DeepEqual(got.PendingForHardware, want.PendingForHardware) {
		t.Fatalf("[%s] pending_for_hardware mismatch:\n got=%+v\nwant=%+v", name, got.PendingForHardware, want.PendingForHardware)
	}
	if len(got.Families) != len(want.Families) {
		t.Fatalf("[%s] families len=%d, want %d", name, len(got.Families), len(want.Families))
	}
	for i := range want.Families {
		gf, wf := got.Families[i], want.Families[i]
		if gf.ID != wf.ID || gf.CurationTier != wf.CurationTier || len(gf.Variants) != len(wf.Variants) {
			t.Fatalf("[%s] family[%d] header mismatch: got=(%s,%s,%d) want=(%s,%s,%d)",
				name, i, gf.ID, gf.CurationTier, len(gf.Variants), wf.ID, wf.CurationTier, len(wf.Variants))
		}
		if !reflect.DeepEqual(gf.BestVariant, wf.BestVariant) {
			t.Fatalf("[%s] family %s best_variant mismatch:\n got=%+v\nwant=%+v", name, wf.ID, gf.BestVariant, wf.BestVariant)
		}
		for j := range wf.Variants {
			if !reflect.DeepEqual(gf.Variants[j], wf.Variants[j]) {
				t.Fatalf("[%s] family %s variant[%d] (%s) mismatch:\n got=%+v\nwant=%+v",
					name, wf.ID, j, wf.Variants[j].ID, gf.Variants[j], wf.Variants[j])
			}
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("[%s] full snapshot deep-equal mismatch", name)
	}
}

func TestStageDCatalogCrossLanguageParity(t *testing.T) {
	modelsDir := filepath.Join(repoRoot(t), "models")
	cases := stageDCatalogParityCases()
	pyResults := runPythonCatalogParity(t, modelsDir, cases)

	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			want, ok := pyResults[tc.Name]
			if !ok {
				t.Fatalf("missing python parity result for %s", tc.Name)
			}
			got, err := catalog.BuildRecommendationSnapshot(modelsDir, tc.HardwareJSON, catalog.RecommendOptions{
				Intent:         tc.Options.Intent,
				Curation:       tc.Options.Curation,
				Engine:         tc.Options.Engine,
				OnlyCompatible: tc.Options.OnlyCompatible,
			})
			if err != nil {
				t.Fatalf("BuildRecommendationSnapshot(%s): %v", tc.Name, err)
			}
			assertCatalogSnapshotParity(t, tc.Name, got, want)
		})
	}
}
