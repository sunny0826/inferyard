package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"

	"inferyard/internal/contracts/schemas"
)

func copyDirFiles(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(src, ent.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, ent.Name()), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func assertStudioReportSchema(t *testing.T, label string, raw []byte) {
	t.Helper()
	sch, err := schemas.Compile("studio_report")
	if err != nil {
		t.Fatalf("compile studio_report schema: %v", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("%s invalid JSON: %v", label, err)
	}
	if err := sch.Validate(doc); err != nil {
		t.Fatalf("%s failed studio_report.schema.json validation: %v", label, err)
	}
}

func TestW1b1ReportingCLIRoundTripsAndContracts(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := os.Environ()
	tmp := canonicalTempDir(t)

	sealedA := filepath.Join(tmp, "sealed_a")
	sealedB := filepath.Join(tmp, "sealed_b")
	unsealed := filepath.Join(tmp, "unsealed")
	copyDirFiles(t, filepath.Join(root, "internal", "reporting", "testdata", "sealed_run"), sealedA)
	copyDirFiles(t, filepath.Join(root, "internal", "reporting", "testdata", "sealed_run_b"), sealedB)
	copyDirFiles(t, filepath.Join(root, "internal", "reporting", "testdata", "sealed_run"), unsealed)
	if err := os.Remove(filepath.Join(unsealed, "manifest.json")); err != nil {
		t.Fatal(err)
	}

	// 1. verify --path on sealed (exit 0) and unsealed (exit 3) runs.
	for _, tc := range []struct {
		name       string
		runPath    string
		wantCode   int
		wantStatus string
	}{
		{"verify_sealed", sealedA, 0, "verified"},
		{"verify_unsealed", unsealed, 3, "partial"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, stderr := runCLI(t, root, env, goBin, "verify", "--path", tc.runPath)
			if code != tc.wantCode {
				t.Fatalf("exit=%d want %d (stderr=%s out=%s)", code, tc.wantCode, stderr, out)
			}
			_ = canonicalizeJSON(t, tc.name, out)
			doc := decodeJSONMap(t, tc.name, out)
			if doc["command"] != "verify" || doc["status"] != tc.wantStatus {
				t.Errorf("%s unexpected envelope: %s", tc.name, out)
			}
		})
	}

	// 2. report --runs <A> <B> --out <dir> (studio.json schema-valid + rejected by verify).
	t.Run("report_multi_run_and_verify_rejection", func(t *testing.T) {
		outDir := filepath.Join(tmp, "report-out")
		code, out, stderr := runCLI(t, root, env, goBin, "report", "--runs", sealedA, sealedB, "--out", outDir)
		if code != 0 {
			t.Fatalf("report exit=%d stderr=%s out=%s", code, stderr, out)
		}
		doc := decodeJSONMap(t, "report", out)
		if doc["command"] != "report" || doc["status"] != "generated" {
			t.Fatalf("unexpected report envelope: %s", out)
		}
		studioRaw, err := os.ReadFile(filepath.Join(outDir, "studio.json"))
		if err != nil {
			t.Fatal(err)
		}
		assertStudioReportSchema(t, "studio.json", studioRaw)
		studioDoc := decodeJSONMap(t, "studio.json", studioRaw)
		if runs, _ := studioDoc["runs"].([]any); len(runs) != 2 {
			t.Errorf("expected 2 runs in studio.json, got %d", len(runs))
		}
		vCode, vOut, _ := runCLI(t, root, env, goBin, "verify", "--path", outDir)
		if vCode != 4 || !strings.Contains(string(vOut), `"studio_report_not_verifiable"`) {
			t.Errorf("verify studio report: code=%d out=%s, want 4/studio_report_not_verifiable", vCode, vOut)
		}
	})

	// 3. rescore --run --out --scorer phase2.v2 --reason ... + verify round-trip.
	t.Run("rescore_and_verify", func(t *testing.T) {
		outDir := filepath.Join(tmp, "rescore-out")
		code, out, stderr := runCLI(t, root, env, goBin, "rescore", "--run", sealedA, "--out", outDir, "--scorer", "phase2.v2", "--reason", "check v2")
		if code != 0 {
			t.Fatalf("rescore exit=%d stderr=%s out=%s", code, stderr, out)
		}
		for _, fname := range []string{"analysis.json", "rescore.json", "parent-analysis.json"} {
			if raw, err := os.ReadFile(filepath.Join(outDir, fname)); err != nil || len(raw) == 0 {
				t.Errorf("rescore missing/empty %s: err=%v", fname, err)
			}
		}
		vCode, vOut, vErr := runCLI(t, root, env, goBin, "verify", "--path", outDir)
		if vCode != 0 {
			t.Fatalf("verify rescore failed (%d): %s\n%s", vCode, vErr, vOut)
		}
		if doc := decodeJSONMap(t, "verify rescore", vOut); doc["status"] != "verified" {
			t.Errorf("verify rescore status=%v want verified", doc["status"])
		}
	})

	// 4. export --run --out + verify round-trip.
	t.Run("export_and_verify", func(t *testing.T) {
		outDir := filepath.Join(tmp, "export-out")
		code, out, stderr := runCLI(t, root, env, goBin, "export", "--run", sealedA, "--out", outDir)
		if code != 0 {
			t.Fatalf("export exit=%d stderr=%s out=%s", code, stderr, out)
		}
		for _, fname := range []string{"analysis.json", "metrics.csv", "metrics.md", "export.json"} {
			if raw, err := os.ReadFile(filepath.Join(outDir, fname)); err != nil || len(raw) == 0 {
				t.Errorf("export missing/empty %s: err=%v", fname, err)
			}
		}
		vCode, vOut, vErr := runCLI(t, root, env, goBin, "verify", "--path", outDir)
		if vCode != 0 {
			t.Fatalf("verify export failed (%d): %s\n%s", vCode, vErr, vOut)
		}
		if doc := decodeJSONMap(t, "verify export", vOut); doc["status"] != "verified" {
			t.Errorf("verify export status=%v want verified", doc["status"])
		}
	})

	// 5. Existing empty output dir rejected with exit 4 (io_error), and run verify rejects source overrides (exit 2).
	t.Run("negative_existing_empty_out_and_run_source_overrides", func(t *testing.T) {
		emptyOut := filepath.Join(tmp, "existing-empty-dir")
		if err := os.MkdirAll(emptyOut, 0o700); err != nil {
			t.Fatal(err)
		}
		code, out, _ := runCLI(t, root, env, goBin, "report", "--runs", sealedA, "--out", emptyOut)
		if code != 4 || !strings.Contains(string(out), `"io_error"`) {
			t.Errorf("existing empty out dir: code=%d out=%s, want 4/io_error", code, out)
		}
		if entries, err := os.ReadDir(emptyOut); err != nil || len(entries) != 0 {
			t.Errorf("existing empty out dir should remain untouched, got entries=%d err=%v", len(entries), err)
		}
		for _, badVerify := range [][]string{
			{"verify", "--path", sealedA, "--source-run", sealedB},
			{"verify", "--path", sealedA, "--source-root", "/old=/new"},
		} {
			gCode, gOut, _ := runCLI(t, root, env, goBin, badVerify...)
			if gCode != 2 || !strings.Contains(string(gOut), `"invalid_input"`) {
				t.Errorf("%v: code=%d out=%s, want 2/invalid_input", badVerify, gCode, gOut)
			}
		}
	})

	// 6. --help returns 0 on all W1b-1 reporting subcommands.
	for _, helpArgs := range [][]string{
		{"verify", "--help"},
		{"report", "--help"},
		{"rescore", "--help"},
		{"export", "--help"},
	} {
		if code, _, stderr := runCLI(t, root, env, goBin, helpArgs...); code != 0 {
			t.Errorf("%v exit=%d, want 0; stderr=%s", helpArgs, code, stderr)
		}
	}
}
