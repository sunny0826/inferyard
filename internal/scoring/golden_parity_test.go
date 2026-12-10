package scoring

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/schemas"
	"inferyard/internal/embedded"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func runPythonCLI(t *testing.T, script string, stdin []byte) []byte {
	t.Helper()
	root := repoRoot(t)
	cliDir := filepath.Join(root, "cli")
	var pyExe string
	for _, cand := range []string{
		filepath.Join(cliDir, ".venv", "bin", "python"),
		filepath.Join(cliDir, ".venv", "Scripts", "python.exe"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			pyExe = cand
			break
		}
	}
	var cmd *exec.Cmd
	if pyExe != "" {
		cmd = exec.Command(pyExe, "-B", "-c", script)
	} else {
		cmd = exec.Command("uv", "run", "--frozen", "--directory", cliDir, "python", "-B", "-c", script)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"), "INFERYARD_REPO_ROOT="+root)
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python parity helper failed: %v\nstderr:\n%s", err, stderr.String())
	}
	return stdout.Bytes()
}

func TestRegexCompatAllBundlePatternsAndDotlessI(t *testing.T) {
	entries, err := fs.Glob(embedded.BenchmarksFS(), "benchmarks/bundles/*.json")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(entries)
	totalPatterns := 0
	for _, entry := range entries {
		raw, err := fs.ReadFile(embedded.BenchmarksFS(), entry)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := canonicaljson.ParseStrict(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", entry, err)
		}
		doc := parsed.(map[string]any)
		for _, rawCase := range doc["cases"].([]any) {
			c := rawCase.(map[string]any)
			rules := mapField(c, "rules")
			for _, key := range []string{"regex_matches", "regex_forbidden"} {
				for _, pat := range stringSliceField(rules, key) {
					totalPatterns++
					if _, err := CompilePythonRegex(pat); err != nil {
						t.Errorf("%s case %s %s failed to compile %q: %v", entry, c["case_id"], key, pat, err)
					}
				}
			}
		}
	}
	if totalPatterns < 64 {
		t.Fatalf("expected >= 64 bundle regex patterns, got %d", totalPatterns)
	}

	// Explicitly verify Round-2 dotless-i anti-example (instruction-16 pattern).
	re, err := CompilePythonRegex(`(?i)(?<![A-Za-z])api`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"apı", true},
		{"APİ", true},
		{"ıapi", false},
		{"xapi", false},
		{"中文API接口", true},
	} {
		got, err := re.MatchString(tc.text)
		if err != nil {
			t.Fatalf("match %q: %v", tc.text, err)
		}
		if got != tc.want {
			t.Errorf("(?i)(?<![A-Za-z])api on %q = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestExactDecimalFormattingParity(t *testing.T) {
	cases := [][2]string{
		{"12", "12"},
		{"+12.30", "12.30"},
		{"-0", "-0"},
		{"-0.0", "-0.0"},
		{"0012.30", "12.30"},
		{".5", "0.5"},
		{"12.", "12"},
		{"1e5", "1E+5"},
		{"1e-6", "0.000001"},
		{"1e-7", "1E-7"},
		{"1.2e-6", "0.0000012"},
		{"1.20e-6", "0.00000120"},
		{"1.2e-7", "1.2E-7"},
		{"100e-7", "0.0000100"},
		{"0.0000001", "1E-7"},
		{"0.000001", "0.000001"},
		{"0e-7", "0E-7"},
		{"0e-6", "0.000000"},
		{"0e5", "0E+5"},
		{"12345678901234567890", "12345678901234567890"},
	}
	for _, tc := range cases {
		d, err := ParseExactDecimal(tc[0])
		if err != nil {
			t.Fatalf("ParseExactDecimal(%q): %v", tc[0], err)
		}
		if got := d.String(); got != tc[1] {
			t.Errorf("Decimal(%q).String() = %q, want %q", tc[0], got, tc[1])
		}
	}
}

func TestGoldenCrossLanguageBundlesEvidenceSchemasAndScorers(t *testing.T) {
	// 1. Verify all 10 exported schemas match cli/schemas byte-for-byte.
	stale, err := schemas.Export(filepath.Join(repoRoot(t), "cli", "schemas"), true)
	if err != nil || len(stale) > 0 {
		t.Fatalf("schema parity mismatch: stale=%v err=%v", stale, err)
	}

	// 2. Verify all 4 bundles (content_hash + json_bytes hash) and all 38 evidence files against Python.
	const pyCheckFiles = `
import json, os, pathlib, sys
from inferyard.contracts.bundle import content_hash
from inferyard.contracts.json_digest import digest

root = pathlib.Path(os.environ["INFERYARD_REPO_ROOT"])
out = {"bundles": {}, "evidence": {}}
for p in sorted((root / "benchmarks/bundles").glob("*.json")):
    doc = json.loads(p.read_text(encoding="utf-8"))
    no_rev = {k: v for k, v in doc.items() if k != "review_records"}
    out["bundles"][p.name] = {
        "content_hash": content_hash(doc),
        "doc_digest": digest(no_rev, newline=True),
    }
for p in sorted((root / "models/evidence").glob("*.json")):
    doc = json.loads(p.read_text(encoding="utf-8"))
    out["evidence"][p.name] = digest(doc, newline=True)
sys.stdout.write(json.dumps(out))
`
	rawRef := runPythonCLI(t, pyCheckFiles, nil)
	var ref struct {
		Bundles map[string]struct {
			ContentHash string `json:"content_hash"`
			DocDigest   string `json:"doc_digest"`
		} `json:"bundles"`
		Evidence map[string]string `json:"evidence"`
	}
	if err := json.Unmarshal(rawRef, &ref); err != nil {
		t.Fatal(err)
	}
	for name, want := range ref.Bundles {
		raw, err := fs.ReadFile(embedded.BenchmarksFS(), "benchmarks/bundles/"+name)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := canonicaljson.ParseStrict(raw)
		if err != nil {
			t.Fatal(err)
		}
		doc := parsed.(map[string]any)
		noRev := map[string]any{}
		for k, v := range doc {
			if k != "review_records" {
				noRev[k] = v
			}
		}
		gotContent, err := canonicaljson.Digest(noRev, false)
		if err != nil {
			t.Fatal(err)
		}
		gotDoc, err := canonicaljson.Digest(noRev, true)
		if err != nil {
			t.Fatal(err)
		}
		if gotContent != want.ContentHash {
			t.Errorf("bundle %s content_hash = %s, want %s", name, gotContent, want.ContentHash)
		}
		if gotDoc != want.DocDigest {
			t.Errorf("bundle %s doc_digest = %s, want %s", name, gotDoc, want.DocDigest)
		}
	}
	embeddedEvidence, err := fs.Glob(embedded.ModelsFS(), "models/evidence/*.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(ref.Evidence) == 0 || len(embeddedEvidence) != len(ref.Evidence) {
		t.Fatalf("evidence set mismatch: embedded=%d python=%d", len(embeddedEvidence), len(ref.Evidence))
	}
	for name, wantDigest := range ref.Evidence {
		raw, err := fs.ReadFile(embedded.ModelsFS(), "models/evidence/"+name)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := canonicaljson.ParseStrict(raw)
		if err != nil {
			t.Fatalf("parse evidence %s: %v", name, err)
		}
		gotDigest, err := canonicaljson.Digest(parsed, true)
		if err != nil {
			t.Fatal(err)
		}
		if gotDigest != wantDigest {
			t.Errorf("evidence %s canonical digest = %s, want %s", name, gotDigest, wantDigest)
		}
	}

	// 3. Full cross-language scorer parity across zh-core (120 cases) + zh-smoke (24 cases)
	//    + divergent/adversarial answers across ALL THREE versions (phase2.v1, phase2.v2, phase2.v3).
	type scoreProbe struct {
		Bundle       string `json:"bundle"`
		CaseID       string `json:"case_id"`
		Answer       string `json:"answer"`
		Version      string `json:"version"`
		FinishReason string `json:"finish_reason"`
	}
	var probes []scoreProbe
	bundlesData := map[string]map[string]any{}
	contexts := map[string]*Context{}
	for _, bname := range []string{"zh-core.json", "zh-smoke.json"} {
		raw, err := fs.ReadFile(embedded.BenchmarksFS(), "benchmarks/bundles/"+bname)
		if err != nil {
			t.Fatal(err)
		}
		ctx := NewContext()
		doc, err := ctx.PrepareBundleBytes(raw)
		if err != nil {
			t.Fatalf("PrepareBundleBytes %s: %v", bname, err)
		}
		bundlesData[bname] = doc
		for _, rc := range doc["cases"].([]any) {
			c := rc.(map[string]any)
			cid := stringField(c, "case_id")
			refAns := stringField(c, "reference_answer")
			for _, ver := range SupportedVersions {
				probes = append(probes, scoreProbe{Bundle: bname, CaseID: cid, Answer: refAns, Version: ver})
			}
		}
		contexts[bname] = ctx
	}
	// Add explicit divergence and adversarial edge cases (including Round-2 instruction-17 & instruction-16).
	adversarial := []scoreProbe{
		{Bundle: "zh-core.json", CaseID: "instruction-17", Answer: "  1. 第一步\n  2. 第二步\n  3. 第三步\n", Version: LegacyVersion},
		{Bundle: "zh-core.json", CaseID: "instruction-17", Answer: "  1. 第一步\n  2. 第二步\n  3. 第三步\n", Version: RevisionVersion},
		{Bundle: "zh-core.json", CaseID: "instruction-17", Answer: "  1. 第一步\n  2. 第二步\n  3. 第三步\n", Version: ScorerVersion},
		{Bundle: "zh-core.json", CaseID: "instruction-16", Answer: "apı 文档", Version: ScorerVersion},
		{Bundle: "zh-core.json", CaseID: "instruction-16", Answer: "ıapi 文档", Version: ScorerVersion},
		{Bundle: "zh-core.json", CaseID: "math-01", Answer: "+12.30 元。", Version: LegacyVersion},
		{Bundle: "zh-core.json", CaseID: "math-01", Answer: "1e-7", Version: RevisionVersion},
		{Bundle: "zh-core.json", CaseID: "math-01", Answer: "not-a-number", Version: ScorerVersion, FinishReason: "length"},
		{Bundle: "zh-core.json", CaseID: "structured-01", Answer: `{"bad": 1}`, Version: ScorerVersion},
		{Bundle: "zh-core.json", CaseID: "qa-01", Answer: "**错误答案**。", Version: ScorerVersion},
		{Bundle: "zh-core.json", CaseID: "classification-01", Answer: "「错误」", Version: ScorerVersion},
	}
	probes = append(probes, adversarial...)

	reqBytes, err := json.Marshal(probes)
	if err != nil {
		t.Fatal(err)
	}
	const pyScoreBatch = `
import json, os, pathlib, sys
from inferyard.analysis.scoring import ScoringContext
from inferyard.contracts.validation import json_bytes

root = pathlib.Path(os.environ["INFERYARD_REPO_ROOT"])
probes = json.loads(sys.stdin.read())
bundles = {}
ctxs = {}
for name in ("zh-core.json", "zh-smoke.json"):
    doc = json.loads((root / "benchmarks/bundles" / name).read_text(encoding="utf-8"))
    bundles[name] = doc
    ctx = ScoringContext()
    ctx.prepare(doc["cases"])
    ctxs[name] = ctx

out = []
for p in probes:
    fr = p["finish_reason"] or None
    res = ctxs[p["bundle"]].score(
        p["case_id"], p["answer"], bundles[p["bundle"]]["answer_policy"], p["version"], finish_reason=fr
    )
    out.append(json_bytes(res).decode("utf-8"))
sys.stdout.write(json.dumps(out))
`
	pyRaw := runPythonCLI(t, pyScoreBatch, reqBytes)
	var pyResults []string
	if err := json.Unmarshal(pyRaw, &pyResults); err != nil {
		t.Fatal(err)
	}
	if len(pyResults) != len(probes) {
		t.Fatalf("result count mismatch: got %d, want %d", len(pyResults), len(probes))
	}
	for i, p := range probes {
		policy := mapField(bundlesData[p.Bundle], "answer_policy")
		gotMap, err := contexts[p.Bundle].Score(p.CaseID, p.Answer, policy, p.Version, p.FinishReason)
		if err != nil {
			t.Fatalf("Go Score(%+v): %v", p, err)
		}
		gotBytes, err := canonicaljson.MarshalCompact(gotMap)
		if err != nil {
			t.Fatalf("MarshalCompact(%+v): %v", p, err)
		}
		if string(gotBytes) != pyResults[i] {
			t.Fatalf("parity mismatch for %+v:\nGO: %s\nPY: %s", p, string(gotBytes), pyResults[i])
		}
	}
}

func TestSVGInspectionParityWithPython(t *testing.T) {
	samples := []string{
		"",
		"no svg here",
		"<think><svg></svg></think>\n```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\"><circle r=\"5\"/></svg>\n```",
		"Here is your diagram:\n<?xml version=\"1.0\"?>\n<!-- bad -- comment --->\n<svg width=\"10\" height=\"10\"><rect/></svg>\ntrailing text",
		"<!DOCTYPE svg><svg></svg>",
		"<div><span><svg></svg></span></div>",
		"<svg><unclosed></svg>",
		"<html xmlns=\"http://www.w3.org/1999/xhtml\"><svg/></html>",
	}
	reqBytes, _ := json.Marshal(samples)
	const pySVG = `
import json, sys
from inferyard.reporting.svg_extract import inspect_svg_content
samples = json.loads(sys.stdin.read())
sys.stdout.write(json.dumps([inspect_svg_content(s) for s in samples]))
`
	raw := runPythonCLI(t, pySVG, reqBytes)
	var want []struct {
		Status string  `json:"status"`
		SVG    *string `json:"svg"`
		Bytes  int     `json:"bytes"`
	}
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	for i, s := range samples {
		got := InspectSVGContent(s)
		w := want[i]
		if got.Status != w.Status || got.Bytes != w.Bytes || (got.SVG == nil) != (w.SVG == nil) || (got.SVG != nil && *got.SVG != *w.SVG) {
			t.Errorf("SVG sample[%d] mismatch:\n  got:  %+v\n  want: %+v", i, got, w)
		}
	}
	// Verify >512KB rejection matches Python.
	big := "<svg>" + strings.Repeat("a", MaxSVGBytes) + "</svg>"
	if got := InspectSVGContent(big); got.Status != "too_large" {
		t.Errorf("oversized SVG status = %q, want too_large", got.Status)
	}
}
