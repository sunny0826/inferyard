package bundles

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func runPythonInferyard(t *testing.T, args ...string) map[string]any {
	t.Helper()
	root := repoRoot(t)
	cliDir := filepath.Join(root, "cli")
	var cmd *exec.Cmd
	if venvBin := findVenvPython(cliDir); venvBin != "" {
		fullArgs := append([]string{"-B", "-m", "inferyard"}, args...)
		cmd = exec.Command(venvBin, fullArgs...)
	} else {
		fullArgs := append([]string{"run", "--directory", cliDir, "--frozen", "inferyard"}, args...)
		cmd = exec.Command("uv", fullArgs...)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python inferyard %v failed: %v\nstdout:\n%s\nstderr:\n%s", args, err, stdout.String(), stderr.String())
	}
	parsed, err := canonicaljson.ParseStrict(stdout.Bytes())
	if err != nil {
		t.Fatalf("parse python CLI output for %v: %v\nraw:\n%s", args, err, stdout.String())
	}
	envelope, ok := parsed.(map[string]any)
	if !ok {
		t.Fatalf("python CLI output for %v is not a JSON object", args)
	}
	details, ok := envelope["details"].(map[string]any)
	if !ok {
		t.Fatalf("python CLI output for %v missing details object", args)
	}
	return details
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

func TestParityBundlesList(t *testing.T) {
	got, err := List()
	if err != nil {
		t.Fatalf("List() failed: %v", err)
	}
	want := runPythonInferyard(t, "bundles", "list")
	assertCanonicalEqual(t, "bundles list", got, want)
}

func TestParityBundlesVerifyAll(t *testing.T) {
	got, err := Verify("")
	if err != nil {
		t.Fatalf("Verify(\"\") failed: %v", err)
	}
	want := runPythonInferyard(t, "bundles", "verify")
	assertCanonicalEqual(t, "bundles verify", got, want)
}

func TestParityBundlesVerifySingleBuiltinFile(t *testing.T) {
	target := filepath.Join(repoRoot(t), "benchmarks", "bundles", "zh-smoke.json")
	got, err := Verify(target)
	if err != nil {
		t.Fatalf("Verify(%s) failed: %v", target, err)
	}
	want := runPythonInferyard(t, "bundles", "verify", target)
	assertCanonicalEqual(t, "bundles verify single builtin", got, want)
}

func TestParityBundlesVerifyDirectory(t *testing.T) {
	target := filepath.Join(repoRoot(t), "benchmarks", "bundles")
	got, err := Verify(target)
	if err != nil {
		t.Fatalf("Verify(%s) failed: %v", target, err)
	}
	want := runPythonInferyard(t, "bundles", "verify", target)
	assertCanonicalEqual(t, "bundles verify dir", got, want)
}

func TestParityBundlesVerifyCustomLocalFile(t *testing.T) {
	tmp := t.TempDir()
	// Custom bundle named zh-context-speed.json with custom bundle_id must NOT inherit context-speed hints.
	rawSmoke, err := BundleBytes("zh-smoke")
	if err != nil {
		t.Fatalf("BundleBytes(zh-smoke): %v", err)
	}
	doc, err := ValidateBundleBytes(rawSmoke)
	if err != nil {
		t.Fatalf("ValidateBundleBytes(zh-smoke): %v", err)
	}
	doc["bundle_id"] = "my-custom-bundle"
	doc["metadata"] = map[string]any{
		"display_name": map[string]any{"en": "Custom Pack", "zh-Hans": "自定义题集"},
		"description":  map[string]any{"en": "Local test", "zh-Hans": "本地测试"},
		"tags":         []string{"custom"},
	}
	customBytes, err := canonicaljson.MarshalCompact(doc)
	if err != nil {
		t.Fatalf("marshal custom: %v", err)
	}
	target := filepath.Join(tmp, "zh-context-speed.json")
	if err := os.WriteFile(target, customBytes, 0o644); err != nil {
		t.Fatalf("write custom: %v", err)
	}

	got, err := Verify(target)
	if err != nil {
		t.Fatalf("Verify(custom) failed: %v", err)
	}
	want := runPythonInferyard(t, "bundles", "verify", target)
	assertCanonicalEqual(t, "bundles verify custom", got, want)
}

func TestCatalogRegistryHelpers(t *testing.T) {
	cat, err := Catalog()
	if err != nil {
		t.Fatalf("Catalog(): %v", err)
	}
	if _, ok := cat["bundles"]; !ok {
		t.Fatalf("Catalog() missing bundles key")
	}
	// Mutating returned catalog must not affect subsequent calls.
	cat["schema_version"] = 999
	cat2, err := Catalog()
	if err != nil {
		t.Fatalf("Catalog() second call: %v", err)
	}
	if cat2["schema_version"] != json.Number("1") {
		t.Fatalf("Catalog() cache mutated: got %#v", cat2["schema_version"])
	}

	entries, err := Entries()
	if err != nil {
		t.Fatalf("Entries(): %v", err)
	}
	names, err := BundleNames()
	if err != nil {
		t.Fatalf("BundleNames(): %v", err)
	}
	if len(entries) != len(names) || len(names) != 4 {
		t.Fatalf("unexpected catalog size: entries=%d names=%v", len(entries), names)
	}
	wantNames := []string{"zh-core", "zh-svg-pelican", "zh-context-speed", "zh-smoke"}
	if !reflect.DeepEqual(names, wantNames) {
		t.Fatalf("BundleNames() = %v, want %v", names, wantNames)
	}

	defs, err := DefaultBundles()
	if err != nil || !reflect.DeepEqual(defs, []string{"zh-core"}) {
		t.Fatalf("DefaultBundles() = (%v, %v), want [zh-core]", defs, err)
	}
	ws, err := WorkspaceBundles()
	if err != nil || !reflect.DeepEqual(ws, []string{"zh-core", "zh-svg-pelican"}) {
		t.Fatalf("WorkspaceBundles() = (%v, %v), want [zh-core zh-svg-pelican]", ws, err)
	}

	if e := CatalogEntry("zh-core"); e == nil || e["name"] != "zh-core" {
		t.Fatalf("CatalogEntry(zh-core) = %#v", e)
	}
	if e := CatalogEntry("zh-core-v3"); e == nil || e["name"] != "zh-core" {
		t.Fatalf("CatalogEntry(zh-core-v3) = %#v", e)
	}
	if e := CatalogEntry("nonexistent-id"); e != nil {
		t.Fatalf("CatalogEntry(nonexistent-id) = %#v, want nil", e)
	}

	majors := SuiteMajorVersions()
	wantMajors := map[string]int{
		"zh-core":          3,
		"zh-svg-pelican":   1,
		"zh-context-speed": 2026,
		"zh-smoke":         3,
	}
	if !reflect.DeepEqual(majors, wantMajors) {
		t.Fatalf("SuiteMajorVersions() = %v, want %v", majors, wantMajors)
	}
}

func TestResolveSpecAndEffectiveHelpers(t *testing.T) {
	// 1. Builtin name
	name, raw, doc, err := ResolveSpec("zh-core")
	if err != nil || name != "zh-core" || len(raw) == 0 || doc["bundle_id"] != "zh-core-v3" {
		t.Fatalf("ResolveSpec(zh-core) = (%q, %dB, %v, %v)", name, len(raw), doc["bundle_id"], err)
	}
	// 2. Builtin bundle_id
	name2, raw2, doc2, err := ResolveSpec("zh-smoke-v3")
	if err != nil || name2 != "zh-smoke" || len(raw2) == 0 || doc2["bundle_id"] != "zh-smoke-v3" {
		t.Fatalf("ResolveSpec(zh-smoke-v3) = (%q, %dB, %v, %v)", name2, len(raw2), doc2["bundle_id"], err)
	}
	// 3. Local file path
	tmp := t.TempDir()
	localPath := filepath.Join(tmp, "my-local.json")
	if err := os.WriteFile(localPath, raw2, 0o644); err != nil {
		t.Fatal(err)
	}
	name3, _, doc3, err := ResolveSpec(localPath)
	if err != nil || name3 != "my-local" || doc3["bundle_id"] != "zh-smoke-v3" {
		t.Fatalf("ResolveSpec(localPath) = (%q, %v, %v)", name3, doc3["bundle_id"], err)
	}
	// 4. Local file with invalid stem falls back to bundle_id
	badStemPath := filepath.Join(tmp, "-bad stem!.json")
	if err := os.WriteFile(badStemPath, raw2, 0o644); err != nil {
		t.Fatal(err)
	}
	name4, _, _, err := ResolveSpec(badStemPath)
	if err != nil || name4 != "zh-smoke-v3" {
		t.Fatalf("ResolveSpec(badStemPath) = (%q, %v), want zh-smoke-v3", name4, err)
	}
	// 5. Empty or missing spec fails with ContractError
	if _, _, _, err := ResolveSpec("  "); !isContractError(err) {
		t.Fatalf("ResolveSpec(empty) err = %v, want *ContractError", err)
	}
	if _, _, _, err := ResolveSpec(filepath.Join(tmp, "missing.json")); !isContractError(err) {
		t.Fatalf("ResolveSpec(missing) err = %v, want *ContractError", err)
	}

	// EffectiveExecutionHints + EffectiveMetadata overlay
	override := map[string]any{
		"bundle_id":       "zh-core-v3",
		"execution_hints": map[string]any{"default_max_tokens": 1024},
		"metadata":        map[string]any{"tags": []string{"override"}},
	}
	hints := EffectiveExecutionHints(override, "")
	if hints["default_max_tokens"] != 1024 || hints["reasoning_max_tokens"] != json.Number("4096") {
		t.Fatalf("EffectiveExecutionHints overlay = %#v", hints)
	}
	meta := EffectiveMetadata(override, "")
	if !reflect.DeepEqual(meta["tags"], []string{"override"}) || meta["display_name"] == nil {
		t.Fatalf("EffectiveMetadata overlay = %#v", meta)
	}

	// IsContextSpeedBundle via profile and via case_id
	_, _, csDoc, err := ResolveSpec("zh-context-speed")
	if err != nil {
		t.Fatal(err)
	}
	if !IsContextSpeedBundle(csDoc, "zh-context-speed") {
		t.Fatalf("expected zh-context-speed to be context-speed bundle")
	}
	if IsContextSpeedBundle(doc, "zh-core") {
		t.Fatalf("expected zh-core not to be context-speed bundle")
	}
	caseOnly := map[string]any{
		"bundle_id": "custom-cs",
		"cases":     []any{map[string]any{"case_id": "context-speed-64k"}},
	}
	if !IsContextSpeedBundle(caseOnly, "") {
		t.Fatalf("expected case_id context-speed-64k to match IsContextSpeedBundle")
	}
}

func TestContentHashStripsReviewRecords(t *testing.T) {
	raw, err := BundleBytes("zh-smoke")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ValidateBundleBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	h1, err := ContentHash(doc)
	if err != nil {
		t.Fatal(err)
	}
	doc["review_records"] = []any{
		map[string]any{
			"reviewer":       "auditor",
			"reviewed_at":    "2026-10-01T00:00:00Z",
			"content_sha256": h1,
			"conclusion":     "approved",
		},
	}
	h2, err := ContentHash(doc)
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Fatalf("ContentHash changed with review_records: %s != %s", h1, h2)
	}
}

func TestVerifyRejectsUnregisteredFilesInCwdBenchmarks(t *testing.T) {
	tmp := t.TempDir()
	bundlesDir := filepath.Join(tmp, "benchmarks", "bundles")
	if err := os.MkdirAll(bundlesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundlesDir, "stray-bundle.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(tmp)
	_, err := Verify("")
	var ce *ContractError
	if !errors.As(err, &ce) || ce.Field != "bundles.catalog" || !strings.Contains(ce.Reason, "bundles/stray-bundle.json") {
		t.Fatalf("Verify(\"\") with unregistered file = %v, want bundles.catalog ContractError", err)
	}
}

func TestVerifyFilesystemEdgeCases(t *testing.T) {
	// Nonexistent target returns OS error (not ContractError), matching Python exit 4 io_error.
	_, err := Verify(filepath.Join(t.TempDir(), "does-not-exist.json"))
	if err == nil || isContractError(err) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Verify(nonexistent) = %v, want os.ErrNotExist (non-ContractError)", err)
	}

	// Empty directory returns ContractError.
	_, err = Verify(t.TempDir())
	var ce *ContractError
	if !errors.As(err, &ce) || ce.Field != "bundles.verify" {
		t.Fatalf("Verify(emptyDir) = %v, want bundles.verify ContractError", err)
	}

	// Invalid UTF-8 file returns ContractError.
	badUTF8 := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badUTF8, []byte{0xff, 0xfe, 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Verify(badUTF8)
	if !isContractError(err) {
		t.Fatalf("Verify(badUTF8) = %v, want *ContractError", err)
	}
}

func isContractError(err error) bool {
	var ce *ContractError
	return errors.As(err, &ce)
}
