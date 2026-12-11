package reporting

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

func TestTotalApplicabilityContracts(t *testing.T) {
	f := buildExtOverheadFixtures(t)
	ctx := context.Background()

	targetData, err := analysis.ComparisonInput(f.TargetRun, false)
	if err != nil {
		t.Fatalf("ComparisonInput(target): %v", err)
	}

	t.Run("clock_span_and_domains", func(t *testing.T) {
		gotSpan, err := ClockSpan(f.TargetRun)
		if err != nil {
			t.Fatalf("ClockSpan: %v", err)
		}
		assertCanonicalValid(t, "ClockSpan", gotSpan)
		if asString(gotSpan["boot_id"]) != extBootID {
			t.Fatalf("boot_id=%v, want %s", gotSpan["boot_id"], extBootID)
		}
		startNS, okS := strictInt(gotSpan["start_ns"])
		endNS, okE := strictInt(gotSpan["end_ns"])
		if !okS || !okE || startNS <= 0 || endNS <= startNS {
			t.Fatalf("unexpected clock span bounds: %v", gotSpan)
		}

		cfgDom := ConfigDomain(targetData.Config)
		wkDom := WorkloadDomain(targetData)
		assertCanonicalValid(t, "ConfigDomain", cfgDom)
		assertCanonicalValid(t, "WorkloadDomain", wkDom)
		if asMap(cfgDom["model"]) == nil || asMap(cfgDom["generation"]) == nil {
			t.Fatalf("ConfigDomain missing model/generation: %v", cfgDom)
		}
		wk := asMap(wkDom["workload"])
		if wk == nil || wk["config"] != nil || wk["bundle"] != nil {
			t.Fatalf("WorkloadDomain expected stripped config/bundle, got %v", wkDom)
		}
		if len(toAnySliceTest(asMap(wk["protocol"])["case_ids"])) != 2 {
			t.Fatalf("WorkloadDomain expected 2 case_ids, got %v", wk["protocol"])
		}

		// Verify startup_args locator stripping and <bound-asset> replacement.
		cfgWithArgs := deepCopyMap(targetData.Config)
		asMap(cfgWithArgs["model"])["local_path"] = "/opt/models/m.gguf"
		asMap(cfgWithArgs["model"])["template_path"] = "/opt/models/chat.jinja"
		asMap(cfgWithArgs["engine"])["startup_args"] = []any{
			"-m", "/opt/models/m.gguf", "--host", "127.0.0.1", "--port=8080",
			"--chat-template-file=/opt/models/chat.jinja", "/opt/models/chat.jinja", "--ctx-size", "4096",
		}
		domWithArgs := ConfigDomain(cfgWithArgs)
		gotArgs, ok := toStringSlice(asMap(domWithArgs["engine"])["startup_args"])
		if !ok {
			t.Fatalf("expected string slice startup_args, got %#v", domWithArgs["engine"])
		}
		wantArgs := []string{
			"--chat-template-file=<bound-asset>", "<bound-asset>",
			"--ctx-size", "4096",
		}
		if !reflect.DeepEqual(gotArgs, wantArgs) {
			t.Fatalf("startup_args normalized=%v, want %v", gotArgs, wantArgs)
		}
	})

	t.Run("load_total_applicability_eligible", func(t *testing.T) {
		got, err := LoadTotalApplicability(ctx, f.OverheadV3, f.TargetRun, targetData, nil, false)
		if err != nil {
			t.Fatalf("LoadTotalApplicability: %v", err)
		}
		assertCanonicalValid(t, "LoadTotalApplicability_eligible", got)
		if !asBool(got["eligible"]) {
			t.Fatalf("expected eligible=true, got reasons=%v", got["reasons"])
		}
		if reasons := toAnySliceTest(got["reasons"]); len(reasons) != 0 {
			t.Fatalf("expected empty reasons when eligible, got %v", reasons)
		}
	})

	t.Run("load_total_applicability_missing_binding", func(t *testing.T) {
		got, err := LoadTotalApplicability(ctx, f.OverheadV3NoBind, f.TargetRun, targetData, nil, false)
		if err != nil {
			t.Fatalf("LoadTotalApplicability(missing): %v", err)
		}
		assertCanonicalValid(t, "LoadTotalApplicability_missing", got)
		if asBool(got["eligible"]) {
			t.Fatalf("expected eligible=false when binding missing, got %v", got)
		}
		if len(toAnySliceTest(got["reasons"])) == 0 {
			t.Fatalf("expected non-empty reasons when binding missing, got %v", got)
		}
	})

	t.Run("load_total_applicability_source_root_remap", func(t *testing.T) {
		relocatedBase := t.TempDir()
		relocatedExt := filepath.Join(relocatedBase, filepath.Base(f.ExtLiveTotalV2))
		copied := copyDirForMutation(t, f.ExtLiveTotalV2)
		if err := os.Rename(copied, relocatedExt); err != nil {
			t.Fatal(err)
		}
		oldParent := filepath.Dir(f.ExtLiveTotalV2)
		remaps := [][2]string{{oldParent, relocatedBase}}
		got, err := LoadTotalApplicability(ctx, f.OverheadV3, f.TargetRun, targetData, remaps, false)
		if err != nil {
			t.Fatalf("LoadTotalApplicability(remap): %v", err)
		}
		assertCanonicalValid(t, "LoadTotalApplicability_remapped", got)
		if !asBool(got["eligible"]) {
			t.Fatalf("expected remapped eligible=true, got reasons=%v", got["reasons"])
		}
	})

	t.Run("load_performance_evidence_v3_with_and_without_incremental", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			overhead     string
			wantEligible bool
			wantIncr     bool
		}{
			{"with_incremental_protocol", f.OverheadV3, true, true},
			{"total_observer_only", f.OverheadTotal, true, false},
			{"missing_binding_with_incremental", f.OverheadV3NoBind, false, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := LoadPerformanceEvidenceV3(
					ctx, tc.overhead, f.TargetRun, targetData, targetData.SourceRef, nil, false,
				)
				if err != nil {
					t.Fatalf("LoadPerformanceEvidenceV3(%s): %v", tc.name, err)
				}
				assertCanonicalValid(t, "LoadPerformanceEvidenceV3_"+tc.name, got)
				if asBool(got["eligible"]) != tc.wantEligible {
					t.Fatalf("%s: eligible=%v, want %v (reasons=%v)", tc.name, got["eligible"], tc.wantEligible, got["reasons"])
				}
				incStatus := asString(asMap(got["incremental_diagnostic"])["status"])
				wantIncrStatus := "not_supplied"
				if tc.wantIncr {
					wantIncrStatus = "passed"
				}
				if incStatus != wantIncrStatus {
					t.Fatalf("%s: incremental_diagnostic.status=%q, want %q", tc.name, incStatus, wantIncrStatus)
				}
			})
		}
	})

	t.Run("load_performance_evidence_v3_target_changed", func(t *testing.T) {
		badRef := deepCopyMap(targetData.SourceRef)
		badRef["manifest_sha256"] = "0000000000000000000000000000000000000000000000000000000000000000"
		_, err := LoadPerformanceEvidenceV3(ctx, f.OverheadV3, f.TargetRun, targetData, badRef, nil, false)
		if !evidence.IsEvidenceCode(err, "performance_target_changed_during_read") {
			t.Fatalf("expected performance_target_changed_during_read, got %v", err)
		}
	})
}

func toAnySliceTest(v any) []any {
	s, _ := anySlice(v)
	return s
}
