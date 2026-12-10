package runtime

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/platforms"
	"inferyard/internal/scoring"
)

func buildTestNInferContainer(t *testing.T, dir string, artifactID []byte, components map[string]any) (modelPath, ledgerPath, modelSHA string, modelBytes int64) {
	t.Helper()
	payload := bytes.Repeat([]byte("N"), 4096)
	dirDoc := map[string]any{
		"components": components,
		"objects":    []any{map[string]any{"id": "weights-0", "offset": int64(0), "bytes": int64(len(payload))}},
		"bindings":   map[string]any{"text": "weights-0"},
		"uses":       []any{"weights-0"},
		"files":      []any{map[string]any{"path": nil, "payload_bytes": int64(len(payload))}},
	}
	dirRaw, err := canonicaljson.MarshalCompact(dirDoc)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	buf.WriteString("NINFER\x00\x03")
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(dirRaw)))
	buf.Write(artifactID)
	buf.Write(dirRaw)
	padded := ((32 + len(dirRaw) + 4095) / 4096) * 4096
	if pad := padded - buf.Len(); pad > 0 {
		buf.Write(make([]byte, pad))
	}
	buf.Write(payload)
	modelPath = filepath.Join(dir, "model.ninfer")
	if err := os.WriteFile(modelPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	modelSHA = hex.EncodeToString(sum[:])
	modelBytes = int64(buf.Len())

	compRaw, err := canonicaljson.MarshalCompact(components)
	if err != nil {
		t.Fatal(err)
	}
	ledgerDoc := map[string]any{
		"artifact_id":       hex.EncodeToString(artifactID),
		"model_sha256":      modelSHA,
		"components_sha256": evidence.SHA256Bytes(compRaw),
	}
	ledgerRaw, err := canonicaljson.MarshalCompact(ledgerDoc)
	if err != nil {
		t.Fatal(err)
	}
	ledgerPath = filepath.Join(dir, "component-ledger.json")
	if err := os.WriteFile(ledgerPath, ledgerRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	return modelPath, ledgerPath, modelSHA, modelBytes
}

func TestReviewLabPreflightNInferComponentLedgerAndPositionalArg(t *testing.T) {
	dir := t.TempDir()
	artID := bytes.Repeat([]byte{0xab}, 16)
	components := map[string]any{"text": map[string]any{"config": map[string]any{"max_context": int64(4096)}}}
	modelPath, ledgerPath, modelSHA, modelBytes := buildTestNInferContainer(t, dir, artID, components)
	enginePath := filepath.Join(dir, "ninfer-serve.exe")
	tmplPath := filepath.Join(dir, "chat.jinja")
	libPath := filepath.Join(dir, "cudart64.dll")
	writeFile := func(p string, data []byte) (string, int64) {
		if err := os.WriteFile(p, data, 0o755); err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(data)
		return hex.EncodeToString(h[:]), int64(len(data))
	}
	engSHA, engBytes := writeFile(enginePath, []byte("ninfer-bin"))
	tmplSHA, tmplBytes := writeFile(tmplPath, []byte("{{ messages }}"))
	libSHA, libBytes := writeFile(libPath, []byte("cuda-dll"))
	ledgerData, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	ledgerSHA := evidence.SHA256Bytes(ledgerData)

	libManifestPath := filepath.Join(dir, "engine-sha256.json")
	libManifestRaw, _ := canonicaljson.MarshalCompact(map[string]any{"cudart64.dll": libSHA})
	if err := os.WriteFile(libManifestPath, libManifestRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	makeCfg := func(startupArgs []string) map[string]any {
		argsAny := make([]any, len(startupArgs))
		for i, a := range startupArgs {
			argsAny[i] = a
		}
		return map[string]any{
			"schema_version": int64(3),
			"endpoint": map[string]any{
				"url": "http://127.0.0.1:48991", "server_pid": int64(7100), "process_start_ticks": int64(990001),
			},
			"engine": map[string]any{
				"adapter":                  "ninfer",
				"backend":                  "cpu",
				"binary_path":              enginePath,
				"binary_sha256":            engSHA,
				"working_directory":        dir,
				"runtime_library_manifest": libManifestPath,
				"startup_args":             argsAny,
				"asset_manifest": []any{
					map[string]any{"role": "model", "path": modelPath, "sha256": modelSHA, "bytes": modelBytes},
					map[string]any{"role": "engine", "path": enginePath, "sha256": engSHA, "bytes": engBytes},
					map[string]any{"role": "template", "path": tmplPath, "sha256": tmplSHA, "bytes": tmplBytes},
					map[string]any{"role": "component_ledger", "path": ledgerPath, "sha256": ledgerSHA, "bytes": int64(len(ledgerData))},
					map[string]any{"role": "library", "path": libPath, "sha256": libSHA, "bytes": libBytes},
				},
			},
			"model": map[string]any{
				"kind": "ninfer", "local_path": modelPath, "sha256": modelSHA, "bytes": modelBytes,
				"component_ledger_path": ledgerPath, "template_path": tmplPath, "template_sha256": tmplSHA,
			},
			"conditions": map[string]any{"context_size": int64(4096), "allow_unknown_environment": true, "ac_online": true},
			"output":     map[string]any{"root": filepath.Join(dir, "out"), "min_disk_bytes": int64(1024), "min_available_memory_bytes": int64(1024)},
		}
	}
	makeOpts := func(args []string) PreflightOptions {
		return PreflightOptions{
			PlatformSystem: "Windows",
			ProcessStartTicks: func(pid int) (int64, error) {
				return 990001, nil
			},
			InspectLiveProcess: func(pid int) (platforms.LiveProcessSnapshot, error) {
				return platforms.LiveProcessSnapshot{
					PID: pid, StartTicks: 990001, Executable: enginePath,
					Argv: append([]string{enginePath}, args...), CWD: dir, SameUser: true,
				}, nil
			},
			VerifyListener: func(host string, port, rootPID int, _ bool) (int, string, error) {
				return rootPID, fmt.Sprintf("tcp://%s:%d/pid:%d", host, port, rootPID), nil
			},
			EnvironmentFn: func(context.Context, map[string]any) (map[string]any, error) {
				return map[string]any{"platform": "Windows", "ac_online": true, "mem_available_bytes": int64(4 * 1024 * 1024)}, nil
			},
			DiskFreeFn: func(string) (int64, error) { return 4 * 1024 * 1024, nil },
		}
	}

	// 1. Positional NInfer model path succeeds.
	posArgs := []string{modelPath, "--host", "127.0.0.1", "--port", "48991"}
	res, err := StaticPreflight(context.Background(), makeCfg(posArgs), makeOpts(posArgs))
	if err != nil {
		t.Fatalf("NInfer positional StaticPreflight failed: %v", err)
	}
	if res.Process["model_binding"] != "verified_startup_native_file_identity" {
		t.Fatalf("unexpected lab process model_binding: %+v", res.Process)
	}

	// 2. Flag --model NInfer path also succeeds.
	flagArgs := []string{"--model", modelPath, "--host", "127.0.0.1", "--port", "48991"}
	if _, err := StaticPreflight(context.Background(), makeCfg(flagArgs), makeOpts(flagArgs)); err != nil {
		t.Fatalf("NInfer --model StaticPreflight failed: %v", err)
	}

	// 3. Dual positional + --model rejected as service_model_mapping_unverified.
	dualArgs := []string{modelPath, "--model", modelPath, "--port", "48991"}
	_, err = StaticPreflight(context.Background(), makeCfg(dualArgs), makeOpts(dualArgs))
	assertPreflightCode(t, err, "service_model_mapping_unverified")

	// 4. Mismatched component_ledger (even with matching asset_manifest hash) -> lab_component_ledger_mismatch.
	badLedger := []byte(`{"artifact_id":"00000000000000000000000000000000","model_sha256":"` + modelSHA + `","components_sha256":"` + strings.Repeat("0", 64) + `"}`)
	badLedgerPath := filepath.Join(dir, "bad-ledger.json")
	badLedgerSHA, badLedgerBytes := writeFile(badLedgerPath, badLedger)
	badCfg := makeCfg(posArgs)
	badCfg["model"].(map[string]any)["component_ledger_path"] = badLedgerPath
	badCfg["engine"].(map[string]any)["asset_manifest"].([]any)[3] = map[string]any{
		"role": "component_ledger", "path": badLedgerPath, "sha256": badLedgerSHA, "bytes": badLedgerBytes,
	}
	_, err = StaticPreflight(context.Background(), badCfg, makeOpts(posArgs))
	assertPreflightCode(t, err, "lab_component_ledger_mismatch")

	// 5. Library manifest mismatch -> lab_library_manifest_mismatch.
	badLibManifest := filepath.Join(dir, "bad-libs.json")
	_ = os.WriteFile(badLibManifest, []byte(`{"other.dll":"`+libSHA+`"}`), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "other.dll"), []byte("other"), 0o600)
	libCfg := makeCfg(posArgs)
	libCfg["engine"].(map[string]any)["runtime_library_manifest"] = badLibManifest
	_, err = StaticPreflight(context.Background(), libCfg, makeOpts(posArgs))
	assertPreflightCode(t, err, "lab_library_manifest_mismatch")

	// 6. Working directory mismatch -> lab_windows_hash_mismatch.
	wrongCWDCfg := makeCfg(posArgs)
	wrongCWDCfg["engine"].(map[string]any)["working_directory"] = filepath.Join(dir, "other-cwd")
	_, err = StaticPreflight(context.Background(), wrongCWDCfg, makeOpts(posArgs))
	assertPreflightCode(t, err, "lab_windows_hash_mismatch")
}

func TestReviewBatchToolSourceSHA256AcrossHandoffAndResume(t *testing.T) {
	env := setupPrismTestEnv(t, 0)
	planDir := writeTestBatchPlanFromEnv(t, env, 2, true)
	batchOut := filepath.Join(t.TempDir(), "batch-source-id")
	lockPath := filepath.Join(env.lockDir, hostlock.LockFileName)
	statePath := filepath.Join(env.lockDir, hostlock.StateFileName)

	srcA := strings.Repeat("a", 64)
	srcB := strings.Repeat("b", 64)
	srcC := strings.Repeat("c", 64)

	// Step 1 (creator A): seals 2 trials of wl-a, stops awaiting_handoff.
	step1 := ExecuteBatchRun(context.Background(), BatchRunOptions{
		PlanDir: planDir, OutputRoot: batchOut, LockPath: lockPath, StatePath: statePath,
		SourceIdentity: srcA, PreflightFn: env.mockPreflight(),
		SamplerFactory: mockMemorySampler, EnvironmentFn: mockEnvSnapshot,
		ProcessStartTicksFn: func(pid int) (int64, error) {
			if pid == env.pid {
				return env.ticks, nil
			}
			return 0, os.ErrNotExist
		},
	})
	if step1.ExitCode != 3 || step1.Status != "awaiting_handoff" {
		t.Fatalf("step1 expected awaiting_handoff, got %+v", step1)
	}

	// Step 2 (handoff B): starts wl-b on new server, interrupted mid-trial -> seals 3rd run.
	srvB := newFakePrismServer(t, env.modelPath)
	srvB.answers = env.server.answers
	pidB, ticksB := env.pid+3100, env.ticks+310
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	var once sync.Once
	srvB.onChat = func(w http.ResponseWriter, r *http.Request, _ map[string]any) bool {
		if srvB.chatCount == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"cut\"},\"finish_reason\":null}]}\n\n"))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			once.Do(cancelB)
			<-r.Context().Done()
			return true
		}
		return false
	}
	step2 := ExecuteBatchRun(ctxB, BatchRunOptions{
		PlanDir: planDir, OutputRoot: batchOut, Workload: "wl-b", EndpointURL: srvB.srv.URL,
		ServerPID: &pidB, HandoffNote: "handoff B", LockPath: lockPath, StatePath: statePath,
		SourceIdentity: srcB, PreflightFn: env.mockPreflight(),
		SamplerFactory: mockMemorySampler, EnvironmentFn: mockEnvSnapshot,
		ProcessStartTicksFn: func(pid int) (int64, error) {
			if pid == pidB {
				return ticksB, nil
			}
			return 0, os.ErrNotExist
		},
	})
	if step2.ExitCode != 130 {
		t.Fatalf("step2 expected exit 130, got %+v", step2)
	}
	runs2, _ := step2.Details["runs"].([]string)
	if len(runs2) != 3 {
		t.Fatalf("expected 3 runs after step2, got %v", runs2)
	}

	// Step 3 (resume C): resumes interrupted 3rd run -> seals 4th run.
	srvB.onChat = nil
	step3 := ExecuteBatchRun(context.Background(), BatchRunOptions{
		ResumeFrom: runs2[2], EndpointURL: srvB.srv.URL, ServerPID: &pidB,
		HandoffNote: "resume C", LockPath: lockPath, StatePath: statePath, SourceIdentity: srcC,
		PreflightFn: env.mockPreflight(), SamplerFactory: mockMemorySampler, EnvironmentFn: mockEnvSnapshot,
		ProcessStartTicksFn: func(pid int) (int64, error) {
			if pid == pidB {
				return ticksB, nil
			}
			return 0, os.ErrNotExist
		},
	})
	if step3.ExitCode != 0 {
		t.Fatalf("step3 resume failed: %+v", step3)
	}
	runs3, _ := step3.Details["runs"].([]string)
	if len(runs3) != 4 {
		t.Fatalf("expected 4 runs after resume, got %v", runs3)
	}

	// Verify batch.json preserves creator A, while the 4 sealed runs record A, A, B, C.
	batchRaw, err := os.ReadFile(filepath.Join(batchOut, "batch.json"))
	if err != nil {
		t.Fatal(err)
	}
	var batchDoc map[string]any
	if err := json.Unmarshal(batchRaw, &batchDoc); err != nil {
		t.Fatal(err)
	}
	if batchDoc["tool_source_sha256"] != srcA {
		t.Fatalf("batch.json creator tool_source_sha256 = %v, want %s", batchDoc["tool_source_sha256"], srcA)
	}
	wantSources := []string{srcA, srcA, srcB, srcC}
	for i, runDir := range runs3 {
		ev, err := evidence.LoadTrialEvidence(runDir, evidence.LoadOptions{AllowUnsealed: false})
		if err != nil {
			t.Fatalf("LoadTrialEvidence[%d]: %v", i, err)
		}
		runMeta, err := ev.Run()
		if err != nil {
			t.Fatalf("ev.Run[%d]: %v", i, err)
		}
		got := asString(runMeta["tool_source_sha256"])
		if got != wantSources[i] {
			t.Fatalf("run[%d] (%s) tool_source_sha256 = %q, want %q", i, filepath.Base(runDir), got, wantSources[i])
		}
	}
}

func TestReviewResidualAndScoringPeriodicSamplesPreserveRequestID(t *testing.T) {
	env := setupPrismTestEnv(t, 0)
	lockPath := filepath.Join(env.lockDir, hostlock.LockFileName)
	statePath := filepath.Join(env.lockDir, hostlock.StateFileName)

	// Delay /slots after each chat completion so multiple 50ms residual memory ticks fire.
	var delaySlots atomic.Bool
	env.server.onChat = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		delaySlots.Store(true)
		return false
	}
	env.server.onSlots = func() {
		if delaySlots.CompareAndSwap(true, false) {
			time.Sleep(220 * time.Millisecond)
		}
	}

	res := ExecuteSingleRun(context.Background(), SingleRunOptions{
		ConfigPath:     env.configPath,
		LockPath:       lockPath,
		StatePath:      statePath,
		PreflightFn:    env.mockPreflight(),
		SamplerFactory: mockMemorySampler,
		EnvironmentFn:  mockEnvSnapshot,
		ScorerFn: func(caseDoc map[string]any, answer string, policy map[string]any) (map[string]any, error) {
			time.Sleep(130 * time.Millisecond)
			raw, err := canonicaljson.MarshalCompact(caseDoc)
			if err != nil {
				return nil, err
			}
			return scoring.ScoreCaseBytes(raw, answer, policy, "", "stop")
		},
	})
	if res.ExitCode != 0 || res.EvidenceDir == nil {
		t.Fatalf("ExecuteSingleRun failed: %+v", res)
	}

	f, err := os.Open(filepath.Join(*res.EvidenceDir, "memory.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var residualRSS, residualWithReqID, scoringRSS, scoringWithReqID, baselineWithReqID int
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var row map[string]any
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		metric, phase := asString(row["metric_name"]), asString(row["phase"])
		reqVal := row["request_id"]
		if metric == "service_rss" && phase == "residual" {
			residualRSS++
			if s, ok := reqVal.(string); ok && s != "" {
				residualWithReqID++
			}
		}
		if metric == "service_rss" && phase == "scoring" {
			scoringRSS++
			if s, ok := reqVal.(string); ok && s != "" {
				scoringWithReqID++
			}
		}
		if metric == "service_rss" && phase == "baseline" && reqVal != nil && asString(reqVal) != "" {
			baselineWithReqID++
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if residualRSS < 2 {
		t.Fatalf("expected >= 2 residual service_rss periodic samples, got %d", residualRSS)
	}
	if residualWithReqID != residualRSS {
		t.Fatalf("residual service_rss request_id attribution = %d/%d, want 100%%", residualWithReqID, residualRSS)
	}
	if scoringRSS < 2 {
		t.Fatalf("expected >= 2 scoring service_rss periodic samples, got %d", scoringRSS)
	}
	if scoringWithReqID != scoringRSS {
		t.Fatalf("scoring service_rss request_id attribution = %d/%d, want 100%%", scoringWithReqID, scoringRSS)
	}
	if baselineWithReqID != 0 {
		t.Fatalf("expected 0 baseline service_rss rows with non-nil request_id, got %d", baselineWithReqID)
	}
}
