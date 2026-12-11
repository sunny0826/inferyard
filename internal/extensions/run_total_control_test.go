package extensions

import (
	"context"
	"path/filepath"
	goruntime "runtime"
	"testing"
	"time"

	"inferyard/internal/adapters"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/reporting"
)

func TestRunExtensionTotalObserverControlV1AndV2Live(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("live extension runner not supported on Windows")
	}
	const secretEnv = "INFERYARD_EXT_TEST_SECRET_TC"
	const secretVal = "ext-tc-secret-789"
	t.Setenv(secretEnv, secretVal)

	pol := liveTestGuardPolicy()

	t.Run("total_observer_control.v1", func(t *testing.T) {
		fx := writeTestConfigAndBundle(t, "http://127.0.0.1:1", 1, secretEnv)
		bCases, _ := strictMapSlice(fx.Bundle["cases"])
		c0 := bCases[0]
		answers := map[string]string{asString(c0["prompt"]): asString(c0["reference_answer"])}
		srv := newFakePrismServer(t, 1, fx.ModelPath, fx.Template, asMap(fx.Config["generation"]), answers, nil, true, 5*time.Millisecond, secretVal)
		fx = writeTestConfigAndBundle(t, srv.URL(), 1, secretEnv)
		srv.modelPath = fx.ModelPath

		spec := map[string]any{
			"schema_version":   int64(evidence.SchemaVersion),
			"definition":       "total_observer_control.v1",
			"case_ids":         []string{asString(c0["case_id"])},
			"tolerance_ratio":  0.99,
			"max_wall_seconds": 60.0,
			"max_guard_gap_ns": int64(5_000_000_000),
		}
		specPath := filepath.Join(t.TempDir(), "spec.json")
		raw, _ := canonicaljson.MarshalCompact(spec)
		mustWriteFile(t, specPath, raw)

		planDir := filepath.Join(t.TempDir(), "plan")
		fRes := FreezeExtension(context.Background(), FreezeOptions{
			SpecPath: specPath, ConfigPath: fx.ConfigPath, OutDir: planDir, GuardPolicy: pol,
		})
		if fRes.ExitCode != 0 {
			t.Fatalf("FreezeExtension(v1) failed: %+v", fRes)
		}

		opts := makeLiveRunOptions(t, fx.Config, pol, "mock_ok")
		opts.PlanPath = filepath.Join(planDir, "plan.json")
		opts.ConfigPath = fx.ConfigPath
		opts.OutDir = filepath.Join(t.TempDir(), "out")
		res := RunExtension(context.Background(), opts)
		if res.ExitCode != 0 || res.Status != "executed" || res.EvidenceDir == nil {
			t.Fatalf("RunExtension(v1) failed: %+v", res)
		}
		assertNoSecretInDir(t, *res.EvidenceDir, secretVal)
		verified, err := reporting.VerifyExtensionPacket(context.Background(), *res.EvidenceDir, nil)
		if err != nil {
			t.Fatalf("VerifyExtensionPacket(v1) failed: %v", err)
		}
		if verified["valid_control"] != true {
			t.Fatalf("expected valid_control=true for v1, got %+v", verified)
		}
		if pyCode, pyPayload := runPyExtCLI(t, "verify", "--path", *res.EvidenceDir); pyCode != 0 {
			t.Fatalf("Python verify rejected Go v1 packet: code=%d payload=%+v", pyCode, pyPayload)
		}
	})

	t.Run("total_observer_control.v2", func(t *testing.T) {
		fx := writeTestConfigAndBundle(t, "http://127.0.0.1:1", 1, secretEnv)
		bCases, _ := strictMapSlice(fx.Bundle["cases"])
		c0 := bCases[0]
		caseIDs := []string{asString(c0["case_id"])}
		answers := map[string]string{asString(c0["prompt"]): asString(c0["reference_answer"])}
		srv := newFakePrismServer(t, 1, fx.ModelPath, fx.Template, asMap(fx.Config["generation"]), answers, nil, false, 5*time.Millisecond, secretVal)
		fx = writeTestConfigAndBundle(t, srv.URL(), 1, secretEnv)
		srv.modelPath = fx.ModelPath

		trialPlanPath, trialPlan := writeTrialPlanFile(t, fx.Root, fx.Config, fx.Bundle, caseIDs)
		trials, _ := strictMapSlice(trialPlan["trials"])
		trialID := asString(trials[0]["trial_id"])

		spec := map[string]any{
			"schema_version":    int64(evidence.SchemaVersion),
			"definition":        "total_observer_control.v2",
			"case_ids":          caseIDs,
			"tolerance_ratio":   0.99,
			"max_wall_seconds":  60.0,
			"max_guard_gap_ns":  int64(5_000_000_000),
			"trial_plan_path":   trialPlanPath,
			"trial_plan_sha256": trialPlan["plan_sha256"],
			"trial_id":          trialID,
		}
		specPath := filepath.Join(t.TempDir(), "spec.json")
		raw, _ := canonicaljson.MarshalCompact(spec)
		mustWriteFile(t, specPath, raw)

		planDir := filepath.Join(t.TempDir(), "plan")
		fRes := FreezeExtension(context.Background(), FreezeOptions{
			SpecPath: specPath, ConfigPath: fx.ConfigPath, OutDir: planDir, GuardPolicy: pol,
		})
		if fRes.ExitCode != 0 {
			t.Fatalf("FreezeExtension(v2) failed: %+v", fRes)
		}

		opts := makeLiveRunOptions(t, fx.Config, pol, "mock_ok")
		opts.PlanPath = filepath.Join(planDir, "plan.json")
		opts.ConfigPath = fx.ConfigPath
		opts.OutDir = filepath.Join(t.TempDir(), "out")
		opts.SamplerFactory = func(sink platforms.TrialSamplerSink, cfg, startEnv map[string]any, _ bool) platforms.LiveSampler {
			return platforms.NewResourceSampler(platforms.LiveSamplerOptions{
				Sink: sink, Config: cfg, StartEnvironment: startEnv, ClockNS: monotonicNS,
				DisableSensors: true, DisableGPU: true,
				EnvironmentFn: func(context.Context, map[string]any) (map[string]any, error) { return mockLinuxEnv(), nil },
			})
		}
		opts.GuardFn = func(context.Context, map[string]any, []config.FileIdentity) error { return nil }
		res := RunExtension(context.Background(), opts)
		if res.ExitCode != 0 || res.Status != "executed" || res.EvidenceDir == nil {
			t.Fatalf("RunExtension(v2) failed: %+v", res)
		}
		assertNoSecretInDir(t, *res.EvidenceDir, secretVal)
		vt := map[string]*reporting.VerifiedTrialRecord{}
		verified, err := reporting.VerifyExtensionPacket(context.Background(), *res.EvidenceDir, vt)
		if err != nil {
			t.Fatalf("VerifyExtensionPacket(v2) failed: %v", err)
		}
		if verified["valid_control"] != true || len(vt) != 2 {
			t.Fatalf("expected valid_control=true and 2 verified on-arms, got valid=%v vt=%d summary=%+v",
				verified["valid_control"], len(vt), verified)
		}
		pyCode, pyPayload := runPyExtCLI(t, "verify", "--path", *res.EvidenceDir)
		if pyCode != 0 {
			t.Fatalf("Python verify rejected Go v2 packet: code=%d payload=%+v", pyCode, pyPayload)
		}
	})
}

type fakeCleanupAdapter struct {
	adapters.Adapter
	obsMode    string
	localProf  bool
	queueReady bool
	capEv      map[string]any
	idle       bool
	waitCalled bool
}

func (a *fakeCleanupAdapter) ObservationMode() string            { return a.obsMode }
func (a *fakeCleanupAdapter) LocalProfile() bool                 { return a.localProf }
func (a *fakeCleanupAdapter) QueueReady() bool                   { return a.queueReady }
func (a *fakeCleanupAdapter) CapabilityEvidence() map[string]any { return a.capEv }
func (a *fakeCleanupAdapter) LastState() *adapters.ResponseState { return nil }
func (a *fakeCleanupAdapter) WaitIdle(context.Context, time.Duration, adapters.ObserveFunc) (bool, error) {
	a.waitCalled = true
	return a.idle, nil
}
func (a *fakeCleanupAdapter) WaitReady(context.Context, time.Duration, adapters.ObserveFunc) (bool, error) {
	a.waitCalled = true
	return a.idle, nil
}
func (a *fakeCleanupAdapter) Close() error { return nil }

func TestCleanupCompleteServiceDirtyPolicy(t *testing.T) {
	lockDir := t.TempDir()
	lock, err := acquireHostLock(filepath.Join(lockDir, "host.lock"), filepath.Join(lockDir, "host.state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()

	if _, err := lock.MarkDirty("run-dirty", "http://127.0.0.1:8080", 4242, 9999, "req-1", "formal"); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{
		"endpoint": map[string]any{
			"url":                 "http://127.0.0.1:8080",
			"server_pid":          int64(4242),
			"process_start_ticks": int64(9999),
		},
	}
	// Native non-live-queue adapter (e.g. vllm) must remain dirty even when WaitReady returns true.
	vllmAd := &fakeCleanupAdapter{
		obsMode: "native", localProf: true, queueReady: true,
		capEv: map[string]any{"family": "vllm"}, idle: true,
	}
	okVllm := cleanupCompleteService(cfg, "", lock, RunOptions{
		AdapterFactory: func(map[string]any, adapters.Options) (adapters.Adapter, error) { return vllmAd, nil },
	})
	if okVllm || !lock.State().Dirty || !vllmAd.waitCalled {
		t.Fatalf("native vllm must keep host dirty: ok=%v dirty=%v waited=%v", okVllm, lock.State().Dirty, vllmAd.waitCalled)
	}

	// Native live-queue adapter (llama-cpp) clears dirty when QueueReady + WaitReady succeed.
	llamaLocal := &fakeCleanupAdapter{
		obsMode: "native", localProf: true, queueReady: true,
		capEv: map[string]any{"family": "llama-cpp"}, idle: true,
	}
	okLocal := cleanupCompleteService(cfg, "", lock, RunOptions{
		AdapterFactory: func(map[string]any, adapters.Options) (adapters.Adapter, error) { return llamaLocal, nil },
	})
	if !okLocal || lock.State().Dirty {
		t.Fatalf("native llama-cpp with live queue should clear dirty: ok=%v dirty=%v", okLocal, lock.State().Dirty)
	}

	// Prism verified_idle adapter clears dirty when WaitIdle confirms idle.
	if _, err := lock.MarkDirty("run-dirty-2", "http://127.0.0.1:8080", 4242, 9999, "req-2", "formal"); err != nil {
		t.Fatal(err)
	}
	prismAd := &fakeCleanupAdapter{obsMode: "verified_idle", idle: true}
	okPrism := cleanupCompleteService(cfg, "", lock, RunOptions{
		AdapterFactory: func(map[string]any, adapters.Options) (adapters.Adapter, error) { return prismAd, nil },
	})
	if !okPrism || lock.State().Dirty {
		t.Fatalf("Prism verified_idle should clear dirty: ok=%v dirty=%v", okPrism, lock.State().Dirty)
	}
}
