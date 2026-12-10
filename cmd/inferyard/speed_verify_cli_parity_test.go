package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/evidence"
)

func TestSpeedResultsAndVerifyPlanBatchCLIParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := append(os.Environ(), "PYTHONPATH="+filepath.Join(root, "cli", "src"), "INFERYARD_NO_DAEMON=1")

	var fx map[string]string
	if err := json.Unmarshal(runPyScript(t, root, speedVerifyFixturePy, t.TempDir()), &fx); err != nil {
		t.Fatalf("parse fixture map: %v", err)
	}
	assertParity := func(t *testing.T, label string, wantCode int, emptyStderr bool, args ...string) {
		t.Helper()
		goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
		pyCode, pyOut, pyErr := runPyInferyard(t, root, env, args...)
		if goCode != wantCode || pyCode != wantCode {
			t.Fatalf("%s codes: go=%d (%q) py=%d (%q) want=%d", label, goCode, goErr, pyCode, pyErr, wantCode)
		}
		if emptyStderr && (len(goErr) != 0 || len(pyErr) != 0) {
			t.Errorf("%s expected empty stderr: go=%q py=%q", label, goErr, pyErr)
		}
		if g, p := canonicalizeJSON(t, "go "+label, goOut), canonicalizeJSON(t, "py "+label, pyOut); g != p {
			t.Errorf("%s mismatch:\nGO: %s\nPY: %s", label, g, p)
		}
	}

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
			pyCode, pyOut, _ := runPyInferyard(t, root, env, bad...)
			if goCode != 2 || pyCode != 2 || len(goErr) == 0 {
				t.Fatalf("%v codes: go=%d py=%d stderr=%q", bad, goCode, pyCode, goErr)
			}
			var gDoc, pDoc map[string]any
			if err := json.Unmarshal(goOut, &gDoc); err != nil {
				t.Fatalf("go json: %v", err)
			}
			if err := json.Unmarshal(pyOut, &pDoc); err != nil {
				t.Fatalf("py json: %v", err)
			}
			if gDoc["command"] != "speed-results" || gDoc["status"] != pDoc["status"] || gDoc["completeness"] != pDoc["completeness"] {
				t.Errorf("%v envelope mismatch: go=%v py=%v", bad, gDoc, pDoc)
			}
			if !strings.Contains(string(goOut), `"invalid_input"`) || !strings.Contains(string(pyOut), `"invalid_input"`) {
				t.Errorf("%v missing invalid_input: go=%s py=%s", bad, goOut, pyOut)
			}
		}
	})

	symComplete := filepath.Join(t.TempDir(), "complete-link")
	speedCases := []struct {
		name, batch string
		want        int
	}{
		{"complete", fx["complete"], 0}, {"partial", fx["partial"], 3}, {"unsealed", fx["unsealed"], 3},
		{"gaps", fx["gaps"], 0}, {"non_speed", fx["non_speed"], 2}, {"unsupported", fx["unsupported"], 2},
		{"corrupt", fx["corrupt"], 4},
	}
	if os.Symlink(fx["complete"], symComplete) == nil {
		speedCases = append(speedCases, struct {
			name, batch string
			want        int
		}{"symlink_complete", symComplete, 0})
	}
	for _, tc := range speedCases {
		t.Run("speed_results_"+tc.name, func(t *testing.T) {
			assertParity(t, "speed/"+tc.name, tc.want, true, "speed-results", "--batch", tc.batch)
		})
	}

	verifyCases := []struct {
		name string
		want int
		args []string
	}{
		{"plan_file", 0, []string{"verify", "--path", fx["plan_file"]}},
		{"plan_dir", 0, []string{"verify", "--path", fx["plan_dir"]}},
		{"batch_complete", 0, []string{"verify", "--path", fx["complete"]}},
		{"batch_partial", 0, []string{"verify", "--path", fx["partial"]}},
		{"batch_unsealed", 3, []string{"verify", "--path", fx["unsealed"]}},
		{"batch_non_speed", 0, []string{"verify", "--path", fx["non_speed"]}},
		{"batch_corrupt", 4, []string{"verify", "--path", fx["corrupt"]}},
		{"batch_unsupported_version", 2, []string{"verify", "--path", fx["unsupported"]}},
		{"batch_unsupported_origin_labels", 2, []string{"verify", "--path", fx["migrated"]}},
		{"plan_tampered", 4, []string{"verify", "--path", fx["tampered_plan"]}},
		{"plan_invalid_json", 4, []string{"verify", "--path", fx["bad_json"]}},
		{"unrecognized_parent_dir", 4, []string{"verify", "--path", fx["base"]}},
		{"unrecognized_dir_with_source_root", 4, []string{"verify", "--path", fx["base"], "--source-root", "/old=/new"}},
		{"nonexistent_path", 4, []string{"verify", "--path", filepath.Join(fx["base"], "does-not-exist")}},
		{"plan_file_rejects_source_root", 2, []string{"verify", "--path", fx["plan_file"], "--source-root", "/old=/new"}},
		{"plan_dir_rejects_source_root", 2, []string{"verify", "--path", fx["plan_dir"], "--source-root", "/old=/new"}},
		{"batch_rejects_source_root", 2, []string{"verify", "--path", fx["complete"], "--source-root", "/old=/new"}},
		{"batch_rejects_source_run", 2, []string{"verify", "--path", fx["complete"], "--source-run", fx["partial"]}},
	}
	for _, tc := range verifyCases {
		t.Run("verify_"+tc.name, func(t *testing.T) {
			assertParity(t, "verify/"+tc.name, tc.want, false, tc.args...)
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
