package catalogue

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/scoring"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func runPythonCatalogue(t *testing.T, kind string) map[string]any {
	t.Helper()
	root := repoRoot(t)
	cliDir := filepath.Join(root, "cli")
	var cmd *exec.Cmd
	if venvBin := findVenvPython(cliDir); venvBin != "" {
		cmd = exec.Command(venvBin, "-B", "-m", "inferyard", "catalogue", "--kind", kind)
	} else {
		cmd = exec.Command("uv", "run", "--directory", cliDir, "--frozen", "inferyard", "catalogue", "--kind", kind)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python catalogue --kind %s failed: %v\nstdout:\n%s\nstderr:\n%s", kind, err, stdout.String(), stderr.String())
	}
	parsed, err := canonicaljson.ParseStrict(stdout.Bytes())
	if err != nil {
		t.Fatalf("parse python output: %v", err)
	}
	envelope := parsed.(map[string]any)
	return envelope["details"].(map[string]any)
}

func findVenvPython(cliDir string) string {
	for _, cand := range []string{
		filepath.Join(cliDir, ".venv", "bin", "python"),
		filepath.Join(cliDir, ".venv", "Scripts", "python.exe"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func assertCanonicalEqual(t *testing.T, label string, got, want any) {
	t.Helper()
	gotBytes, err := canonicaljson.MarshalCompact(got)
	if err != nil {
		t.Fatalf("%s: marshal got: %v", label, err)
	}
	wantBytes, err := canonicaljson.MarshalCompact(want)
	if err != nil {
		t.Fatalf("%s: marshal want: %v", label, err)
	}
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Fatalf("%s mismatch vs Python:\ngot:  %s\nwant: %s", label, string(gotBytes), string(wantBytes))
	}
}

func TestParityCatalogueMethods(t *testing.T) {
	got, err := Methods()
	if err != nil {
		t.Fatalf("Methods() failed: %v", err)
	}
	want := runPythonCatalogue(t, "methods")
	assertCanonicalEqual(t, "catalogue methods", got, want)
}

func TestParityCatalogueMetrics(t *testing.T) {
	got, err := Metrics()
	if err != nil {
		t.Fatalf("Metrics() failed: %v", err)
	}
	want := runPythonCatalogue(t, "metrics")
	assertCanonicalEqual(t, "catalogue metrics", got, want)
}

func TestParityCatalogueComponents(t *testing.T) {
	got := Components()
	want := runPythonCatalogue(t, "components")
	assertCanonicalEqual(t, "catalogue components", got, want)
}

func TestByKindAndValidationNegatives(t *testing.T) {
	for _, kind := range []string{"methods", "metrics", "components"} {
		doc, err := ByKind(kind)
		if err != nil || doc == nil {
			t.Fatalf("ByKind(%q) = (%v, %v)", kind, doc != nil, err)
		}
	}

	_, err := ByKind("bogus")
	var ce *ContractError
	if !errors.As(err, &ce) || ce.Field != "catalogue.kind" {
		t.Fatalf("ByKind(bogus) = %v, want catalogue.kind ContractError", err)
	}

	// Duplicate method_id rejected
	dupMethods := map[string]any{
		"items": []any{
			map[string]any{"method_id": "m-1"},
			map[string]any{"method_id": "m-1"},
		},
	}
	if err := validateMethodsDoc(dupMethods); !errors.As(err, &ce) || !strings.Contains(ce.Reason, "duplicate method") {
		t.Fatalf("validateMethodsDoc(dup) = %v, want duplicate method error", err)
	}

	// Metric definition validation negatives
	validMetric := func() map[string]any {
		return map[string]any{
			"schema_version":        scoring.SchemaVersion,
			"metric_id":             "R01",
			"name":                  "Completion Rate",
			"definition_version":    "phase2.v1",
			"unit":                  "ratio",
			"layer":                 "experiment",
			"source":                "request_ledger",
			"window":                "frozen",
			"applicability":         "terminal",
			"required_capabilities": []any{"request_ledger"},
			"aggregation":           "C/D",
			"comparison_policy":     "same",
			"implementation_status": "implemented",
			"scope":                 "core",
			"evidence_refs":         []any{},
		}
	}
	if err := validateMetricDefinition(validMetric()); err != nil {
		t.Fatalf("validMetric failed: %v", err)
	}

	verifiedNoEv := validMetric()
	verifiedNoEv["implementation_status"] = "verified"
	if err := validateMetricDefinition(verifiedNoEv); !errors.As(err, &ce) || !strings.Contains(ce.Reason, "verification requires evidence") {
		t.Fatalf("verified without evidence = %v", err)
	}

	dupCaps := validMetric()
	dupCaps["required_capabilities"] = []any{"cap_a", "cap_a"}
	if err := validateMetricDefinition(dupCaps); !errors.As(err, &ce) || !strings.Contains(ce.Reason, "duplicate identifier") {
		t.Fatalf("duplicate required_capabilities = %v", err)
	}

	badRefPath := validMetric()
	badRefPath["evidence_refs"] = []any{
		map[string]any{"path": "../escape.json", "sha256": strings.Repeat("a", 64)},
	}
	if err := validateMetricDefinition(badRefPath); !errors.As(err, &ce) || !strings.Contains(ce.Reason, "relative contained artifact path") {
		t.Fatalf("escaping evidence_ref path = %v", err)
	}

	goodRef := validMetric()
	goodRef["implementation_status"] = "verified"
	goodRef["evidence_refs"] = []any{
		map[string]any{
			"path":   "evidence/run.json",
			"sha256": strings.Repeat("a", 64),
			"member": map[string]any{"kind": "input", "name": "run", "sha256": strings.Repeat("b", 64)},
		},
	}
	if err := validateMetricDefinition(goodRef); err != nil {
		t.Fatalf("verified metric with valid evidence_ref failed: %v", err)
	}
}
