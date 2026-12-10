package preparation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func TestParityApplyServiceParams(t *testing.T) {
	tmp := t.TempDir()
	psCfg := writeJSONFixture(t, filepath.Join(tmp, "strata-serve.json"), map[string]any{
		"exe": "/bin/strata-poly", "model_name": "ParityPoly", "host": "127.0.0.1", "port": 48857,
	})

	pyScript := `
import json, sys
from pathlib import Path
from inferyard.node.service_probe import apply_service_params, sanitize_extra_args
from inferyard.contracts.validation import json_bytes

case = json.loads(sys.argv[1])
extra = sanitize_extra_args(case["extra_args"], lan_access=case["lan_access"])
argv, ep = apply_service_params(
    case["argv"],
    family=case["family"],
    lan_access=case["lan_access"],
    gpu_layers=case["gpu_layers"],
    threads=case["threads"],
    extra_args=extra,
    port=case["port"],
    service_dir=Path(case["out_dir"]),
)
out = {"argv": argv, "endpoint": ep}
lan_cfg = Path(case["out_dir"]) / "polystrata-lan-config.json"
if lan_cfg.is_file():
    out["lan_config"] = json.loads(lan_cfg.read_text(encoding="utf-8"))
sys.stdout.buffer.write(json_bytes(out))
`

	cases := []struct {
		name   string
		plan   map[string]any
		params ServiceApplyParams
	}{
		{
			name: "llama-cpp-lan-and-flags",
			plan: map[string]any{
				"family":   "llama-cpp",
				"endpoint": "http://127.0.0.1:48857",
				"argv":     []string{"llama-server", "-m", "/m.gguf", "-ngl", "0", "-t", "4", "--host", "127.0.0.1", "--port", "48857"},
			},
			params: ServiceApplyParams{
				LANAccess: true, GPULayers: IntPtr(-1), Threads: IntPtr(8),
				ExtraArgs: []string{"--flash-attn", "-ctk", "q8_0"},
			},
		},
		{
			name: "polystrata-lan-config-rewrite",
			plan: map[string]any{
				"family":   "polystrata",
				"endpoint": "http://127.0.0.1:48858",
				"argv":     []string{"/venv/bin/python", "/poly/serve/server.py", "--engine", "strata", "--config", psCfg, "--host", "127.0.0.1", "--port", "48858"},
			},
			params: ServiceApplyParams{LANAccess: true},
		},
		{
			name: "omlx-extra-args-merge",
			plan: map[string]any{
				"family":   "omlx",
				"endpoint": "http://127.0.0.1:48859",
				"argv":     []string{"omlx", "serve", "--model-dir", "/m", "--host", "127.0.0.1", "--port", "48859", "--base-path", "/old"},
			},
			params: ServiceApplyParams{
				ExtraArgs: []string{"--no-cache", "--memory-guard-gb", "32", "--base-path=/new"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outDir := filepath.Join(tmp, "svc-"+tc.name)
			_ = os.MkdirAll(outDir, 0o755)
			goApplied, err := ApplyServiceParams(tc.plan, outDir, tc.params)
			if err != nil {
				t.Fatalf("Go ApplyServiceParams: %v", err)
			}
			goOut := map[string]any{"argv": goApplied["argv"], "endpoint": goApplied["endpoint"]}
			lanFile := filepath.Join(outDir, "polystrata-lan-config.json")
			if raw, err := os.ReadFile(lanFile); err == nil {
				doc, pErr := canonicaljson.ParseStrict(raw)
				if pErr != nil {
					t.Fatalf("parse lan_config: %v", pErr)
				}
				goOut["lan_config"] = doc
				_ = os.Remove(lanFile)
			}

			port, _ := resolvePlanPort(tc.plan, tc.params.Port)
			pyIn, _ := json.Marshal(map[string]any{
				"argv":       tc.plan["argv"],
				"family":     tc.plan["family"],
				"lan_access": tc.params.LANAccess,
				"gpu_layers": tc.params.GPULayers,
				"threads":    tc.params.Threads,
				"extra_args": tc.params.ExtraArgs,
				"port":       port,
				"out_dir":    outDir,
			})
			pyOut := runPythonParity(t, pyScript, nil, string(pyIn))
			assertCanonicalParity(t, tc.name, goOut, pyOut)
			if !slices.Equal(goOut["argv"].([]string), goApplied["argv"].([]string)) {
				t.Fatal("argv changed")
			}
		})
	}
}
