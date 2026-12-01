package pages

import (
	"testing"

	"inferyard/studio/internal/core"
)

func TestComputeBackendChoiceLabelAndStateKind(t *testing.T) {
	if got := computeBackendStateKind("cuda"); got != stateInfo {
		t.Fatalf("expected GPU stateInfo, got %v", got)
	}
	if got := computeBackendStateKind("cpu"); got != stateWarning {
		t.Fatalf("expected CPU stateWarning, got %v", got)
	}
	if got := computeBackendChoiceLabel("llama-server", "cuda"); got != "[GPU · CUDA] llama-server" {
		t.Fatalf("unexpected choice label: %q", got)
	}
	if got := computeBackendChoiceLabel("[CPU] llama-server", "cpu"); got != "[CPU] llama-server" {
		t.Fatalf("expected idempotent choice label, got %q", got)
	}
}

func TestReportSummaryBackends(t *testing.T) {
	report := core.ReportSummary{
		RunSummaries: []core.ReportListRun{
			{RunID: "r1", Backend: "cpu"},
			{RunID: "r2", Backend: "cuda"},
			{RunID: "r3", Backend: "CPU"},
		},
	}
	got := reportSummaryBackends(report)
	if len(got) != 2 || got[0] != "cpu" || got[1] != "cuda" {
		t.Fatalf("unexpected report backends: %v", got)
	}
}

func TestEngineChoicesIncludeComputePrefix(t *testing.T) {
	s := &viewState{
		registry: core.Registry{
			Engines: []core.EngineAsset{
				{Name: "llama-cpu", Family: "llama-cpp", Backend: "cpu"},
				{Name: "llama-gpu", Family: "llama-cpp", Backend: "cuda"},
			},
		},
		checks: core.EngineCheckOverview{
			Supported: true,
			Engines: map[string]core.EngineEligibility{
				"llama-cpu": {State: core.EngineCheckEligible, Mode: "cpu"},
				"llama-gpu": {State: core.EngineCheckEligible, Mode: "cuda"},
			},
		},
	}
	opts, _, hasEligible := s.engineChoices(nil)
	if !hasEligible || len(opts) != 3 {
		t.Fatalf("expected 3 options (placeholder + 2 engines), got %d (hasEligible=%v)", len(opts), hasEligible)
	}
	if opts[1].Label != "[CPU] llama-cpu" {
		t.Fatalf("expected [CPU] prefix, got %q", opts[1].Label)
	}
	if opts[2].Label != "[GPU · CUDA] llama-gpu" {
		t.Fatalf("expected [GPU · CUDA] prefix, got %q", opts[2].Label)
	}
}
