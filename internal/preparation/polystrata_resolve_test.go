package preparation

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func TestResolvePolystrataModelDirectAndRebind(t *testing.T) {
	tmp := t.TempDir()
	polyRoot := filepath.Join(tmp, "polystrata-v0.2.20")
	pyExe, polyExe, _ := makePolystrataLayout(t, polyRoot, "Darwin", true)
	polyRootReal, _ := evidence.ResolvePathStrict(polyRoot)
	polyExeReal, _ := evidence.ResolvePathStrict(polyExe)

	inst := map[string]any{
		"family":            "polystrata",
		"executable":        pyExe,
		"working_directory": polyRootReal,
		"runtime_roots":     []string{filepath.Join(polyRootReal, "terminal", "engine-poly"), filepath.Join(polyRootReal, "terminal", "engine")},
		"environment":       map[string]any{},
	}

	// 1. Direct GGUF with supported arch (gemma4) + sibling tokenizer pack.
	gguf := writeTestGGUF(t, filepath.Join(tmp, "models", "gemma4-q4.gguf"), 12,
		ggufKV{"general.name", "Gemma4-Test"},
		ggufKV{"general.architecture", "gemma4"},
		ggufKV{"gemma4.context_length", uint32(16384)},
		ggufKV{"gemma4.block_count", uint32(8)},
	)
	tokDir := filepath.Join(tmp, "models", "tokenizer")
	writeBytes(t, filepath.Join(tokDir, "vocab.json"), []byte("{}"), 0o644)
	tokDirReal, _ := evidence.ResolvePathStrict(tokDir)

	outDir := filepath.Join(tmp, "out-direct")
	_ = os.MkdirAll(outDir, 0o755)
	res, err := ResolvePolystrataModel(PolystrataResolveOptions{
		Installation:   inst,
		ModelInput:     gguf,
		OutDir:         outDir,
		ContextSize:    IntPtr(4096),
		System:         "Darwin",
		Port:           48857,
		ManagedLogPath: filepath.Join(outDir, "strata-engine.log"),
	})
	if err != nil {
		t.Fatalf("ResolvePolystrataModel direct gguf: %v", err)
	}
	if res.DerivedConfig == nil || res.Backend != "metal" || res.ServedModel != "Gemma4-Test" || res.FallbackTokenizer != tokDirReal {
		t.Fatalf("unexpected direct resolution: %+v", res)
	}
	if res.DerivedConfig["exe"] != polyExeReal || res.DerivedConfig["tokenizer"] != tokDirReal {
		t.Fatalf("unexpected derived config: %+v", res.DerivedConfig)
	}

	// Unsupported GGUF arch rejected.
	badGGUF := writeTestGGUF(t, filepath.Join(tmp, "models", "llama.gguf"), 12,
		ggufKV{"general.name", "Llama"},
		ggufKV{"general.architecture", "llama"},
		ggufKV{"llama.context_length", uint32(8192)},
	)
	_, err = ResolvePolystrataModel(PolystrataResolveOptions{
		Installation: inst, ModelInput: badGGUF, OutDir: outDir, ContextSize: IntPtr(4096), System: "Darwin",
	})
	assertPrepReason(t, err, "polystrata_gguf_architecture_unsupported")

	// 2. Existing strata-*.json with old checkout exe + vision + include_vision=false stripping.
	oldRoot := filepath.Join(tmp, "old-polystrata")
	oldExe := writeBytes(t, filepath.Join(oldRoot, "terminal", "engine-poly", "strata-poly"), []byte("old"), 0o755)
	oldVis := writeBytes(t, filepath.Join(oldRoot, "terminal", "engine-poly", "strata-vision"), []byte("oldv"), 0o755)
	cfgPath := writeJSONFixture(t, filepath.Join(tmp, "pack", "strata-gemma4.json"), map[string]any{
		"engine":     "strata-poly",
		"exe":        oldExe,
		"cwd":        oldRoot,
		"model_name": "Gemma4-Pack",
		"args":       []string{"--model", gguf, "--max-context", "8192", "--vision"},
		"vision":     map[string]any{"exe": oldVis},
	})

	// With include_vision=true: rebinds exe & vision.exe to current installation.
	resVis, err := ResolvePolystrataModel(PolystrataResolveOptions{
		Installation: inst, ModelInput: cfgPath, OutDir: outDir,
		ContextSize: IntPtr(4096), System: "Darwin", IncludeVision: BoolPtr(true),
	})
	if err != nil {
		t.Fatalf("ResolvePolystrataModel rebind with vision: %v", err)
	}
	if resVis.DerivedConfig == nil || resVis.DerivedConfig["exe"] != polyExeReal {
		t.Fatalf("expected exe rebound to %s, got %+v", polyExeReal, resVis.DerivedConfig)
	}
	vMap, ok := resVis.DerivedConfig["vision"].(map[string]any)
	if !ok || !strings.HasSuffix(strVal(vMap["exe"]), "strata-vision") || !strings.HasPrefix(strVal(vMap["exe"]), polyRootReal) {
		t.Fatalf("expected vision.exe rebound into %s, got %+v", polyRootReal, vMap)
	}

	// With include_vision=false: strips vision field and --vision arg.
	resNoVis, err := ResolvePolystrataModel(PolystrataResolveOptions{
		Installation: inst, ModelInput: cfgPath, OutDir: outDir,
		ContextSize: IntPtr(4096), System: "Darwin", IncludeVision: BoolPtr(false),
	})
	if err != nil {
		t.Fatalf("ResolvePolystrataModel include_vision=false: %v", err)
	}
	if _, hasVis := resNoVis.DerivedConfig["vision"]; hasVis {
		t.Fatalf("expected vision stripped: %+v", resNoVis.DerivedConfig)
	}
	if slices.Contains(resNoVis.DerivedConfig["args"].([]string), "--vision") {
		t.Fatalf("expected --vision arg stripped: %+v", resNoVis.DerivedConfig["args"])
	}

	// Plaintext credential rejected.
	credCfg := writeJSONFixture(t, filepath.Join(tmp, "pack-cred", "strata-cred.json"), map[string]any{
		"engine": "strata-poly", "exe": polyExeReal, "api_key": "sk-secret",
		"args": []string{"--model", gguf, "--max-context", "4096"},
	})
	_, err = ResolvePolystrataModel(PolystrataResolveOptions{
		Installation: inst, ModelInput: credCfg, OutDir: outDir, ContextSize: IntPtr(4096), System: "Darwin",
	})
	assertPrepReason(t, err, "polystrata_plaintext_credential_rejected")
}

func TestResolveStrataFamilyIsolationAndServePlanDigest(t *testing.T) {
	tmp := t.TempDir()
	strataRoot := filepath.Join(tmp, "strata-v0.2.26")
	pyExe, strataExe, termDir := makeStrataVersionedLayout(t, strataRoot, "Darwin")
	strataRootReal, _ := evidence.ResolvePathStrict(strataRoot)
	strataExeReal, _ := evidence.ResolvePathStrict(strataExe)
	termDirReal, _ := evidence.ResolvePathStrict(termDir)

	instFile := writeTestInstallation(
		t, filepath.Join(strataRoot, "installation.json"),
		"strata", pyExe, strataRootReal,
		[]string{filepath.Join(strataRootReal, "terminal", "engine"), filepath.Join(termDirReal, "serve")},
		"", nil,
	)

	packDir := filepath.Join(tmp, "pack-dir")
	writeJSONFixture(t, filepath.Join(packDir, "config.json"), map[string]any{"max_position_embeddings": 16384})
	writeJSONFixture(t, filepath.Join(packDir, "tokenizer_config.json"), map[string]any{"chat_template": "ok"})
	cfgPath := writeJSONFixture(t, filepath.Join(packDir, "strata-model.json"), map[string]any{
		"exe":        strataExeReal,
		"cwd":        strataRootReal,
		"model_name": "Strata-Pack",
		"args":       []string{"--pack", packDir, "--max-context", "8192"},
	})

	// PrepareServePlan writes strata-serve-<sha12>.json and points --config to it.
	outDir := filepath.Join(tmp, "out-strata")
	plan, err := PrepareServePlan(context.Background(), ServePrepareOptions{
		ModelPath: cfgPath, InstallationPath: instFile, ContextSize: 4096,
		OutDir: outDir, System: "Darwin",
	})
	if err != nil {
		t.Fatalf("PrepareServePlan strata: %v", err)
	}
	if plan["family"] != "strata" || plan["model_kind"] != "strata_pack" {
		t.Fatalf("unexpected strata plan: %+v", plan)
	}
	argv := plan["argv"].([]string)
	cfgIdx := slices.Index(argv, "--config")
	if cfgIdx < 0 {
		t.Fatalf("missing --config in %v", argv)
	}
	derivedPath := argv[cfgIdx+1]
	raw, err := os.ReadFile(derivedPath)
	if err != nil {
		t.Fatalf("read derived config %s: %v", derivedPath, err)
	}
	derived, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("parse derived config: %v", err)
	}
	wantDigest, err := canonicaljson.Digest(derived, true)
	if err != nil {
		t.Fatalf("canonical digest: %v", err)
	}
	wantName := "strata-serve-" + wantDigest[:12] + ".json"
	if filepath.Base(derivedPath) != wantName {
		t.Fatalf("derived config filename = %s, want %s", filepath.Base(derivedPath), wantName)
	}

	// Exceeding declared context cap (8192) is rejected.
	_, err = PrepareServePlan(context.Background(), ServePrepareOptions{
		ModelPath: cfgPath, InstallationPath: instFile, ContextSize: 12000,
		OutDir: filepath.Join(tmp, "out-strata-ctx"), System: "Darwin",
	})
	assertPrepReason(t, err, "model_context_unsupported")

	// PolyStrata config rejected on Strata installation.
	polyCfg := writeJSONFixture(t, filepath.Join(tmp, "poly-only", "strata-poly.json"), map[string]any{
		"engine": "strata-poly", "exe": strataExeReal, "cwd": strataRootReal,
		"args": []string{"--pack", packDir, "--max-context", "4096"},
	})
	_, err = PrepareServePlan(context.Background(), ServePrepareOptions{
		ModelPath: polyCfg, InstallationPath: instFile, ContextSize: 4096,
		OutDir: filepath.Join(tmp, "out-strata-mismatch"), System: "Darwin",
	})
	assertPrepReason(t, err, "polystrata_model_unsupported")
}
