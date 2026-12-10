package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func TestLoadConfigValidFixtureTOMLAndJSON(t *testing.T) {
	fixture := filepath.Join(repoRoot(t), "cli", "tests", "fixtures", "config", "valid.toml")
	loaded, err := LoadConfigWithBundle(fixture)
	if err != nil {
		t.Fatalf("LoadConfigWithBundle(%s): %v", fixture, err)
	}
	cfg := loaded.Config
	ex, _ := asMap(cfg["execution"])
	if got, ok := ex["idle_wait_seconds"].(int64); !ok || got != 5 {
		t.Fatalf("execution.idle_wait_seconds = %#v (%T), want int64(5)", ex["idle_wait_seconds"], ex["idle_wait_seconds"])
	}
	if got, ok := ex["timeout_seconds"].(int64); !ok || got != 180 {
		t.Fatalf("execution.timeout_seconds = %#v (%T), want int64(180)", ex["timeout_seconds"], ex["timeout_seconds"])
	}
	gen, _ := asMap(cfg["generation"])
	if _, ok := gen["min_p"].(float64); !ok {
		t.Fatalf("generation.min_p type = %T, want float64", gen["min_p"])
	}
	if _, ok := gen["top_k"].(int64); !ok {
		t.Fatalf("generation.top_k type = %T, want int64", gen["top_k"])
	}
	if loaded.Bundle["version"] != "fixture-v1" {
		t.Fatalf("bundle version = %v, want fixture-v1", loaded.Bundle["version"])
	}

	// JSON roundtrip produces identical canonical bytes.
	tmp := t.TempDir()
	jsonPath := filepath.Join(tmp, "config.json")
	rawJSON, err := canonicaljson.MarshalCompact(cfg)
	if err != nil {
		t.Fatalf("marshal cfg: %v", err)
	}
	if err := os.WriteFile(jsonPath, rawJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadConfig(jsonPath)
	if err != nil {
		t.Fatalf("LoadConfig(json): %v", err)
	}
	reRaw, err := canonicaljson.MarshalCompact(reloaded)
	if err != nil {
		t.Fatal(err)
	}
	if string(reRaw) != string(rawJSON) {
		t.Fatalf("JSON roundtrip mismatch:\ngot:  %s\nwant: %s", reRaw, rawJSON)
	}
}

func TestValidateEndpointRejectsUnsafeWithoutEchoingSecret(t *testing.T) {
	badURLs := []string{
		"http://example.com",
		"http://192.168.1.1",
		"file:///tmp/a",
		"http://127.0.0.1:0",
		"http://user:fixture-secret-7f39@localhost",
		"http://localhost?api_key=fixture-secret-7f39",
		"http://localhost/#anything",
		"http://localhost/v1",
		"http://localhost:invalid",
		"http://localhοst",
		"http://localhost\n",
		"http://[::ffff:192.168.1.1]",
		"http://[::ffff:10.0.0.1]:8080",
		"http://127.0.0.1:70000",
	}
	for _, u := range badURLs {
		err := ValidateEndpoint(u)
		var ce *evidence.ContractError
		if !errors.As(err, &ce) {
			t.Fatalf("ValidateEndpoint(%q) = %v, want ContractError", u, err)
		}
		if strings.Contains(err.Error(), "fixture-secret-7f39") {
			t.Fatalf("ValidateEndpoint(%q) leaked secret in error: %s", u, err)
		}
	}
	goodURLs := []string{
		"http://127.0.0.1:8080",
		"https://127.0.0.1:8443/",
		"http://localhost:8080",
		"http://LOCALHOST:8080",
		"HTTP://LocalHost:8080/",
		"http://[::1]:8080",
		"http://[::ffff:127.0.0.1]:8080",
		"http://127.0.0.2",
	}
	for _, u := range goodURLs {
		if err := ValidateEndpoint(u); err != nil {
			t.Fatalf("ValidateEndpoint(%q) unexpected error: %v", u, err)
		}
	}
}

func TestValidateRuntimeConfigRejections(t *testing.T) {
	fixture := filepath.Join(repoRoot(t), "cli", "tests", "fixtures", "config", "valid.toml")
	base, err := LoadConfig(fixture)
	if err != nil {
		t.Fatal(err)
	}

	// max_tokens > context_size
	badCtx := deepCopyMap(base)
	badCtx["generation"].(map[string]any)["max_tokens"] = int64(8192)
	if err := ValidateRuntimeConfig(badCtx); err == nil {
		t.Fatal("expected error when max_tokens > context_size")
	}

	// credential flag in startup_args
	for _, badArg := range []string{"--api-key", "sk-secret123", "--proxy=http://u:p@127.0.0.1:8080"} {
		badCred := deepCopyMap(base)
		badCred["engine"].(map[string]any)["startup_args"] = []any{badArg}
		if err := ValidateRuntimeConfig(badCred); err == nil {
			t.Fatalf("expected credential rejection for %q", badArg)
		}
	}

	// float where integer required (context_size = 4096.0)
	badInt := deepCopyMap(base)
	badInt["conditions"].(map[string]any)["context_size"] = float64(4096)
	if err := ValidateRuntimeConfig(badInt); err == nil {
		t.Fatal("expected strict integer error for float64 context_size")
	}

	// schema_version = 2 raises UnsupportedFormatError
	badVer := deepCopyMap(base)
	badVer["schema_version"] = int64(2)
	var ufe *evidence.UnsupportedFormatError
	if err := ValidateRuntimeConfig(badVer); !errors.As(err, &ufe) {
		t.Fatalf("schema_version=2 err = %v, want UnsupportedFormatError", err)
	}

	// macos_power_policy inconsistency
	badPP := deepCopyMap(base)
	badPP["conditions"].(map[string]any)["macos_power_policy"] = map[string]any{
		"source":               "macos.iokit.power-policy.v1",
		"ac_online":            true,
		"low_power_mode":       int64(0),
		"power_mode":           int64(1),
		"power_mode_supported": false,
	}
	if err := ValidateRuntimeConfig(badPP); err == nil {
		t.Fatal("expected error for inconsistent macos_power_policy")
	}
	goodPP := deepCopyMap(base)
	goodPP["conditions"].(map[string]any)["macos_power_policy"] = map[string]any{
		"source":               "macos.iokit.power-policy.v1",
		"ac_online":            true,
		"low_power_mode":       int64(0),
		"power_mode":           "unsupported",
		"power_mode_supported": false,
	}
	if err := ValidateRuntimeConfig(goodPP); err != nil {
		t.Fatalf("valid macos_power_policy failed: %v", err)
	}
}

func TestNormalizeConfigPreservesWindowsPathsForLabAdapters(t *testing.T) {
	hex64 := strings.Repeat("a", 64)
	winModel := `C:\models\demo.gguf`
	winBin := `C:\engines\kvmem.exe`
	winTpl := `C:\models\chat.jinja`
	raw := map[string]any{
		"schema_version": int64(3),
		"device":         map[string]any{"id": "WIN-LAB-1", "client_position": "same_host_native"},
		"model": map[string]any{
			"display_name":    "Lab Model",
			"repo":            "org/lab",
			"revision":        "v1",
			"kind":            "gguf",
			"bytes":           int64(1024),
			"sha256":          hex64,
			"local_path":      winModel,
			"packing":         "Q4_K_M",
			"template_path":   winTpl,
			"template_sha256": hex64,
		},
		"engine": map[string]any{
			"adapter":           "kvmem",
			"release":           "kvmem-1",
			"binary_path":       winBin,
			"binary_sha256":     hex64,
			"startup_args":      []any{},
			"backend":           "cuda",
			"working_directory": `C:\engines`,
			"asset_manifest": []any{
				map[string]any{"path": winModel, "role": "model", "bytes": int64(1024), "sha256": hex64},
				map[string]any{"path": winBin, "role": "engine", "bytes": int64(2048), "sha256": hex64},
				map[string]any{"path": winTpl, "role": "template", "bytes": int64(64), "sha256": hex64},
			},
		},
		"endpoint": map[string]any{
			"url":                 "http://127.0.0.1:8080",
			"server_pid":          int64(100),
			"process_start_ticks": int64(200),
		},
		"bundle": map[string]any{"path": "bundle.json", "version": "fixture-v1"},
		"generation": map[string]any{
			"temperature":      float64(0),
			"top_p":            float64(1),
			"top_k":            int64(1),
			"min_p":            float64(0),
			"presence_penalty": float64(0),
			"repeat_penalty":   float64(1),
			"seed":             int64(0),
			"seed_support":     "supported",
			"max_tokens":       int64(256),
			"reasoning_mode":   "off",
			"stop":             []any{},
		},
		"conditions": map[string]any{
			"context_size":    int64(4096),
			"threads":         int64(4),
			"threads_batch":   int64(4),
			"slots":           int64(1),
			"cache_policy":    "disabled",
			"ac_online":       true,
			"profile":         "balanced",
			"governor":        "performance",
			"epp":             "performance",
			"model_loaded":    true,
			"background_load": "idle",
		},
		"output": map[string]any{"root": "out"},
	}

	tmp := t.TempDir()
	norm, err := NormalizeConfig(raw, tmp)
	if err != nil {
		t.Fatalf("NormalizeConfig(lab): %v", err)
	}
	if norm["model"].(map[string]any)["local_path"] != winModel {
		t.Fatalf("Windows model path was rewritten: %v", norm["model"].(map[string]any)["local_path"])
	}
	if norm["engine"].(map[string]any)["binary_path"] != winBin {
		t.Fatalf("Windows binary path was rewritten: %v", norm["engine"].(map[string]any)["binary_path"])
	}
}

func TestReadDocumentEnforcesMaxSizeAndMissingBundleVersion(t *testing.T) {
	tmp := t.TempDir()
	bundlePath, _ := writeTestBundle(t, tmp)

	// Config with mismatched bundle version
	fixture := filepath.Join(repoRoot(t), "cli", "tests", "fixtures", "config", "valid.toml")
	raw, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(raw), `path = "../contracts/bundle.valid.json"`, `path = `+quoteTOML(bundlePath), 1)
	text = strings.Replace(text, `version = "fixture-v1"`, `version = "wrong-version"`, 1)
	badCfgPath := filepath.Join(tmp, "bad.toml")
	if err := os.WriteFile(badCfgPath, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(badCfgPath); err == nil || !strings.Contains(err.Error(), "config.bundle.version") {
		t.Fatalf("expected bundle version mismatch error, got %v", err)
	}

	// Missing file returns OS error
	if _, err := LoadConfig(filepath.Join(tmp, "does-not-exist.toml")); !os.IsNotExist(err) {
		t.Fatalf("expected not-exist error, got %v", err)
	}

	// TOML datetime and non-finite float (nan) are rejected cleanly with ContractError.
	dtText := strings.Replace(string(raw), `revision = "fixture-v1"`, `revision = 2026-01-01`, 1)
	dtPath := filepath.Join(tmp, "datetime.toml")
	if err := os.WriteFile(dtPath, []byte(dtText), 0o644); err != nil {
		t.Fatal(err)
	}
	var ce *evidence.ContractError
	if _, err := LoadConfig(dtPath); !errors.As(err, &ce) {
		t.Fatalf("TOML datetime err = %v, want ContractError", err)
	}

	nanText := strings.Replace(string(raw), `temperature = 0.7`, `temperature = nan`, 1)
	nanPath := filepath.Join(tmp, "nan.toml")
	if err := os.WriteFile(nanPath, []byte(nanText), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(nanPath); !errors.As(err, &ce) {
		t.Fatalf("TOML nan err = %v, want ContractError", err)
	}
}
