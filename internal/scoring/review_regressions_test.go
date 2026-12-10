package scoring

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/embedded"
)

func TestReviewRegressionsFloatOrderASCIIStructuredAndSVG(t *testing.T) {
	rawBundle, err := fs.ReadFile(embedded.BenchmarksFS(), "benchmarks/bundles/zh-core.json")
	if err != nil {
		t.Fatal(err)
	}
	ctx := NewContext()
	bundleDoc, err := ctx.PrepareBundleBytes(rawBundle)
	if err != nil {
		t.Fatal(err)
	}
	policy := mapField(bundleDoc, "answer_policy")

	// 1. JSON float rounding (6.5000000000000001 -> pass) and overflow (1e309 -> json_parse_ok=false).
	var ext02Raw []byte
	var rawTop struct {
		Cases []json.RawMessage `json:"cases"`
	}
	if err := json.Unmarshal(rawBundle, &rawTop); err != nil {
		t.Fatal(err)
	}
	for _, rc := range rawTop.Cases {
		if strings.Contains(string(rc), `"case_id": "extraction-02"`) || strings.Contains(string(rc), `"case_id":"extraction-02"`) {
			ext02Raw = rc
			break
		}
	}
	if len(ext02Raw) == 0 {
		t.Fatal("extraction-02 not found in zh-core.json")
	}
	var ext02Meta struct {
		ReferenceAnswer string `json:"reference_answer"`
	}
	if err := json.Unmarshal(ext02Raw, &ext02Meta); err != nil {
		t.Fatal(err)
	}
	ansNear := strings.Replace(ext02Meta.ReferenceAnswer, "6.5", "6.5000000000000001", 1)
	resNear, err := ScoreCaseBytes(ext02Raw, ansNear, policy, ScorerVersion, "")
	if err != nil {
		t.Fatalf("ScoreCaseBytes near float: %v", err)
	}
	if resNear["quality_state"] != "pass" {
		t.Errorf("extraction-02 6.5000000000000001 quality_state = %v, want pass", resNear["quality_state"])
	}
	// Verify ScoreCaseBytes preserves declaration order identical to PrepareBundleBytes (/product_name first).
	resRefOneShot, err := ScoreCaseBytes(ext02Raw, ext02Meta.ReferenceAnswer, policy, ScorerVersion, "")
	if err != nil {
		t.Fatal(err)
	}
	resRefBundle, err := ctx.Score("extraction-02", ext02Meta.ReferenceAnswer, policy, ScorerVersion, "")
	if err != nil {
		t.Fatal(err)
	}
	b1, _ := canonicaljson.MarshalCompact(resRefOneShot)
	b2, _ := canonicaljson.MarshalCompact(resRefBundle)
	if string(b1) != string(b2) {
		t.Errorf("ScoreCaseBytes differs from PrepareBundleBytes:\n  oneshot: %s\n  bundle:  %s", b1, b2)
	}
	ansOverflow := strings.Replace(ext02Meta.ReferenceAnswer, "6.5", "1e309", 1)
	resOverflow, err := ctx.Score("extraction-02", ansOverflow, policy, ScorerVersion, "")
	if err != nil {
		t.Fatalf("Score overflow float: %v", err)
	}
	if resOverflow["json_parse_ok"] != false {
		t.Errorf("extraction-02 1e309 json_parse_ok = %v, want false", resOverflow["json_parse_ok"])
	}

	// 2. Python (?a) ASCII regex flag must compile and match ASCII-only classes.
	asciiRe, err := CompilePythonRegex(`(?a)^\w+$`)
	if err != nil {
		t.Fatalf("CompilePythonRegex((?a)^\\w+$) failed: %v", err)
	}
	if ok, _ := asciiRe.MatchString("abc_1"); !ok {
		t.Error("(?a)^\\w+$ should match abc_1")
	}
	if ok, _ := asciiRe.MatchString("中文"); ok {
		t.Error("(?a)^\\w+$ must not match 中文")
	}
	asciiIC, err := CompilePythonRegex(`(?ai)^api$`)
	if err != nil {
		t.Fatalf("CompilePythonRegex((?ai)^api$) failed: %v", err)
	}
	if ok, _ := asciiIC.MatchString("apı"); ok {
		t.Error("(?ai)^api$ must not match Unicode dotless-i apı")
	}

	// 3. Structured case referencing missing pointer path in rules.fields must fail Prepare.
	badStructured := map[string]any{
		"case_id":  "structured-bad",
		"category": "structured",
		"rules": map[string]any{
			"json_schema":    map[string]any{"type": "object"},
			"expected":       map[string]any{"present": "ok"},
			"fields":         []any{"/missing"},
			"array_matching": "ordered",
		},
	}
	if err := NewContext().Prepare([]map[string]any{badStructured}); err == nil {
		t.Error("Prepare accepted structured case with absent rules.fields path /missing")
	}

	// 4. SVG validation rejects multiple root elements and unbound XML namespace prefixes.
	for _, bad := range []string{
		"```svg\n<svg/><svg/>\n```",
		"```svg\n<svg><use xlink:href=\"#a\"/></svg>\n```",
	} {
		if got := InspectSVGContent(bad); got.Status != "malformed" {
			t.Errorf("InspectSVGContent(%q) = %q, want malformed", bad, got.Status)
		}
	}
	goodNS := "```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\" xmlns:xlink=\"http://www.w3.org/1999/xlink\"><use xlink:href=\"#a\"/></svg>\n```"
	if got := InspectSVGContent(goodNS); got.Status != "ok" {
		t.Errorf("InspectSVGContent(valid xlink ns) = %q, want ok", got.Status)
	}
}
