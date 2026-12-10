package reporting

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const pyVerifyCLIScript = `
import io, json, sys
from contextlib import redirect_stdout
import inferyard.cli as cli
from inferyard.contracts.validation import json_bytes

buf = io.StringIO()
with redirect_stdout(buf):
    code = cli.main(sys.argv[1:])
payload = json.loads(buf.getvalue().strip())
out = {"exit_code": code, "payload": payload}
sys.stdout.buffer.write(json_bytes(out))
`

func runPyVerifyCLI(t *testing.T, args ...string) (int, map[string]any) {
	t.Helper()
	raw := runPython(t, pyVerifyCLIScript, nil, args...)
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("parse py verify output: %v\n%s", err, string(raw))
	}
	obj := asMap(parsed)
	code, _ := strictInt(obj["exit_code"])
	return int(code), asMap(obj["payload"])
}

func pyVerifyDetailsWithoutType(t *testing.T, args ...string) (int, []byte) {
	t.Helper()
	code, payload := runPyVerifyCLI(t, args...)
	details := deepCopyMap(asMap(payload["details"]))
	delete(details, "artifact_type")
	b, err := canonicaljson.MarshalCompact(details)
	if err != nil {
		t.Fatalf("marshal py details: %v", err)
	}
	return code, b
}

func TestExtensionPacketParity(t *testing.T) {
	f := buildExtOverheadFixtures(t)
	ctx := context.Background()

	for _, tc := range []struct {
		name string
		path string
		live bool
	}{
		{"closed_concurrency_v1", f.ExtClosed, false},
		{"conditional_events_v1", f.ExtConditional, false},
		{"native_tools_v1", f.ExtNativeTools, false},
		{"total_observer_control_v2_live", f.ExtLiveTotalV2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var vt map[string]*VerifiedTrialRecord
			if tc.live {
				vt = map[string]*VerifiedTrialRecord{}
			}
			got, err := VerifyExtensionPacket(ctx, tc.path, vt)
			if err != nil {
				t.Fatalf("VerifyExtensionPacket(%s): %v", tc.name, err)
			}
			pyCode, pyDetails := pyVerifyDetailsWithoutType(t, "verify", "--path", tc.path)
			if pyCode != 0 {
				t.Fatalf("python verify failed with code %d", pyCode)
			}
			assertJSONParity(t, tc.name, got, pyDetails)
			if tc.live && len(vt) != 2 {
				t.Fatalf("expected 2 verified on-arms, got %d", len(vt))
			}
		})
	}

	t.Run("extension_packet_v1_rejected_after_replay", func(t *testing.T) {
		_, err := VerifyExtensionPacket(ctx, f.ExtV1, nil)
		var ufe *evidence.UnsupportedFormatError
		if !errors.As(err, &ufe) {
			t.Fatalf("expected UnsupportedFormatError, got %T: %v", err, err)
		}
		if ufe.Artifact != "extension packet" || ufe.SavedVersion != "extension_packet.v1" ||
			len(ufe.SupportedLabels) != 1 || ufe.SupportedLabels[0] != "extension_packet.v2" {
			t.Fatalf("unexpected UnsupportedFormatError: %+v", ufe)
		}
		pyCode, pyPayload := runPyVerifyCLI(t, "verify", "--path", f.ExtV1)
		if pyCode != 2 {
			t.Fatalf("expected python exit 2 for v1 extension packet, got %d (%v)", pyCode, pyPayload)
		}
	})

	t.Run("extension_negative_cases", func(t *testing.T) {
		// 1. Damaged derived summary.json triggers extension_packet_unsealed_or_derived_damaged
		dmgDir := copyDirForMutation(t, f.ExtClosed)
		if err := os.WriteFile(filepath.Join(dmgDir, "summary.json"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyExtensionPacket(ctx, dmgDir, nil); !evidence.IsEvidenceCode(err, "extension_packet_unsealed_or_derived_damaged") {
			t.Fatalf("expected extension_packet_unsealed_or_derived_damaged, got %v", err)
		}
		// 2. Symlink inside packet triggers unsafe_evidence_symlink
		symDir := copyDirForMutation(t, f.ExtClosed)
		outside := filepath.Join(t.TempDir(), "outside.txt")
		_ = os.WriteFile(outside, []byte("x"), 0o600)
		if err := os.Symlink(outside, filepath.Join(symDir, "escape.txt")); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyExtensionPacket(ctx, symDir, nil); !evidence.IsEvidenceCode(err, "unsafe_evidence_symlink") {
			t.Fatalf("expected unsafe_evidence_symlink, got %v", err)
		}
		// 3. Re-sealed summary mismatch triggers extension_packet_does_not_replay
		badSumDir := copyDirForMutation(t, f.ExtClosed)
		runPython(t, `
import sys
from pathlib import Path
from inferyard.contracts.validation import json_bytes
from inferyard.evidence.storage import read_json, sha256_file
root = Path(sys.argv[1])
s = read_json(root / "summary.json")
s["planned"] = 999
(root / "summary.json").write_bytes(json_bytes(s))
m = read_json(root / "manifest.json")
m["files"]["summary.json"]["sha256"] = sha256_file(root / "summary.json")
m["files"]["summary.json"]["bytes"] = (root / "summary.json").stat().st_size
(root / "manifest.json").write_bytes(json_bytes(m))
`, nil, badSumDir)
		if _, err := VerifyExtensionPacket(ctx, badSumDir, nil); !evidence.IsEvidenceCode(err, "extension_packet_does_not_replay") {
			t.Fatalf("expected extension_packet_does_not_replay, got %v", err)
		}
	})
}

func TestOverheadParity(t *testing.T) {
	f := buildExtOverheadFixtures(t)
	ctx := context.Background()

	cases := []struct {
		name      string
		overhead  string
		target    string
		wantExit  int
		checkPass bool
	}{
		{"v1_no_target", f.OverheadV1, "", 0, true},
		{"v1_with_target", f.OverheadV1, f.TargetRun, 3, false},
		{"v2_no_target", f.OverheadV2, "", 0, true},
		{"v2_with_target", f.OverheadV2, f.TargetRun, 0, true},
		{"v3_extras_no_target", f.OverheadV3, "", 0, true},
		{"v3_extras_with_target", f.OverheadV3, f.TargetRun, 0, true},
		{"v3_fail_tolerance", f.OverheadFail, "", 3, false},
		{"v3_mismatched_target", f.OverheadV3, f.MismatchTarget, 3, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadOverhead(ctx, tc.overhead, ReadOverheadOptions{TargetPath: tc.target})
			if err != nil {
				t.Fatalf("ReadOverhead(%s): %v", tc.name, err)
			}
			args := []string{"verify", "--path", tc.overhead}
			if tc.target != "" {
				args = append(args, "--target-run", tc.target)
			}
			pyCode, pyDetails := pyVerifyDetailsWithoutType(t, args...)
			assertJSONParity(t, tc.name, got, pyDetails)
			gotExit := OverheadCheckExitCode(got)
			if gotExit != pyCode || gotExit != tc.wantExit {
				t.Fatalf("%s: exit code mismatch go=%d py=%d want=%d", tc.name, gotExit, pyCode, tc.wantExit)
			}
		})
	}

	t.Run("protocol_freeze_and_validate", func(t *testing.T) {
		sha := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		proto, err := FreezeOverheadProtocol(FreezeOverheadProtocolOptions{
			CaseIDs: []string{"c1", "c2"}, IntervalMS: 100, ToleranceRatio: 0.05, MaxWallSeconds: 60.0,
			ConfigSHA256: sha, BundleSHA256: sha, ToolSourceSHA256: sha,
			BoundaryObserver: true, ResourceCollector: "macos-resource.v1",
			FirstEventToleranceRatio: 0.05, EngineRateToleranceRatio: 0.05, BlockGapToleranceMS: 2.5,
		})
		if err != nil {
			t.Fatalf("FreezeOverheadProtocol: %v", err)
		}
		if err := ValidateOverheadProtocol(proto); err != nil {
			t.Fatalf("ValidateOverheadProtocol: %v", err)
		}
		pyBytes := runPython(t, `
import sys
from inferyard.contracts.validation import json_bytes
from inferyard.runtime.overhead_binding import freeze_protocol
sha = sys.argv[1]
p = freeze_protocol(
    case_ids=["c1", "c2"], interval_ms=100, tolerance_ratio=0.05, max_wall_seconds=60.0,
    config_sha256=sha, bundle_sha256=sha, tool_source_sha256=sha,
    boundary_observer=True, resource_collector="macos-resource.v1",
    first_event_tolerance_ratio=0.05, engine_rate_tolerance_ratio=0.05, block_gap_tolerance_ms=2.5,
)
sys.stdout.buffer.write(json_bytes(p))
`, nil, sha)
		assertJSONParity(t, "freeze_protocol_macos_v3_extras", proto, pyBytes)

		// Tampering must fail ValidateOverheadProtocol
		tampered := deepCopyMap(proto)
		tampered["interval_ms"] = int64(200)
		if err := ValidateOverheadProtocol(tampered); !evidence.IsEvidenceCode(err, "overhead_protocol_mismatch") {
			t.Fatalf("expected overhead_protocol_mismatch, got %v", err)
		}
		// Extra contracts require boundary observer
		_, err = FreezeOverheadProtocol(FreezeOverheadProtocolOptions{
			CaseIDs: []string{"c1"}, IntervalMS: 100, ToleranceRatio: 0.05, MaxWallSeconds: 60.0,
			ConfigSHA256: sha, BundleSHA256: sha, ToolSourceSHA256: sha,
			FirstEventToleranceRatio: 0.05,
		})
		if !evidence.IsEvidenceCode(err, "first_event_overhead_requires_boundary_observer") {
			t.Fatalf("expected first_event_overhead_requires_boundary_observer, got %v", err)
		}
	})
}

func copyDirForMutation(t *testing.T, src string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), filepath.Base(src))
	err := filepath.Walk(src, func(p string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o600)
	})
	if err != nil {
		t.Fatalf("copyDirForMutation: %v", err)
	}
	return dst
}
