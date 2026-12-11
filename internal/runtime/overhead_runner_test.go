package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/platforms"
	"inferyard/internal/reporting"
)

func setupOverheadMultiChunkServer(env *prismTestEnv, armDelay func() time.Duration) {
	env.server.onChat = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		if armDelay != nil {
			if d := armDelay(); d > 0 {
				select {
				case <-time.After(d):
				case <-r.Context().Done():
					return true
				}
			}
		}
		prompt := ""
		if msgs, ok := body["messages"].([]any); ok && len(msgs) > 0 {
			if m, ok := msgs[0].(map[string]any); ok {
				prompt = asString(m["content"])
			}
		}
		answer := env.server.answers[prompt]
		if answer == "" {
			answer = "2米"
		}
		stream, _ := body["stream"].(bool)
		timings := map[string]any{
			"cache_n": 0, "prompt_n": int64(10), "prompt_ms": 10.0,
			"predicted_n": int64(22), "predicted_ms": 22.0,
		}
		if !stream {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"index": 0, "message": map[string]any{"role": "assistant", "content": answer}, "finish_reason": "stop",
				}},
				"usage":   map[string]any{"prompt_tokens": int64(10), "completion_tokens": int64(22)},
				"timings": timings,
			})
			return true
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		parts := make([]string, 22)
		parts[0] = answer
		for i := 1; i < len(parts); i++ {
			parts[i] = ""
		}
		// Emit 22 non-empty chunks whose concatenation stays deterministic and scorable ("2米\n\n...").
		chunks := make([]string, 22)
		chunks[0] = answer
		for i := 1; i < len(chunks); i++ {
			chunks[i] = " "
		}
		for _, piece := range chunks {
			frame := map[string]any{
				"choices": []any{map[string]any{
					"index": 0, "delta": map[string]any{"content": piece}, "finish_reason": nil,
				}},
			}
			b, _ := json.Marshal(frame)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			if fl != nil {
				fl.Flush()
			}
			time.Sleep(150 * time.Microsecond)
		}
		fin := map[string]any{
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
			"timings": timings,
		}
		fb, _ := json.Marshal(fin)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", fb)
		usage := map[string]any{
			"choices": []any{}, "usage": map[string]any{"prompt_tokens": int64(10), "completion_tokens": int64(22)},
		}
		ub, _ := json.Marshal(usage)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", ub)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		if fl != nil {
			fl.Flush()
		}
		return true
	}
}

func firstTrialIDFromPlan(t *testing.T, planDir string) string {
	t.Helper()
	raw, err := evidence.ReadJSONObject(filepath.Join(planDir, "plan.json"))
	if err != nil {
		t.Fatalf("read plan.json: %v", err)
	}
	trials := asMapSlice(raw["trials"])
	if len(trials) == 0 {
		t.Fatalf("no trials in plan")
	}
	return asString(trials[0]["trial_id"])
}

func TestOverheadABBAv1v2v3AndParity(t *testing.T) {
	env := setupPrismTestEnv(t, 0)
	setupOverheadMultiChunkServer(env, func() time.Duration { return 25 * time.Millisecond })
	planDir := writeTestBatchPlanFromEnv(t, env, 1, false)
	trialID := firstTrialIDFromPlan(t, planDir)
	lockPath := filepath.Join(env.lockDir, hostlock.LockFileName)
	statePath := filepath.Join(env.lockDir, hostlock.StateFileName)

	feTol := 0.9
	erTol := 0.9
	bgTol := 250.0
	modes := []struct {
		name      string
		common    bool
		boundary  bool
		wantKind  string
		wantExtra bool
	}{
		{"v1_default", false, false, "collector_overhead_abba.v1", false},
		{"v2_common_observer", true, false, "collector_overhead_abba.v2", false},
		{"v3_boundary_extras", false, true, "collector_overhead_abba.v3", true},
	}

	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			outRoot := filepath.Join(t.TempDir(), "overhead-"+tc.name)
			opts := OverheadOptions{
				PlanPath:         planDir,
				TrialID:          trialID,
				ToleranceRatio:   0.9,
				MaxWallSeconds:   60.0,
				OutputRoot:       outRoot,
				CommonObserver:   tc.common,
				BoundaryObserver: tc.boundary,
				LockPath:         lockPath,
				StatePath:        statePath,
				PreflightFn:      env.mockPreflight(),
				EnvironmentFn:    mockEnvSnapshot,
				DisableGPU:       true,
				DisableSensors:   true,
			}
			if tc.wantExtra {
				opts.FirstEventToleranceRatio = &feTol
				opts.EngineRateToleranceRatio = &erTol
				opts.BlockGapToleranceMS = &bgTol
			}
			res := ExecuteOverhead(context.Background(), opts)
			if res.ExitCode != 0 || res.Status != "passed" || res.Completeness != "complete" || res.EvidenceDir == nil {
				t.Fatalf("ExecuteOverhead(%s) failed: %+v", tc.name, res)
			}
			for _, name := range []string{"protocol.json", "trials.json", "result.json"} {
				if _, err := os.Stat(filepath.Join(*res.EvidenceDir, name)); err != nil {
					t.Fatalf("missing %s: %v", name, err)
				}
			}
			protoDoc, err := evidence.ReadJSONObject(filepath.Join(*res.EvidenceDir, "protocol.json"))
			if err != nil {
				t.Fatalf("read protocol.json: %v", err)
			}
			if asString(protoDoc["kind"]) != tc.wantKind {
				t.Fatalf("protocol kind = %v, want %s", protoDoc["kind"], tc.wantKind)
			}
			if err := reporting.ValidateOverheadProtocol(protoDoc); err != nil {
				t.Fatalf("ValidateOverheadProtocol: %v", err)
			}
			rawTrials, err := evidence.ReadJSON(filepath.Join(*res.EvidenceDir, "trials.json"))
			if err != nil {
				t.Fatalf("read trials.json: %v", err)
			}
			trialRows := asMapSlice(rawTrials)
			if len(trialRows) != 4 {
				t.Fatalf("expected 4 trials, got %d", len(trialRows))
			}
			for i, wantMode := range reporting.OverheadOrder {
				if asString(trialRows[i]["mode"]) != wantMode || !asBool(trialRows[i]["completed"]) {
					t.Fatalf("arm %d unexpected: %#v", i, trialRows[i])
				}
				rel := asString(trialRows[i]["path"])
				if !strings.HasPrefix(rel, fmt.Sprintf("%02d-%s/", i+1, wantMode)) {
					t.Fatalf("arm %d path = %q", i, rel)
				}
			}

			// Verify independently with Go reporting.ReadOverhead.
			replayed, err := reporting.ReadOverhead(context.Background(), *res.EvidenceDir, reporting.ReadOverheadOptions{})
			if err != nil {
				t.Fatalf("reporting.ReadOverhead(%s): %v", tc.name, err)
			}
			if asString(replayed["status"]) != "evaluated" || !asBool(replayed["passed"]) {
				t.Fatalf("ReadOverhead(%s) not passed: %#v", tc.name, replayed)
			}
			if gotCode := reporting.OverheadCheckExitCode(replayed); gotCode != 0 {
				t.Fatalf("OverheadCheckExitCode = %d, want 0", gotCode)
			}
			if tc.wantExtra {
				for _, k := range []string{"first_event_assessments", "engine_rate_assessments", "block_gap_assessments"} {
					if asMap(replayed[k]) == nil {
						t.Fatalf("missing %s in replayed v3 result", k)
					}
				}
			}

			// Verify Go/Python parity via `inferyard verify --path <outDir>`.
			py := runPythonVerifyCLI(t, *res.EvidenceDir)
			if asString(py["status"]) != "passed" || asString(py["completeness"]) != "complete" {
				t.Fatalf("python verify(%s) failed: %#v", tc.name, py)
			}
			pyDetails := compactCopyMap(asMap(py["details"]))
			delete(pyDetails, "artifact_type")
			if !evidence.ValuesEqual(replayed, pyDetails) {
				t.Fatalf("Go/Python ReadOverhead parity mismatch (%s):\nGO: %#v\nPY: %#v", tc.name, replayed, pyDetails)
			}
		})
	}
}

func TestOverheadFailsToleranceReturnsExit3(t *testing.T) {
	env := setupPrismTestEnv(t, 0)
	var mu sync.Mutex
	currentMode := "off"
	env.server.onChat = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		mu.Lock()
		m := currentMode
		mu.Unlock()
		if m == "on" {
			time.Sleep(25 * time.Millisecond)
		} else {
			time.Sleep(2 * time.Millisecond)
		}
		return false
	}
	planDir := writeTestBatchPlanFromEnv(t, env, 1, false)
	trialID := firstTrialIDFromPlan(t, planDir)
	lockPath := filepath.Join(env.lockDir, hostlock.LockFileName)
	statePath := filepath.Join(env.lockDir, hostlock.StateFileName)

	makeSampler := func(mode string) SamplerFactoryFunc {
		return func(sink platforms.TrialSamplerSink, cfg map[string]any, startEnv map[string]any, _ bool) platforms.LiveSampler {
			mu.Lock()
			currentMode = mode
			mu.Unlock()
			so := platforms.LiveSamplerOptions{
				Sink: sink, Config: cfg, StartEnvironment: startEnv,
				DisableGPU: true, DisableSensors: true,
				EnvironmentFn: func(ctx context.Context, _ map[string]any) (map[string]any, error) {
					return mockEnvSnapshot(ctx)
				},
			}
			if mode == "on" {
				return platforms.NewResourceSampler(so)
			}
			return platforms.NewResourceOffSampler(so)
		}
	}

	outRoot := filepath.Join(t.TempDir(), "overhead-fail")
	res := ExecuteOverhead(context.Background(), OverheadOptions{
		PlanPath:          planDir,
		TrialID:           trialID,
		ToleranceRatio:    0.05,
		MaxWallSeconds:    60.0,
		OutputRoot:        outRoot,
		LockPath:          lockPath,
		StatePath:         statePath,
		PreflightFn:       env.mockPreflight(),
		EnvironmentFn:     mockEnvSnapshot,
		OnSamplerFactory:  makeSampler("on"),
		OffSamplerFactory: makeSampler("off"),
	})
	if res.ExitCode != 3 || res.Status != "not_passed" || res.Completeness != "complete" {
		t.Fatalf("expected exit 3 not_passed complete, got %+v", res)
	}
	reasons := toStringSlice(res.Details["reasons"])
	if len(reasons) != 1 || reasons[0] != "collector_perturbation_exceeds_frozen_tolerance" {
		t.Fatalf("unexpected reasons: %v", reasons)
	}
	replayed, err := reporting.ReadOverhead(context.Background(), *res.EvidenceDir, reporting.ReadOverheadOptions{})
	if err != nil {
		t.Fatalf("ReadOverhead on failed tolerance: %v", err)
	}
	if reporting.OverheadCheckExitCode(replayed) != 3 {
		t.Fatalf("expected ReadOverhead exit 3, got %d", reporting.OverheadCheckExitCode(replayed))
	}
	rawResult, err := evidence.ReadJSONObject(filepath.Join(*res.EvidenceDir, "result.json"))
	if err != nil {
		t.Fatalf("read result.json: %v", err)
	}
	if _, err := canonicaljson.MarshalCompact(rawResult); err != nil {
		t.Fatalf("marshal result.json: %v", err)
	}
}
