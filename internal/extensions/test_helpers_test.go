package extensions

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/adapters"
	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/runtime"
)

type noopSensors struct{}

func (noopSensors) Metadata() map[string]any             { return map[string]any{"sources": []map[string]any{}} }
func (noopSensors) Collect(string, any) []map[string]any { return []map[string]any{} }
func (noopSensors) Close()                               {}

func mockLinuxEnv() map[string]any {
	return map[string]any{
		"platform":            "Linux",
		"architecture":        "x86_64",
		"kernel":              "6.8.0-ext-test",
		"os_release":          map[string]any{"ID": "test", "VERSION_ID": "1"},
		"cpu_flags":           []string{"avx2"},
		"scaling_driver":      "acpi-cpufreq",
		"cpu_model":           "Ext Test CPU",
		"logical_cpus":        int64(4),
		"memory_total_bytes":  int64(16 << 30),
		"mem_available_bytes": int64(12 << 30),
		"ac_online":           true,
		"profile":             "balanced",
		"governor":            "powersave",
		"epp":                 "balance_performance",
		"swap_pages":          map[string]any{"pswpin": int64(0), "pswpout": int64(0)},
		"cpu_policies": map[string]any{
			"source":      "linux.sysfs.cpufreq.policy.v1",
			"online_cpus": []int64{0, 1, 2, 3},
			"policies": []map[string]any{{
				"policy_id":                     "policy0",
				"affected_cpus":                 []int64{0, 1, 2, 3},
				"related_cpus":                  []int64{0, 1, 2, 3},
				"scaling_driver":                "acpi-cpufreq",
				"scaling_governor":              "powersave",
				"energy_performance_preference": "balance_performance",
				"scaling_min_freq":              int64(2000000),
				"scaling_max_freq":              int64(4000000),
			}},
		},
	}
}

type testFixtureEnv struct {
	Root       string
	ConfigPath string
	BundlePath string
	ModelPath  string
	Template   string
	Config     map[string]any
	Bundle     map[string]any
	Loaded     *config.LoadedConfig
}

func writeTestConfigAndBundle(t *testing.T, serverURL string, slots int, apiKeyEnv string) testFixtureEnv {
	t.Helper()
	root := t.TempDir()
	modelPath := filepath.Join(root, "model.gguf")
	binPath := filepath.Join(root, "llama-server")
	tplPath := filepath.Join(root, "chat.jinja")
	libManifestPath := filepath.Join(root, "libs.json")
	outRoot := filepath.Join(root, "results")

	tpl := "{{ messages }}"
	mustWriteFile(t, modelPath, []byte("GGUF-FIXTURE"))
	mustWriteFile(t, binPath, []byte("BIN-FIXTURE"))
	mustWriteFile(t, tplPath, []byte(tpl))
	mustWriteFile(t, libManifestPath, []byte("{}\n"))

	coreBytes, err := bundles.BundleBytes("zh-core")
	if err != nil {
		t.Fatalf("load zh-core bundle: %v", err)
	}
	parsedCore, err := canonicaljson.ParseStrict(coreBytes)
	if err != nil {
		t.Fatalf("parse zh-core: %v", err)
	}
	bundleDoc := deepCopyMap(asMap(parsedCore))
	bundlePath := filepath.Join(root, "bundle.json")
	bundleRaw, err := canonicaljson.MarshalCompact(bundleDoc)
	if err != nil {
		t.Fatalf("marshal bundle: %v", err)
	}
	mustWriteFile(t, bundlePath, bundleRaw)

	binSHA, _, _ := evidence.SHA256File(binPath)
	tplSHA := evidence.SHA256Bytes([]byte(tpl))
	startTicks, tickErr := platforms.ProcessStartTicks(os.Getpid())
	if tickErr != nil || startTicks <= 0 {
		startTicks = 12345
	}
	apiKeyLine := ""
	if apiKeyEnv != "" {
		apiKeyLine = fmt.Sprintf("api_key_env = %q\n", apiKeyEnv)
	}
	cfgTOML := fmt.Sprintf(`schema_version = %d

[device]
id = "TEST-NODE-01"
client_position = "same_host_native"

[model]
repo = "fixture/local"
revision = "v1"
packing = "q4"
display_name = "Test-Model-Q4.gguf"
local_path = %q
template_path = %q
template_sha256 = %q

[engine]
adapter = %q
release = %q
backend = "cpu"
slots_debug = true
binary_path = %q
binary_sha256 = %q
runtime_library_manifest = %q
startup_args = ["-ngl", "0", "-t", "4", "-tb", "4", "--reasoning", "off", "--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0"]

[endpoint]
url = %q
server_pid = %d
process_start_ticks = %d
%s
[generation]
temperature = 0.0
top_p = 1.0
top_k = 40
min_p = 0.0
repeat_penalty = 1.0
presence_penalty = 0.0
seed = 42
seed_support = "supported"
max_tokens = 64
stop = []
reasoning_mode = "off"

[conditions]
context_size = 4096
threads = 4
threads_batch = 4
slots = 1
cache_policy = "disabled"
model_loaded = true
ac_online = true
profile = "balanced"
governor = "powersave"
epp = "balance_performance"
background_load = "isolated test fixture"

[bundle]
path = %q
version = %q

[execution]
concurrency = 1
repeats = 1
order = "fixed"
timeout_seconds = 15
warmup_count = 0
idle_wait_seconds = 5

[telemetry]
interval_ms = 100
baseline_seconds = 0
system_memory_required = true
service_rss_required = false
window_definition = "v1"

[output]
root = %q
min_disk_bytes = 5368709120
min_available_memory_bytes = 1073741824
`,
		evidence.SchemaVersion,
		modelPath, tplPath, tplSHA,
		adapters.LlamaCppAdapterID, adapters.LlamaCppBuild, binPath, binSHA, libManifestPath,
		serverURL, os.Getpid(), startTicks, apiKeyLine,
		bundlePath, asString(bundleDoc["version"]),
		outRoot,
	)
	cfgPath := filepath.Join(root, "config.toml")
	mustWriteFile(t, cfgPath, []byte(cfgTOML))
	loaded, err := config.LoadConfigWithBundle(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfigWithBundle: %v", err)
	}
	resolvedModelPath := asString(asMap(loaded.Config["model"])["local_path"])
	return testFixtureEnv{
		Root: root, ConfigPath: cfgPath, BundlePath: bundlePath, ModelPath: resolvedModelPath,
		Template: tpl, Config: loaded.Config, Bundle: loaded.Bundle, Loaded: loaded,
	}
}

func writeTrialPlanFile(t *testing.T, dir string, cfg, bundle map[string]any, caseIDs []string) (string, map[string]any) {
	t.Helper()
	cfgDig, _ := canonicalDigest(cfg)
	bndDig, _ := canonicalDigest(bundle)
	maxTok, _ := strictInt64(asMap(cfg["generation"])["max_tokens"])
	timeoutSec, _ := strictInt64(asMap(cfg["execution"])["timeout_seconds"])
	minDisk, _ := strictInt64(asMap(cfg["output"])["min_disk_bytes"])
	minMem, _ := strictInt64(asMap(cfg["output"])["min_available_memory_bytes"])
	exp := map[string]any{
		"schema_version": int64(evidence.SchemaVersion),
		"experiment_id":  "exp-ext-v2-test",
		"name":           "Ext v2 test plan",
		"definition_versions": map[string]any{
			"measurement": "phase2.v1", "scoring": "phase2.v3", "comparison": "phase2.v1",
		},
		"execution": map[string]any{
			"concurrency": int64(1), "order": "fixed", "seed": nil,
			"automatic_retries": int64(0), "service_transition": "operator_verified",
		},
		"comparison": map[string]any{"mode": "side-by-side", "factor": nil},
		"budget": map[string]any{
			"max_requests": int64(100), "max_wall_seconds": int64(600),
			"min_disk_bytes": minDisk, "min_available_memory_bytes": minMem,
		},
		"workloads": []any{map[string]any{
			"workload_id": "w1", "purpose": "quality",
			"config":  map[string]any{"path": "config.frozen.json", "sha256": cfgDig},
			"bundle":  map[string]any{"path": "bundle.json", "sha256": bndDig},
			"protocol": map[string]any{"kind": "fixed", "case_ids": caseIDs},
			"repeats": int64(1), "input_target_tokens": nil,
			"output_budget_tokens": maxTok, "timeout_seconds": timeoutSec, "overhead_budget_seconds": 30.0,
		}},
	}
	plan, err := config.CompilePlan(exp)
	if err != nil {
		t.Fatalf("CompilePlan: %v", err)
	}
	raw, _ := canonicaljson.MarshalCompact(plan)
	path := filepath.Join(dir, "trial-plan.json")
	mustWriteFile(t, path, raw)
	return path, plan
}

func mockPreflightFn(cfg, env map[string]any) runtime.PreflightFunc {
	return func(ctx context.Context, _ map[string]any, _ runtime.PreflightOptions) (runtime.PreflightResult, error) {
		ep := asMap(cfg["endpoint"])
		id := map[string]any{
			"origin":       asString(ep["url"]),
			"process":      map[string]any{"pid": ep["server_pid"], "start_ticks": ep["process_start_ticks"]},
			"environment":  deepCopyMap(env),
			"verification": "verified",
		}
		return runtime.PreflightResult{
			Identity: id, Origin: asString(ep["url"]), Environment: deepCopyMap(env),
		}, nil
	}
}

func mustWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
