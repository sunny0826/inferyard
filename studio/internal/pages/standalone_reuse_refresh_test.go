package pages

import (
	"encoding/json"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func TestReusableStandaloneServiceSupportsBinaryLlamaServer(t *testing.T) {
	ggufModel := core.ModelAsset{Name: "Qwen3-8B.gguf", Path: "/models/Qwen3-8B.gguf", Format: "gguf", Available: true}
	binEng := core.EngineAsset{Name: "llama-prism · b9999", Family: "", Kind: "", Path: "/ws/engines/llama-prism/llama-server"}

	s := readyState("benchmarks")
	s.serveSupported = true
	s.model = ggufModel.Name
	s.engine = binEng.Name
	s.registry = core.Registry{
		Models:  []core.ModelAsset{ggufModel},
		Engines: []core.EngineAsset{binEng},
	}
	s.checks = core.EngineCheckOverview{
		Supported: true,
		Engines: map[string]core.EngineEligibility{
			binEng.Name: {State: core.EngineCheckEligible, Family: "llama-cpp"},
		},
	}

	// Matching running binary standalone service (>= 8192 context, loopback) is directly reused.
	s.managedServices = []core.EngineState{{
		ServiceID:   core.ServiceIDFor(ggufModel.Name, binEng.Name),
		State:       "running",
		Origin:      core.EngineOriginStandalone,
		Family:      "llama-cpp",
		Executable:  "llama-server",
		EngineName:  binEng.Name,
		ModelName:   ggufModel.Name,
		Model:       ggufModel.Path,
		Pid:         5150,
		Port:        48861,
		ContextSize: 8192,
	}}
	reused, ok := s.reusableStandaloneService(ggufModel.Name, binEng.Name)
	if !ok || reused.Pid != 5150 || reused.Endpoint != "http://127.0.0.1:48861" {
		t.Fatalf("expected binary llama-server standalone service to be reused, got ok=%v reused=%+v", ok, reused)
	}

	// LANAccess=true (wildcard bind) must NOT be directly reused for formal benchmark; triggers handoff instead.
	s.managedServices[0].LANAccess = true
	if _, ok := s.reusableStandaloneService(ggufModel.Name, binEng.Name); ok {
		t.Fatal("expected LANAccess=true standalone service to require handoff")
	}
	s.managedServices[0].LANAccess = false

	// ContextSize < 8192 must require handoff.
	s.managedServices[0].ContextSize = 4096
	if _, ok := s.reusableStandaloneService(ggufModel.Name, binEng.Name); ok {
		t.Fatal("expected context < 8192 standalone service to require handoff")
	}
	s.managedServices[0].ContextSize = 8192

	// Multiple active standalone services must trigger handoff confirmation so competing services are stopped.
	s.managedServices = append(s.managedServices, core.EngineState{
		ServiceID:   "other-svc",
		State:       "running",
		Origin:      core.EngineOriginStandalone,
		Family:      "llama-cpp",
		EngineName:  binEng.Name,
		ModelName:   "other.gguf",
		Pid:         5151,
		Port:        48862,
		ContextSize: 8192,
	})
	if _, ok := s.reusableStandaloneService(ggufModel.Name, binEng.Name); ok {
		t.Fatal("expected multi-service active state to trigger handoff rather than silent reuse")
	}
	if s.guardStandaloneForBenchmark(func() {}) || !s.standalone.benchmarkConfirm {
		t.Fatal("expected guardStandaloneForBenchmark to open confirmation when handoff is required")
	}
}

func TestRefreshMaskSuppressesNonTerminalRunStateAndSyncsLiveSpeed(t *testing.T) {
	makeRunEvent := func(state string) core.Event {
		raw, _ := json.Marshal(map[string]any{"task": map[string]any{"task_id": "t1", "state": state}})
		return core.Event{ID: 1, Type: "run.state", Data: raw}
	}

	for _, st := range []string{"starting", "running", "cancelling"} {
		mask := refreshMaskFor([]core.Event{makeRunEvent(st)}, false)
		if mask != refreshCore {
			t.Fatalf("expected non-terminal state %q to trigger refreshCore only, got %v", st, mask)
		}
	}

	for _, st := range []string{"done", "failed", "cancelled"} {
		mask := refreshMaskFor([]core.Event{makeRunEvent(st)}, false)
		want := refreshCore | refreshHistory | refreshProgress
		if mask != want {
			t.Fatalf("expected terminal state %q to trigger %v, got %v", st, want, mask)
		}
	}

	// Verify live context-speed progress updates in-memory without refreshHistory.
	s := readyState("benchmarks")
	s.speed = &speedWorkspace{
		context: inferyard.ContextSpeed64K,
		current: &speedTask{id: "sp-1", stage: speedPreparing},
	}
	s.syncLiveSpeedCurrent([]core.RunTask{{
		TaskId: "sp-1",
		Kind:   "context_speed",
		State:  "running",
		ContextSpeed: &core.ContextSpeedTask{
			Model:     "m.gguf",
			Engine:    "llama",
			Context:   inferyard.ContextSpeed64K,
			Stage:     "measuring",
			Completed: 4,
			Batch:     &core.SpeedBatchRef{Path: "/tmp/b"},
		},
	}})
	if s.speed.current.stage != speedMeasuring || s.speed.current.completed != 4 {
		t.Fatalf("expected syncLiveSpeedCurrent to update stage=measuring completed=4, got %+v", s.speed.current)
	}
}
