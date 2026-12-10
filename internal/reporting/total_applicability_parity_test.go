package reporting

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/analysis"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const pyTotalApplicabilityScript = `
import json, sys
from pathlib import Path
from inferyard.analysis.comparison_input import comparison_input
from inferyard.contracts.validation import json_bytes
from inferyard.reporting.total_applicability import (
    clock_span, config_domain, load_performance_evidence_v3,
    load_total_applicability, workload_domain,
)

mode = sys.argv[1]
if mode == "clock_span":
    res = clock_span(Path(sys.argv[2]))
elif mode == "domains":
    data, _ = comparison_input(Path(sys.argv[2]))
    res = {"config_domain": config_domain(data["config"]), "workload_domain": workload_domain(data)}
elif mode == "applicability":
    overhead, target = Path(sys.argv[2]), Path(sys.argv[3])
    remaps = json.loads(sys.argv[4])
    source_roots = tuple((Path(a).resolve(), Path(b).resolve()) for a, b in remaps)
    data, _ = comparison_input(target)
    res = load_total_applicability(overhead, target, data=data, source_roots=source_roots)
elif mode == "perf_v3":
    overhead, target = Path(sys.argv[2]), Path(sys.argv[3])
    remaps = json.loads(sys.argv[4])
    source_roots = tuple((Path(a).resolve(), Path(b).resolve()) for a, b in remaps)
    data, ref = comparison_input(target)
    res = load_performance_evidence_v3(
        overhead, target, data=data, reference=ref, source_roots=source_roots,
    )
else:
    raise ValueError(mode)
sys.stdout.buffer.write(json_bytes(res))
`

func TestTotalApplicabilityParity(t *testing.T) {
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
		pySpan := runPython(t, pyTotalApplicabilityScript, nil, "clock_span", f.TargetRun)
		assertJSONParity(t, "ClockSpan", gotSpan, pySpan)

		gotDomains := map[string]any{
			"config_domain":   ConfigDomain(targetData.Config),
			"workload_domain": WorkloadDomain(targetData),
		}
		pyDomains := runPython(t, pyTotalApplicabilityScript, nil, "domains", f.TargetRun)
		assertJSONParity(t, "ConfigDomain_WorkloadDomain", gotDomains, pyDomains)

		// Verify startup_args locator stripping and <bound-asset> replacement parity.
		cfgWithArgs := deepCopyMap(targetData.Config)
		asMap(cfgWithArgs["model"])["local_path"] = "/opt/models/m.gguf"
		asMap(cfgWithArgs["model"])["template_path"] = "/opt/models/chat.jinja"
		asMap(cfgWithArgs["engine"])["startup_args"] = []any{
			"-m", "/opt/models/m.gguf", "--host", "127.0.0.1", "--port=8080",
			"--chat-template-file=/opt/models/chat.jinja", "/opt/models/chat.jinja", "--ctx-size", "4096",
		}
		cfgJSON, err := canonicaljson.MarshalCompact(cfgWithArgs)
		if err != nil {
			t.Fatal(err)
		}
		pyCfgDom := runPython(t, `
import json, sys
from inferyard.contracts.validation import json_bytes
from inferyard.reporting.total_applicability import config_domain
sys.stdout.buffer.write(json_bytes(config_domain(json.loads(sys.stdin.read()))))
`, cfgJSON)
		assertJSONParity(t, "ConfigDomain_bound_assets", ConfigDomain(cfgWithArgs), pyCfgDom)
	})

	t.Run("load_total_applicability_eligible", func(t *testing.T) {
		got, err := LoadTotalApplicability(ctx, f.OverheadV3, f.TargetRun, targetData, nil, false)
		if err != nil {
			t.Fatalf("LoadTotalApplicability: %v", err)
		}
		if !asBool(got["eligible"]) {
			t.Fatalf("expected eligible=true, got reasons=%v", got["reasons"])
		}
		pyBytes := runPython(t, pyTotalApplicabilityScript, nil, "applicability", f.OverheadV3, f.TargetRun, "[]")
		assertJSONParity(t, "LoadTotalApplicability_eligible", got, pyBytes)
	})

	t.Run("load_total_applicability_missing_binding", func(t *testing.T) {
		got, err := LoadTotalApplicability(ctx, f.OverheadV3NoBind, f.TargetRun, targetData, nil, false)
		if err != nil {
			t.Fatalf("LoadTotalApplicability(missing): %v", err)
		}
		pyBytes := runPython(t, pyTotalApplicabilityScript, nil, "applicability", f.OverheadV3NoBind, f.TargetRun, "[]")
		assertJSONParity(t, "LoadTotalApplicability_missing", got, pyBytes)
	})

	t.Run("load_total_applicability_source_root_remap", func(t *testing.T) {
		// Copy the live total-control packet to a new root and remap old->new while keeping the binding file unchanged.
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
		if !asBool(got["eligible"]) {
			t.Fatalf("expected remapped eligible=true, got reasons=%v", got["reasons"])
		}
		remapJSON := `[[` + quoteJSON(oldParent) + `,` + quoteJSON(relocatedBase) + `]]`
		pyBytes := runPython(t, pyTotalApplicabilityScript, nil, "applicability", f.OverheadV3, f.TargetRun, remapJSON)
		assertJSONParity(t, "LoadTotalApplicability_remapped", got, pyBytes)
	})

	t.Run("load_performance_evidence_v3_with_and_without_incremental", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			overhead string
		}{
			{"with_incremental_protocol", f.OverheadV3},
			{"total_observer_only", f.OverheadTotal},
			{"missing_binding_with_incremental", f.OverheadV3NoBind},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := LoadPerformanceEvidenceV3(
					ctx, tc.overhead, f.TargetRun, targetData, targetData.SourceRef, nil, false,
				)
				if err != nil {
					t.Fatalf("LoadPerformanceEvidenceV3(%s): %v", tc.name, err)
				}
				pyBytes := runPython(t, pyTotalApplicabilityScript, nil, "perf_v3", tc.overhead, f.TargetRun, "[]")
				assertJSONParity(t, "LoadPerformanceEvidenceV3_"+tc.name, got, pyBytes)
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

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
