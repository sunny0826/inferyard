package core

import (
	"context"
	"encoding/json"
	"inferyard/internal/platforms"
	"inferyard/internal/preparation"
	"inferyard/internal/provisioning"
	"inferyard/studio/internal/inferyard"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func seedNoCLIAssets(t *testing.T, s *Service, models []inferyard.ScannedModel, engines []inferyard.ScannedEngine) {
	t.Helper()
	payload := inferyard.AssetScan{Definition: inferyard.AssetScanDefinition, Models: models, Engines: engines}
	raw, err := json.Marshal(payload)
	must(t, err)
	t.Cleanup(SetTestScanAssets(func(_ context.Context, _ platforms.ScanAssetsOptions) (*platforms.AssetScanExecution, error) {
		return mockAssetScanExecution(models, engines), nil
	}))
	s.mu.Lock()
	s.assets.Snapshot, s.assets.Parsed = raw, &payload
	s.mu.Unlock()
}

func TestW3bServeSupportedAndStandaloneWithoutCLI(t *testing.T) {
	t.Setenv("ENGINE_HELPER", "1")
	ws, err := canonical(t.TempDir())
	must(t, err)
	s := newNoCLIW3aService(t, ws)
	s.engineTimeout = 3 * time.Second
	if !s.ServeSupported(context.Background()) {
		t.Fatal("expected ServeSupported=true natively without CLI")
	}

	modelFile := filepath.Join(ws, "models", "tiny.gguf")
	mustWriteFile(t, modelFile, []byte("not-a-valid-gguf"), 0o600)
	engineBin := writeFakeEngineHelper(t, filepath.Join(ws, "engines", "llama-w3b"))
	receipt := filepath.Join(filepath.Dir(engineBin), "runtime-receipt.json")
	mustWriteFile(t, receipt, []byte(`{"engine_binary":"`+filepath.Base(engineBin)+`"}`), 0o600)
	ctxLen, sz := int64(32768), int64(16)
	seedNoCLIAssets(t, s,
		[]inferyard.ScannedModel{{Path: modelFile, Name: "tiny.gguf", Format: "gguf", SizeBytes: &sz, ContextLength: &ctxLen, Available: true}},
		[]inferyard.ScannedEngine{{Path: engineBin, Receipt: ptr(receipt), ModifiedNs: time.Now().UnixNano()}},
	)
	engName := s.Registry().Engines[0].Name

	// Real Go PrepareServePlan rejects invalid GGUF without CLI (no stub).
	if runtime.GOOS != "windows" {
		if _, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{
			Model: "tiny.gguf", Engine: engName, ContextSize: 4096,
		}); apiErr == nil || apiErr.Code != "invalid_or_unreadable_gguf" {
			t.Fatalf("expected real Go invalid_or_unreadable_gguf, got %+v", apiErr)
		}
	}

	// All serve prepare error codes + cancellation map cleanly.
	for _, code := range []string{
		"model_context_unsupported", "auxiliary_gguf_not_standalone", "directory_quant_incompatible",
		"invalid_or_unreadable_gguf", "invalid_or_unreadable_ninfer", "polystrata_model_unsupported",
	} {
		restore := SetTestPrepareServePlan(func(_ context.Context, _ preparation.ServePrepareOptions) (map[string]any, error) {
			return nil, provisioning.NewPrepError(code, 2, map[string]any{"requested_context_size": 65536, "max_context_size": 32768})
		})
		_, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{Model: "tiny.gguf", Engine: engName, ContextSize: 65536})
		restore()
		if apiErr == nil || apiErr.Code != code || !slices.Equal(apiErr.Limitations, []string{code}) {
			t.Fatalf("code=%s: got %+v", code, apiErr)
		}
	}
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if _, cErr := s.StartStandalone(cCtx, StandaloneStartRequest{Model: "tiny.gguf", Engine: engName, ContextSize: 4096}); cErr == nil || cErr.Code != "cancelled" {
		t.Fatalf("expected cancelled on pre-cancelled context, got %+v", cErr)
	}

	// Standalone prepare + launch + cached plan reuse completely without CLI.
	var prepCalls atomic.Int32
	t.Cleanup(SetTestPrepareServePlan(func(_ context.Context, opts preparation.ServePrepareOptions) (map[string]any, error) {
		prepCalls.Add(1)
		portStr := strconv.Itoa(*opts.Port)
		plan := inferyard.ServePlan{
			SchemaVersion: 3, Argv: []string{engineBin, "--host", "127.0.0.1", "--port", portStr},
			Environment: map[string]string{}, WorkingDirectory: filepath.Dir(engineBin),
			Endpoint: "http://127.0.0.1:" + portStr, ModelPath: opts.ModelPath, ModelKind: "gguf",
			ContextSize: int64(opts.ContextSize), Family: "llama-cpp", Adapter: "prism_llama_server_v1", Local: false,
		}
		raw, _ := json.Marshal(plan)
		planPath := filepath.Join(opts.OutDir, "serve-plan.json")
		mustWriteFile(t, planPath, raw, 0o600)
		return map[string]any{"plan_path": planPath}, nil
	}))
	st, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{Model: "tiny.gguf", Engine: engName, ContextSize: 4096})
	mustAPI(t, apiErr)
	st = waitManagedServiceState(t, s, st.ServiceID, "running")
	mustAPI(t, s.StopManagedServiceAndWait(context.Background(), st.ServiceID))
	st2, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{Model: "tiny.gguf", Engine: engName, ContextSize: 4096})
	mustAPI(t, apiErr)
	waitManagedServiceState(t, s, st2.ServiceID, "running")
	if prepCalls.Load() != 1 {
		t.Fatalf("expected cached serve-plan.json reuse (1 prepare call), got %d", prepCalls.Load())
	}
}

func TestW3bPrepareLocalCandidatesWithoutCLI(t *testing.T) {
	ws, err := canonical(t.TempDir())
	must(t, err)
	s := newNoCLIW3aService(t, ws)
	modelFile := filepath.Join(ws, "models", "qwen.gguf")
	mustWriteFile(t, modelFile, []byte("gguf"), 0o600)
	instPath := writeTestInstallation(t, filepath.Join(ws, "engines", "llama-local"), "llama-cpp", map[string]any{
		"executable": filepath.Join(ws, "engines", "llama-local", "llama-server"),
	})
	mustWriteFile(t, filepath.Join(ws, "engines", "llama-local", "llama-server"), []byte("#!/bin/sh\n"), 0o755)
	for _, b := range []string{"zh-core", "zh-svg-pelican"} {
		writeTestV3Bundle(t, filepath.Join(ws, "bundles", b+".json"), b)
	}
	sz := int64(16)
	seedNoCLIAssets(t, s,
		[]inferyard.ScannedModel{{Path: modelFile, Name: "qwen.gguf", Format: "gguf", SizeBytes: &sz, Available: true}},
		nil,
	)
	s.mu.Lock()
	s.settings.EngineInstallations = []string{instPath}
	s.mu.Unlock()
	engName := s.Registry().Engines[0].Name
	hash := strings.Repeat("a", 64)

	var seenOpts preparation.CreateCandidateOptions
	t.Cleanup(SetTestCreateLocalCandidates(func(_ context.Context, opts preparation.CreateCandidateOptions) (map[string]any, error) {
		seenOpts = opts
		items := make([]any, 0, len(opts.Outs))
		for i, outDir := range opts.Outs {
			candFile := filepath.Join(outDir, "candidate.toml")
			mustWriteFile(t, candFile, []byte("schema_version = 3\n"), 0o600)
			items = append(items, map[string]any{
				"bundle": opts.Bundles[i], "bundle_id": filepath.Base(opts.Bundles[i]), "out": outDir, "candidate": candFile,
				"description": map[string]any{
					"schema_version": 3, "definition": "local-engine-description.v2", "family": "llama-cpp",
					"launch": map[string]any{"kind": "direct_process", "argv": []string{filepath.Join(ws, "engines", "llama-local", "llama-server")}, "working_directory": filepath.Dir(instPath), "environment": map[string]string{}, "ownership": "operator"},
					"assets": map[string]any{
						"installation": map[string]any{"path": instPath, "sha256": hash, "declaration_sha256": hash},
						"model":        map[string]any{"path": modelFile, "kind": "gguf"},
						"template":     map[string]any{"path": filepath.Join(outDir, "chat-template.jinja"), "sha256": hash},
					},
					"generation": map[string]any{"max_tokens": 512, "temperature": 0}, "conditions": map[string]any{"context_size": 8192},
					"safety": map[string]any{"interval_seconds": 1, "check_environment": false},
					"endpoint": map[string]any{"url": "http://127.0.0.1:48860", "server_pid": 1, "process_start_ticks": 1},
					"bound": false, "effective_parameters": nil, "effective_template": nil,
					"effective_unknown_reason": "requires_live_engine_observation", "model_requests_sent": 0,
				},
			})
		}
		return map[string]any{"family": "llama-cpp", "declaration_sha256": hash, "candidates": items}, nil
	}))

	cands, apiErr := s.PrepareLocalCandidates(context.Background(), LocalCandidateRequest{
		ModelName: "qwen.gguf", EngineName: engName, Bundles: []string{"zh-core", "zh-svg-pelican"},
		ServicePID: 4242, Endpoint: "http://127.0.0.1:48860", ReasoningMode: "off",
	})
	mustAPI(t, apiErr)
	if len(cands) != 2 || seenOpts.Installation != instPath || seenOpts.Port == nil || *seenOpts.Port != 48860 ||
		seenOpts.ServicePID == nil || *seenOpts.ServicePID != 4242 || seenOpts.ReasoningMode != "off" {
		t.Fatalf("unexpected prepared candidates=%+v opts=%+v", cands, seenOpts)
	}
	s.checkMu.Lock()
	cachedCheck, hasCheck := s.checks[instPath]
	s.checkMu.Unlock()
	if !hasCheck || cachedCheck.result.VerificationScope != "installation_runtime_closure_only" {
		t.Fatalf("expected installation check cached, got ok=%v entry=%+v", hasCheck, cachedCheck)
	}

	// local_engine_* rejection + concurrent installation modification + cancel.
	restoreRej := SetTestCreateLocalCandidates(func(_ context.Context, _ preparation.CreateCandidateOptions) (map[string]any, error) {
		return nil, provisioning.NewPrepError("local_engine_runtime_invalid", 2, nil)
	})
	if _, rejErr := s.PrepareLocalCandidates(context.Background(), LocalCandidateRequest{
		ModelName: "qwen.gguf", EngineName: engName, Bundles: []string{"zh-core"},
	}); rejErr == nil || rejErr.Code != "local_engine_installation_rejected" || !slices.Equal(rejErr.Limitations, []string{"local_engine_runtime_invalid"}) {
		t.Fatalf("expected local_engine_installation_rejected, got %+v", rejErr)
	}
	restoreRej()

	restoreMut := SetTestCreateLocalCandidates(func(_ context.Context, _ preparation.CreateCandidateOptions) (map[string]any, error) {
		mustWriteFile(t, instPath, []byte(`{"mutated":true}`), 0o600)
		return map[string]any{}, nil
	})
	if _, mutErr := s.PrepareLocalCandidates(context.Background(), LocalCandidateRequest{
		ModelName: "qwen.gguf", EngineName: engName, Bundles: []string{"zh-core"},
	}); mutErr == nil || mutErr.Code != "local_engine_installation_changed" {
		t.Fatalf("expected local_engine_installation_changed, got %+v", mutErr)
	}
	restoreMut()

	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if _, cErr := s.PrepareLocalCandidates(cCtx, LocalCandidateRequest{
		ModelName: "qwen.gguf", EngineName: engName, Bundles: []string{"zh-core"},
	}); cErr == nil || cErr.Code != "cancelled" {
		t.Fatalf("expected cancelled, got %+v", cErr)
	}
}
