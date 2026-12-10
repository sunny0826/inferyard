package reporting

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const pyEngineV2ReportScript = `
import json, sys
from pathlib import Path
from types import SimpleNamespace
from inferyard.contracts.validation import json_bytes
from inferyard.evidence.storage import VerificationOptions
from inferyard.reporting.engine_comparison_v2_report import verify, write

op = sys.argv[1]
payload = json.loads(sys.stdin.read())
if op == "write":
    req = SimpleNamespace(
        frozen_plan=Path(payload["plan"]).resolve(),
        batch=Path(payload["batch"]).resolve(),
        out=Path(payload["out"]).resolve(),
    )
    res = write(req)
elif op == "verify":
    roots = tuple((Path(a).resolve(), Path(b).resolve()) for a, b in payload.get("source_roots", []))
    res = verify(Path(payload["root"]).resolve(), options=VerificationOptions(roots))
else:
    raise ValueError(op)
sys.stdout.buffer.write(json_bytes(res))
`

func runPyEngineV2Op(t *testing.T, op string, payload map[string]any) []byte {
	t.Helper()
	stdin, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return runPython(t, pyEngineV2ReportScript, stdin, op)
}

func TestEngineComparisonV2ReportParity(t *testing.T) {
	fx := buildEngineV2Fixtures(t)
	ctx := context.Background()

	t.Run("eligible_6_block_batch_and_source_root_remap", func(t *testing.T) {
		tmp := t.TempDir()
		goOut := filepath.Join(tmp, "go-v2")
		pyOut := filepath.Join(tmp, "py-v2")

		goRes, err := WriteEngineComparisonV2(ctx, fx.EligiblePlan, fx.EligibleBatch, goOut)
		if err != nil {
			t.Fatalf("WriteEngineComparisonV2: %v", err)
		}
		if !asBool(goRes["eligible"]) {
			t.Fatalf("expected eligible=true, blockers=%v", goRes["blockers"])
		}
		pyRes := runPyEngineV2Op(t, "write", map[string]any{
			"plan": fx.EligiblePlan, "batch": fx.EligibleBatch, "out": pyOut,
		})
		assertJSONParity(t, "WriteEngineComparisonV2 eligible result", goRes, pyRes)

		goDisk, err := os.ReadFile(filepath.Join(goOut, "engine-comparison.json"))
		if err != nil {
			t.Fatal(err)
		}
		pyDisk, err := os.ReadFile(filepath.Join(pyOut, "engine-comparison.json"))
		if err != nil {
			t.Fatal(err)
		}
		assertBytesParity(t, "engine-comparison.json eligible disk", goDisk, pyDisk)

		// Bidirectional verify
		goVer, err := VerifyEngineComparisonV2(ctx, pyOut, nil)
		if err != nil {
			t.Fatalf("Go VerifyEngineComparisonV2(pyOut): %v", err)
		}
		pyVer := runPyEngineV2Op(t, "verify", map[string]any{"root": goOut})
		assertJSONParity(t, "VerifyEngineComparisonV2 result", goVer, pyVer)

		// Relocate plan + batch under a new parent and verify via --source-root.
		origParent := filepath.Dir(filepath.Dir(fx.EligiblePlan))
		movedParent := copyDirForMutation(t, origParent)
		remaps := [][2]string{{origParent, movedParent}}

		goVerRemap, err := VerifyEngineComparisonV2(ctx, goOut, remaps)
		if err != nil {
			t.Fatalf("Go VerifyEngineComparisonV2(remap): %v", err)
		}
		pyVerRemap := runPyEngineV2Op(t, "verify", map[string]any{
			"root":         goOut,
			"source_roots": [][]string{{origParent, movedParent}},
		})
		assertJSONParity(t, "VerifyEngineComparisonV2 remap", goVerRemap, pyVerRemap)
	})

	t.Run("ineligible_blocked_batch_still_writes_and_verifies", func(t *testing.T) {
		tmp := t.TempDir()
		goOut := filepath.Join(tmp, "go-blocked")
		pyOut := filepath.Join(tmp, "py-blocked")

		goRes, err := WriteEngineComparisonV2(ctx, fx.BlockedPlan, fx.BlockedBatch, goOut)
		if err != nil {
			t.Fatalf("WriteEngineComparisonV2(blocked): %v", err)
		}
		if asBool(goRes["eligible"]) {
			t.Fatalf("expected eligible=false for blocked batch")
		}
		lims, _ := toStringSlice(goRes["limitations"])
		if !slices.Contains(lims, "comparison_output_blocked_no_metrics") {
			t.Fatalf("expected comparison_output_blocked_no_metrics in limitations, got %v", lims)
		}
		pyRes := runPyEngineV2Op(t, "write", map[string]any{
			"plan": fx.BlockedPlan, "batch": fx.BlockedBatch, "out": pyOut,
		})
		assertJSONParity(t, "WriteEngineComparisonV2 blocked result", goRes, pyRes)

		goDisk, _ := os.ReadFile(filepath.Join(goOut, "engine-comparison.json"))
		pyDisk, _ := os.ReadFile(filepath.Join(pyOut, "engine-comparison.json"))
		assertBytesParity(t, "engine-comparison.json blocked disk", goDisk, pyDisk)

		goVer, err := VerifyEngineComparisonV2(ctx, pyOut, nil)
		if err != nil {
			t.Fatalf("Go VerifyEngineComparisonV2(blocked pyOut): %v", err)
		}
		pyVer := runPyEngineV2Op(t, "verify", map[string]any{"root": goOut})
		assertJSONParity(t, "VerifyEngineComparisonV2 blocked", goVer, pyVer)

		// Missing plan path still writes an ineligible report and verifies offline.
		badPlan := filepath.Join(tmp, "missing-plan.json")
		goBadOut := filepath.Join(tmp, "go-bad-plan")
		goBadRes, err := WriteEngineComparisonV2(ctx, badPlan, fx.BlockedBatch, goBadOut)
		if err != nil {
			t.Fatalf("WriteEngineComparisonV2(missing plan): %v", err)
		}
		if asBool(goBadRes["eligible"]) {
			t.Fatal("expected eligible=false for missing plan")
		}
		badLims, _ := toStringSlice(goBadRes["limitations"])
		if !slices.Contains(badLims, "comparison_output_blocked_no_metrics") {
			t.Fatalf("missing comparison_output_blocked_no_metrics in %v", badLims)
		}
		if _, err := VerifyEngineComparisonV2(ctx, goBadOut, nil); err != nil {
			t.Fatalf("VerifyEngineComparisonV2(missing plan): %v", err)
		}

		// Syntactically valid non-v3 plan JSON matches Python byte-for-byte.
		invPlanDir := filepath.Join(tmp, "inv-plan-dir")
		if err := os.MkdirAll(invPlanDir, 0o755); err != nil {
			t.Fatal(err)
		}
		invalidPlan := filepath.Join(invPlanDir, "plan.json")
		if err := os.WriteFile(invalidPlan, []byte(`{"schema_version": 2}`), 0o600); err != nil {
			t.Fatal(err)
		}
		goInvOut := filepath.Join(tmp, "go-inv-plan")
		pyInvOut := filepath.Join(tmp, "py-inv-plan")
		goInvRes, err := WriteEngineComparisonV2(ctx, invalidPlan, fx.BlockedBatch, goInvOut)
		if err != nil {
			t.Fatalf("WriteEngineComparisonV2(invalid plan): %v", err)
		}
		pyInvRes := runPyEngineV2Op(t, "write", map[string]any{
			"plan": invalidPlan, "batch": fx.BlockedBatch, "out": pyInvOut,
		})
		assertJSONParity(t, "WriteEngineComparisonV2 invalid plan", goInvRes, pyInvRes)
	})

	t.Run("legacy_v1_v2_and_tamper_rejections", func(t *testing.T) {
		tmp := t.TempDir()
		hash64 := strings.Repeat("a", 64)

		// v1 artifact -> UnsupportedFormatError(engine-comparison, 1, [2])
		v1Dir := filepath.Join(tmp, "v1")
		if err := os.MkdirAll(v1Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		v1Bytes, _ := canonicaljson.MarshalCompact(map[string]any{
			"definition":  "engine-comparison.v1",
			"source_runs": []map[string]any{{"run_id": "r1"}},
			"producer":    map[string]any{"tool_source_sha256": hash64, "template_sha256": hash64},
		})
		if err := os.WriteFile(filepath.Join(v1Dir, "engine-comparison.json"), v1Bytes, 0o600); err != nil {
			t.Fatal(err)
		}
		var ufe *evidence.UnsupportedFormatError
		if _, err := VerifyEngineComparisonV2(ctx, v1Dir, nil); !errors.As(err, &ufe) || ufe.Artifact != "engine-comparison" || ufe.SavedVersion != 1 {
			t.Fatalf("expected UnsupportedFormatError(v1), got %v", err)
		}

		// legacy v2 (missing format_version + template_sha256) -> UnsupportedFormatError(nil, [2])
		legV2Dir := filepath.Join(tmp, "legacy-v2")
		if err := os.MkdirAll(legV2Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		legBytes, _ := canonicaljson.MarshalCompact(map[string]any{
			"definition":  "engine-comparison.v2",
			"plan":        map[string]any{"path": "p.json"},
			"batch":       map[string]any{"path": "b"},
			"comparisons": map[string]any{},
			"source_runs": []map[string]any{{"run_id": "r1"}},
			"producer":    map[string]any{"tool_source_sha256": hash64, "template_sha256": hash64},
		})
		if err := os.WriteFile(filepath.Join(legV2Dir, "engine-comparison.json"), legBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		ufe = nil
		if _, err := VerifyEngineComparisonV2(ctx, legV2Dir, nil); !errors.As(err, &ufe) || ufe.Artifact != "engine-comparison" || ufe.SavedVersion != nil {
			t.Fatalf("expected UnsupportedFormatError(legacy v2 nil), got %v", err)
		}

		// Tampered current v2 -> engine_comparison_recomputation_mismatch
		validOut := filepath.Join(tmp, "valid-v2")
		if _, err := WriteEngineComparisonV2(ctx, fx.EligiblePlan, fx.EligibleBatch, validOut); err != nil {
			t.Fatal(err)
		}
		tampered := copyDirForMutation(t, validOut)
		doc, _ := evidence.ReadJSONObject(filepath.Join(tampered, "engine-comparison.json"))
		doc["eligible"] = false
		b, _ := canonicaljson.MarshalCompact(doc)
		if err := os.WriteFile(filepath.Join(tampered, "engine-comparison.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyEngineComparisonV2(ctx, tampered, nil); !evidence.IsEvidenceCode(err, "engine_comparison_recomputation_mismatch") {
			t.Fatalf("expected engine_comparison_recomputation_mismatch, got %v", err)
		}

		// Tampered source_runs[*].run_id -> engine_comparison_sources_mismatch
		srcTamper := copyDirForMutation(t, validOut)
		doc2, _ := evidence.ReadJSONObject(filepath.Join(srcTamper, "engine-comparison.json"))
		asMap(doc2["source_runs"].([]any)[0])["run_id"] = "tampered-run-id"
		b2, _ := canonicaljson.MarshalCompact(doc2)
		if err := os.WriteFile(filepath.Join(srcTamper, "engine-comparison.json"), b2, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyEngineComparisonV2(ctx, srcTamper, nil); !evidence.IsEvidenceCode(err, "engine_comparison_sources_mismatch") {
			t.Fatalf("expected engine_comparison_sources_mismatch, got %v", err)
		}
	})
}
