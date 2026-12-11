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

func TestExtensionPacketContracts(t *testing.T) {
	f := buildExtOverheadFixtures(t)
	ctx := context.Background()

	for _, tc := range []struct {
		name     string
		path     string
		live     bool
		wantDefn string
	}{
		{"closed_concurrency_v1", f.ExtClosed, false, "closed_concurrency.v1"},
		{"conditional_events_v1", f.ExtConditional, false, "conditional_events.v1"},
		{"native_tools_v1", f.ExtNativeTools, false, "native_tools.v1"},
		{"total_observer_control_v2_live", f.ExtLiveTotalV2, true, "total_observer_control.v2"},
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
			assertCanonicalValid(t, tc.name, got)
			if asString(got["definition"]) != tc.wantDefn {
				t.Fatalf("%s: definition=%v, want %s", tc.name, got["definition"], tc.wantDefn)
			}
			switch tc.name {
			case "closed_concurrency_v1":
				if planned, _ := strictInt(got["planned"]); planned != 4 {
					t.Fatalf("closed_concurrency planned=%v, want 4", got["planned"])
				}
				if good, _ := strictInt(got["goodput_numerator"]); good != 3 {
					t.Fatalf("closed_concurrency goodput_numerator=%v, want 3", got["goodput_numerator"])
				}
				if !asBool(got["complete"]) {
					t.Fatalf("closed_concurrency complete=%v, want true", got["complete"])
				}
			case "conditional_events_v1":
				if obs := asMapSlice(got["observations"]); len(obs) != 4 {
					t.Fatalf("conditional_events observations=%d, want 4", len(obs))
				}
			case "native_tools_v1":
				if comp, _ := strictInt(got["completed"]); comp != 2 {
					t.Fatalf("native_tools completed=%v, want 2", got["completed"])
				}
				if allPass, ok := strictFiniteFloat(asMap(got["rates"])["all_pass"]); !ok || allPass != 1.0 {
					t.Fatalf("native_tools rates.all_pass=%v, want 1.0", asMap(got["rates"])["all_pass"])
				}
			case "total_observer_control_v2_live":
				if !asBool(got["valid_control"]) || !asBool(got["within_tolerance"]) || !asBool(got["hardware_qualified"]) {
					t.Fatalf("total_observer_control expected valid+within+qualified, got %v", got)
				}
				if len(vt) != 2 {
					t.Fatalf("expected 2 verified on-arms, got %d", len(vt))
				}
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
	})

	t.Run("extension_negative_cases", func(t *testing.T) {
		// 1. Damaged derived summary.json triggers extension_packet_unsealed_or_derived_damaged.
		dmgDir := copyDirForMutation(t, f.ExtClosed)
		if err := os.WriteFile(filepath.Join(dmgDir, "summary.json"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyExtensionPacket(ctx, dmgDir, nil); !evidence.IsEvidenceCode(err, "extension_packet_unsealed_or_derived_damaged") {
			t.Fatalf("expected extension_packet_unsealed_or_derived_damaged, got %v", err)
		}
		// 2. Symlink inside packet triggers unsafe_evidence_symlink.
		symDir := copyDirForMutation(t, f.ExtClosed)
		outside := filepath.Join(t.TempDir(), "outside.txt")
		_ = os.WriteFile(outside, []byte("x"), 0o600)
		if err := os.Symlink(outside, filepath.Join(symDir, "escape.txt")); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyExtensionPacket(ctx, symDir, nil); !evidence.IsEvidenceCode(err, "unsafe_evidence_symlink") {
			t.Fatalf("expected unsafe_evidence_symlink, got %v", err)
		}
		// 3. Re-sealed summary mismatch triggers extension_packet_does_not_replay.
		badSumDir := copyDirForMutation(t, f.ExtClosed)
		sumPath := filepath.Join(badSumDir, "summary.json")
		sumDoc, err := evidence.ReadJSONObject(sumPath)
		if err != nil {
			t.Fatal(err)
		}
		sumDoc["planned"] = int64(999)
		writeCanonicalFile(t, sumPath, sumDoc)
		mPath := filepath.Join(badSumDir, "manifest.json")
		mDoc, err := evidence.ReadJSONObject(mPath)
		if err != nil {
			t.Fatal(err)
		}
		sha, size, err := evidence.SHA256File(sumPath)
		if err != nil {
			t.Fatal(err)
		}
		sumEntry := asMap(asMap(mDoc["files"])["summary.json"])
		sumEntry["sha256"] = sha
		sumEntry["bytes"] = size
		writeCanonicalFile(t, mPath, mDoc)
		if _, err := VerifyExtensionPacket(ctx, badSumDir, nil); !evidence.IsEvidenceCode(err, "extension_packet_does_not_replay") {
			t.Fatalf("expected extension_packet_does_not_replay, got %v", err)
		}
	})
}

func TestOverheadContracts(t *testing.T) {
	f := buildExtOverheadFixtures(t)
	ctx := context.Background()

	cases := []struct {
		name           string
		overhead       string
		target         string
		wantExit       int
		wantExtras     bool
		wantTargetApp  bool
		wantEnvElig    bool
	}{
		{"v1_no_target", f.OverheadV1, "", 0, false, false, false},
		{"v1_with_target", f.OverheadV1, f.TargetRun, 3, false, true, false},
		{"v2_no_target", f.OverheadV2, "", 0, false, false, false},
		{"v2_with_target", f.OverheadV2, f.TargetRun, 0, false, true, true},
		{"v3_extras_no_target", f.OverheadV3, "", 0, true, false, false},
		{"v3_extras_with_target", f.OverheadV3, f.TargetRun, 0, true, true, true},
		{"v3_fail_tolerance", f.OverheadFail, "", 3, true, false, false},
		{"v3_mismatched_target", f.OverheadV3, f.MismatchTarget, 3, true, false, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadOverhead(ctx, tc.overhead, ReadOverheadOptions{TargetPath: tc.target})
			if err != nil {
				t.Fatalf("ReadOverhead(%s): %v", tc.name, err)
			}
			assertCanonicalValid(t, tc.name, got)
			gotExit := OverheadCheckExitCode(got)
			if gotExit != tc.wantExit {
				t.Fatalf("%s: exit code=%d, want %d (got=%v)", tc.name, gotExit, tc.wantExit, got)
			}
			if asString(got["status"]) != "evaluated" || len(asString(got["protocol_sha256"])) != 64 {
				t.Fatalf("%s: unexpected status/protocol_sha256: %v", tc.name, got)
			}
			if tc.wantExtras {
				for _, ek := range []string{"first_event_assessments", "engine_rate_assessments", "block_gap_assessments"} {
					if asMap(got[ek]) == nil {
						t.Fatalf("%s: missing %s in result", tc.name, ek)
					}
				}
			}
			if tc.target != "" {
				tb := asMap(got["target_binding"])
				if tb == nil || asBool(tb["applicable"]) != tc.wantTargetApp {
					t.Fatalf("%s: target_binding.applicable=%v, want %v (tb=%v)", tc.name, tb["applicable"], tc.wantTargetApp, tb)
				}
				eb := asMap(got["environment_binding"])
				if eb == nil || asBool(eb["eligible"]) != tc.wantEnvElig {
					t.Fatalf("%s: environment_binding.eligible=%v, want %v (eb=%v)", tc.name, eb["eligible"], tc.wantEnvElig, eb)
				}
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
		assertCanonicalValid(t, "freeze_protocol_macos_v3_extras", proto)
		if asString(proto["kind"]) != "collector_overhead_abba.v3" {
			t.Fatalf("kind=%v, want collector_overhead_abba.v3", proto["kind"])
		}
		if asString(asMap(proto["boundary_observer"])["collector"]) != "macos-resource.v1" {
			t.Fatalf("expected macos-resource.v1 boundary observer, got %v", proto["boundary_observer"])
		}
		for _, k := range []string{"first_event_contract", "engine_rate_contract", "block_gap_contract"} {
			if asMap(proto[k]) == nil {
				t.Fatalf("missing extra contract %q in %v", k, proto)
			}
		}
		// Ensure deterministic canonical serialization.
		b1, _ := canonicaljson.MarshalCompact(proto)
		b2, _ := canonicaljson.MarshalCompact(proto)
		if string(b1) != string(b2) {
			t.Fatal("non-deterministic protocol serialization")
		}

		// Tampering must fail ValidateOverheadProtocol.
		tampered := deepCopyMap(proto)
		tampered["interval_ms"] = int64(200)
		if err := ValidateOverheadProtocol(tampered); !evidence.IsEvidenceCode(err, "overhead_protocol_mismatch") {
			t.Fatalf("expected overhead_protocol_mismatch, got %v", err)
		}
		// Extra contracts require boundary observer.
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
		t.Fatalf("copyDirForMutation(%s): %v", src, err)
	}
	return dst
}
