package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

type comparisonFixture struct {
	root        string
	bundleA     string
	bundleB     string
	leftCore    string
	rightCore   string
	leftSecond  string
	rightSecond string
	modelDir    string
}

func writeComparisonTestBundle(t *testing.T, dst, bundleID, version, taskProtocol string) string {
	t.Helper()
	raw, err := bundles.BundleBytes("zh-smoke")
	if err != nil {
		t.Fatalf("read zh-smoke bundle: %v", err)
	}
	doc, err := ParseJSONObject(raw, "bundle")
	if err != nil {
		t.Fatalf("parse zh-smoke bundle: %v", err)
	}
	cases, _ := asSlice(doc["cases"])
	doc["bundle_id"] = bundleID
	doc["version"] = version
	if taskProtocol != "" {
		doc["task_protocol"] = taskProtocol
	}
	doc["cases"] = cases[:1]
	bBytes, err := canonicaljson.MarshalCompact(doc)
	if err != nil {
		t.Fatalf("marshal bundle %s: %v", bundleID, err)
	}
	if err := os.WriteFile(dst, bBytes, 0o644); err != nil {
		t.Fatalf("write bundle %s: %v", dst, err)
	}
	return dst
}

func writeComparisonLocalConfig(
	t *testing.T,
	resRoot, outFile, family, modelDir, tplPath, tplSHA, bundlePath, bundleVer string,
	intervalSec float64,
	checkEnv bool,
) string {
	t.Helper()
	rtDir := filepath.Join(resRoot, "rt-"+family)
	exePath := makeExecutable(t, filepath.Join(rtDir, "server"), "#!/bin/sh\nexit 0\n")
	exeID, err := HashFile(context.Background(), exePath, "")
	if err != nil {
		t.Fatalf("hash exe: %v", err)
	}
	decl := map[string]any{
		"schema_version":    int64(3),
		"definition":        LocalInstallationDefinition,
		"family":            family,
		"executable":        exePath,
		"working_directory": resRoot,
		"runtime_roots":     []any{rtDir},
		"environment":       map[string]any{"PYTHONDONTWRITEBYTECODE": "1"},
	}
	rtDoc := map[string]any{
		"schema_version": int64(3),
		"definition":     LocalRuntimeDefinition,
		"installation":   decl,
		"python":         nil,
		"roots": []any{
			map[string]any{
				"path": exePath,
				"entries": []any{
					map[string]any{
						"path": filepath.Base(exePath), "sha256": exeID.SHA256,
						"size": exeID.Size, "symlink": nil,
					},
				},
			},
		},
		"unresolved_libraries": []any{},
	}
	rtPath, rtSHA := writeCanonicalJSONFile(t, filepath.Join(resRoot, "runtime-"+family+".json"), rtDoc)

	served := filepath.Base(modelDir)
	var startupArgs []string
	switch family {
	case "mlx-lm":
		startupArgs = []string{"--model", modelDir, "--host", "127.0.0.1", "--port", "8080"}
	case "omlx":
		startupArgs = []string{"serve", "--model-dir", filepath.Dir(modelDir), "--host", "127.0.0.1", "--port", "8080"}
	default:
		t.Fatalf("unsupported fixture family %s", family)
	}
	cfgTOML := fmt.Sprintf(`schema_version = 3
definition = "local-engine-config.v1"

[device]
id = "DEV-COMPARE-1"
client_position = "same_host_native"

[model]
display_name = "Local model"
repo = "local"
revision = "frozen"
kind = "directory"
local_path = %s
packing = "4bit"
template_path = %s
template_sha256 = %s

[engine]
adapter = "local_openai_v1"
family = %s
backend = "metal"
installation_path = %s
installation_sha256 = %s
startup_args = %s
working_directory = %s
served_model = %s
[engine.environment]
PYTHONDONTWRITEBYTECODE = "1"

[endpoint]
url = "http://127.0.0.1:8080"
server_pid = 12345
process_start_ticks = 67890

[bundle]
path = %s
version = %s

[generation]
temperature = 0
max_tokens = 16

[conditions]
context_size = 4096
cache_policy = "unknown"
ac_online = true
profile = "balanced"
governor = "unknown"
epp = "unknown"
model_loaded = true
background_load = "idle"

[execution]
require_fresh_process = true
warmup_count = 0

[safety]
interval_seconds = %v
check_environment = %v

[output]
root = "results"
`,
		quoteTOML(modelDir), quoteTOML(tplPath), quoteTOML(tplSHA),
		quoteTOML(family), quoteTOML(rtPath), quoteTOML(rtSHA),
		stringsJoinTOML(startupArgs), quoteTOML(resRoot), quoteTOML(served),
		quoteTOML(bundlePath), quoteTOML(bundleVer), intervalSec, checkEnv,
	)
	if err := os.WriteFile(outFile, []byte(cfgTOML), 0o644); err != nil {
		t.Fatalf("write config %s: %v", outFile, err)
	}
	return outFile
}

func buildComparisonFixture(t *testing.T) comparisonFixture {
	t.Helper()
	resRoot, err := resolvePath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	modelDir := filepath.Join(resRoot, "models", "demo-4bit")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "weights.safetensors"), []byte("weights"), 0o644); err != nil {
		t.Fatal(err)
	}
	tplPath := filepath.Join(modelDir, "chat_template.jinja")
	tplBytes := []byte("{{ messages }}")
	if err := os.WriteFile(tplPath, tplBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	tplSHA := evidence.SHA256Bytes(tplBytes)

	bundleA := writeComparisonTestBundle(t, filepath.Join(resRoot, "bundle-core.json"), "zh-core-v3", "3.1.0", "")
	bundleB := writeComparisonTestBundle(t, filepath.Join(resRoot, "bundle-pelican.json"), "zh-svg-pelican", "3.0.0", "")

	leftCore := writeComparisonLocalConfig(t, resRoot, filepath.Join(resRoot, "left-core.toml"), "mlx-lm", modelDir, tplPath, tplSHA, bundleA, "3.1.0", 1.0, false)
	rightCore := writeComparisonLocalConfig(t, resRoot, filepath.Join(resRoot, "right-core.toml"), "omlx", modelDir, tplPath, tplSHA, bundleA, "3.1.0", 0.5, true)
	leftSecond := writeComparisonLocalConfig(t, resRoot, filepath.Join(resRoot, "left-pelican.toml"), "mlx-lm", modelDir, tplPath, tplSHA, bundleB, "3.0.0", 1.0, false)
	rightSecond := writeComparisonLocalConfig(t, resRoot, filepath.Join(resRoot, "right-pelican.toml"), "omlx", modelDir, tplPath, tplSHA, bundleB, "3.0.0", 0.5, true)

	return comparisonFixture{
		root: resRoot, bundleA: bundleA, bundleB: bundleB,
		leftCore: leftCore, rightCore: rightCore,
		leftSecond: leftSecond, rightSecond: rightSecond, modelDir: modelDir,
	}
}

func assertContractErr(t *testing.T, err error, wantField, wantSubstr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ContractError(%s, %q), got nil", wantField, wantSubstr)
	}
	var ce *evidence.ContractError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *evidence.ContractError, got %T: %v", err, err)
	}
	if ce.Field != wantField || !strings.Contains(ce.Reason, wantSubstr) {
		t.Fatalf("got ContractError(%q, %q), want (%q, contains %q)", ce.Field, ce.Reason, wantField, wantSubstr)
	}
}
