package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"

	"inferyard/internal/contracts/schemas"
	"inferyard/internal/evidence"
)

func assertContextSpeedSchema(t *testing.T, label string, raw []byte) {
	t.Helper()
	sch, err := schemas.Compile("context_speed_result")
	if err != nil {
		t.Fatalf("compile context_speed_result schema: %v", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("%s invalid JSON: %v", label, err)
	}
	if err := sch.Validate(doc); err != nil {
		t.Fatalf("%s failed context_speed_result.schema.json validation: %v\nraw=%s", label, err, raw)
	}
}

func TestSpeedResultsAndVerifyPlanBatchCLIBehavior(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := append(os.Environ(), "INFERYARD_NO_DAEMON=1")

	fx := buildSpeedVerifyFixtures(t, root)

	t.Run("speed_results_help", func(t *testing.T) {
		for _, a := range [][]string{{"speed-results", "--help"}, {"speed-results", "-h"}, {"speed-results", "--batch", fx["complete"], "--help"}} {
			if code, out, stderr := runCLI(t, root, env, goBin, a...); code != 0 || len(out) == 0 {
				t.Errorf("%v -> code=%d stdout=%q stderr=%q", a, code, out, stderr)
			}
		}
	})

	t.Run("speed_results_invalid_args", func(t *testing.T) {
		for _, bad := range [][]string{{"speed-results"}, {"speed-results", "--batch", fx["complete"], "extra-arg"}} {
			goCode, goOut, goErr := runCLI(t, root, env, goBin, bad...)
			if goCode != 2 || len(goErr) == 0 {
				t.Fatalf("%v code=%d stderr=%q, want 2 with stderr", bad, goCode, goErr)
			}
			doc := decodeJSONMap(t, "invalid speed-results", goOut)
			if doc["command"] != "speed-results" || doc["status"] != "blocked" || doc["completeness"] != "incomplete" || !strings.Contains(string(goOut), `"invalid_input"`) {
				t.Errorf("%v unexpected envelope: %s", bad, goOut)
			}
		}
	})

	symComplete := filepath.Join(t.TempDir(), "complete-link")
	speedCases := []struct {
		name, batch, wantStatus string
		wantCode                int
		checkSchema             bool
	}{
		{"complete", fx["complete"], "finished", 0, true},
		{"partial", fx["partial"], "partial", 3, true},
		{"unsealed", fx["unsealed"], "partial", 3, true},
		{"gaps", fx["gaps"], "finished", 0, true},
		{"non_speed", fx["non_speed"], "error", 2, false},
		{"unsupported", fx["unsupported"], "error", 2, false},
		{"corrupt", fx["corrupt"], "error", 4, false},
	}
	if os.Symlink(fx["complete"], symComplete) == nil {
		speedCases = append(speedCases, struct {
			name, batch, wantStatus string
			wantCode                int
			checkSchema             bool
		}{"symlink_complete", symComplete, "finished", 0, true})
	}
	for _, tc := range speedCases {
		t.Run("speed_results_"+tc.name, func(t *testing.T) {
			code, out, stderr := runCLI(t, root, env, goBin, "speed-results", "--batch", tc.batch)
			if code != tc.wantCode {
				t.Fatalf("speed/%s exit=%d want %d (stderr=%q out=%s)", tc.name, code, tc.wantCode, stderr, out)
			}
			if len(stderr) != 0 {
				t.Errorf("speed/%s expected empty stderr, got %q", tc.name, stderr)
			}
			_ = canonicalizeJSON(t, "speed/"+tc.name, out)
			doc := decodeJSONMap(t, "speed/"+tc.name, out)
			if doc["command"] != "speed-results" || doc["status"] != tc.wantStatus {
				t.Errorf("speed/%s command=%v status=%v want speed-results/%q", tc.name, doc["command"], doc["status"], tc.wantStatus)
			}
			if tc.checkSchema {
				detBytes := mustCanonicalBytes(t, doc["details"])
				assertContextSpeedSchema(t, "speed/"+tc.name, detBytes)
			}
		})
	}

	verifyCases := []struct {
		name       string
		wantCode   int
		wantStatus string
		wantSub    string
		args       []string
	}{
		{"plan_file", 0, "validated", "", []string{"verify", "--path", fx["plan_file"]}},
		{"plan_dir", 0, "validated", "", []string{"verify", "--path", fx["plan_dir"]}},
		{"batch_complete", 0, "verified", "", []string{"verify", "--path", fx["complete"]}},
		{"batch_partial", 0, "verified", "", []string{"verify", "--path", fx["partial"]}},
		{"batch_unsealed", 3, "partial", "", []string{"verify", "--path", fx["unsealed"]}},
		{"batch_non_speed", 0, "verified", "", []string{"verify", "--path", fx["non_speed"]}},
		{"batch_corrupt", 4, "error", "", []string{"verify", "--path", fx["corrupt"]}},
		{"batch_unsupported_version", 2, "blocked", `"unsupported_format"`, []string{"verify", "--path", fx["unsupported"]}},
		{"batch_unsupported_origin_labels", 2, "blocked", `"measured"`, []string{"verify", "--path", fx["migrated"]}},
		{"plan_tampered", 4, "error", "", []string{"verify", "--path", fx["tampered_plan"]}},
		{"plan_invalid_json", 4, "error", "", []string{"verify", "--path", fx["bad_json"]}},
		{"unrecognized_parent_dir", 4, "error", "", []string{"verify", "--path", fx["base"]}},
		{"unrecognized_dir_with_source_root", 4, "error", "", []string{"verify", "--path", fx["base"], "--source-root", "/old=/new"}},
		{"nonexistent_path", 4, "error", "", []string{"verify", "--path", filepath.Join(fx["base"], "does-not-exist")}},
		{"plan_file_rejects_source_root", 2, "blocked", `"invalid_input"`, []string{"verify", "--path", fx["plan_file"], "--source-root", "/old=/new"}},
		{"plan_dir_rejects_source_root", 2, "blocked", `"invalid_input"`, []string{"verify", "--path", fx["plan_dir"], "--source-root", "/old=/new"}},
		{"batch_rejects_source_root", 2, "blocked", `"invalid_input"`, []string{"verify", "--path", fx["complete"], "--source-root", "/old=/new"}},
		{"batch_rejects_source_run", 2, "blocked", `"invalid_input"`, []string{"verify", "--path", fx["complete"], "--source-run", fx["partial"]}},
	}
	for _, tc := range verifyCases {
		t.Run("verify_"+tc.name, func(t *testing.T) {
			code, out, stderr := runCLI(t, root, env, goBin, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("verify/%s exit=%d want %d (stderr=%q out=%s)", tc.name, code, tc.wantCode, stderr, out)
			}
			canon := canonicalizeJSON(t, "verify/"+tc.name, out)
			doc := decodeJSONMap(t, "verify/"+tc.name, out)
			if doc["command"] != "verify" || doc["status"] != tc.wantStatus {
				t.Errorf("verify/%s command=%v status=%v want verify/%q\nraw=%s", tc.name, doc["command"], doc["status"], tc.wantStatus, canon)
			}
			if tc.wantSub != "" && !strings.Contains(canon, tc.wantSub) {
				t.Errorf("verify/%s missing %s in %s", tc.name, tc.wantSub, canon)
			}
		})
	}
}

func TestHandleContractOrIOErrorUnsupportedFormat(t *testing.T) {
	cases := []struct {
		name, wantSub, forbidSub string
		err                      *evidence.UnsupportedFormatError
	}{
		{"supported_labels", `"supported_versions":["measured"]`, "", &evidence.UnsupportedFormatError{Artifact: "batch.origin", SavedVersion: "migrated", SupportedLabels: []string{"measured"}}},
		{"supported_versions", `"supported_versions":[3]`, "", &evidence.UnsupportedFormatError{Artifact: "batch", SavedVersion: 2, SupportedVersions: []int{3}}},
		{"empty_array_not_null", `"supported_versions":[]`, `"supported_versions":null`, &evidence.UnsupportedFormatError{Artifact: "report", SavedVersion: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			origOut, origErr := os.Stdout, os.Stderr
			rOut, wOut, _ := os.Pipe()
			rErr, wErr, _ := os.Pipe()
			os.Stdout, os.Stderr = wOut, wErr
			code := handleContractOrIOError("verify", tc.err)
			_ = wOut.Close()
			_ = wErr.Close()
			os.Stdout, os.Stderr = origOut, origErr
			outBytes, _ := io.ReadAll(rOut)
			_, _ = io.ReadAll(rErr)
			_ = rOut.Close()
			_ = rErr.Close()
			if code != exitBlocked {
				t.Fatalf("code=%d, want %d", code, exitBlocked)
			}
			got := canonicalizeJSON(t, tc.name, outBytes)
			if !strings.Contains(got, tc.wantSub) || (tc.forbidSub != "" && strings.Contains(got, tc.forbidSub)) {
				t.Errorf("got %s, want %s (forbid %s)", got, tc.wantSub, tc.forbidSub)
			}
		})
	}
}
