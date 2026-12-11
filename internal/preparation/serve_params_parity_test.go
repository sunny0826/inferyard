package preparation

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func TestApplyServiceParams(t *testing.T) {
	tmp := t.TempDir()
	psCfg := writeJSONFixture(t, filepath.Join(tmp, "strata-serve.json"), map[string]any{
		"exe": "/bin/strata-poly", "model_name": "ParityPoly", "host": "127.0.0.1", "port": 48857,
	})

	cases := []struct {
		name         string
		plan         map[string]any
		params       ServiceApplyParams
		wantEndpoint string
		wantArgv     []string
		wantLANHost  string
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
			wantEndpoint: "http://0.0.0.0:48857",
			wantArgv: []string{
				"llama-server", "-m", "/m.gguf", "--n-gpu-layers", "-1", "--threads", "8",
				"--host", "0.0.0.0", "--port", "48857", "-ctk", "q8_0", "--flash-attn",
			},
		},
		{
			name: "polystrata-lan-config-rewrite",
			plan: map[string]any{
				"family":   "polystrata",
				"endpoint": "http://127.0.0.1:48858",
				"argv":     []string{"/venv/bin/python", "/poly/serve/server.py", "--engine", "strata", "--config", psCfg, "--host", "127.0.0.1", "--port", "48858"},
			},
			params:       ServiceApplyParams{LANAccess: true},
			wantEndpoint: "http://0.0.0.0:48858",
			wantLANHost:  "0.0.0.0",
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
			wantEndpoint: "http://127.0.0.1:48859",
			wantArgv: []string{
				"omlx", "serve", "--model-dir", "/m", "--host", "127.0.0.1", "--port", "48859",
				"--base-path", "/new", "--memory-guard-gb", "32", "--no-cache",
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
			if gotEp, _ := goApplied["endpoint"].(string); gotEp != tc.wantEndpoint {
				t.Fatalf("endpoint = %q, want %q", gotEp, tc.wantEndpoint)
			}
			gotArgv, _ := goApplied["argv"].([]string)
			if tc.wantArgv != nil && !slices.Equal(gotArgv, tc.wantArgv) {
				t.Fatalf("argv = %#v\nwant   %#v", gotArgv, tc.wantArgv)
			}
			lanFile := filepath.Join(outDir, "polystrata-lan-config.json")
			if tc.wantLANHost != "" {
				raw, err := os.ReadFile(lanFile)
				if err != nil {
					t.Fatalf("expected polystrata-lan-config.json: %v", err)
				}
				doc, pErr := canonicaljson.ParseStrict(raw)
				if pErr != nil {
					t.Fatalf("parse lan_config: %v", pErr)
				}
				lanMap := doc.(map[string]any)
				if lanMap["host"] != tc.wantLANHost {
					t.Fatalf("lan_config host = %v, want %q", lanMap["host"], tc.wantLANHost)
				}
				if !slices.Contains(gotArgv, lanFile) {
					t.Fatalf("expected rewritten config %q in argv %#v", lanFile, gotArgv)
				}
				if !slices.Contains(gotArgv, "0.0.0.0") {
					t.Fatalf("expected --host 0.0.0.0 in argv %#v", gotArgv)
				}
			} else if _, err := os.Stat(lanFile); err == nil {
				t.Fatalf("unexpected polystrata-lan-config.json for %s", tc.name)
			}
		})
	}
}
