package inferyard

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed testdata/studio-report.json
var studioReportFixture []byte

func studioDocument(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func studioRun(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	runs, ok := doc["runs"].([]any)
	if !ok || len(runs) == 0 {
		t.Fatal("fixture has no runs")
	}
	run, ok := runs[0].(map[string]any)
	if !ok {
		t.Fatal("fixture run is not an object")
	}
	return run
}

func studioBytes(t *testing.T, doc any) []byte {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestParseStudioReportRejectsInvariantViolations(t *testing.T) {
	dash := func(doc map[string]any) map[string]any { return studioRun(t, doc)["dashboard"].(map[string]any) }
	cases := map[string]func(map[string]any){
		"duplicate run": func(d map[string]any) { d["runs"] = append(d["runs"].([]any), studioRun(t, d)) },
		"completion above denominator": func(d map[string]any) {
			studioRun(t, d)["summary"].(map[string]any)["completion_rate"].(map[string]any)["numerator"] = 4
		},
		"quality not the category sum":      func(d map[string]any) { dash(d)["quality"].(map[string]any)["numerator"] = 2 },
		"quality reason with complete":      func(d map[string]any) { dash(d)["quality"].(map[string]any)["complete"] = true },
		"incomplete quality without reason": func(d map[string]any) { dash(d)["quality"].(map[string]any)["reason"] = nil },
		"latency counts skip a request":     func(d map[string]any) { dash(d)["latency"].(map[string]any)["excluded"] = 0 },
		"p95 below twenty samples":          func(d map[string]any) { dash(d)["latency"].(map[string]any)["p95"] = 1000 },
		"unordered latency":                 func(d map[string]any) { dash(d)["latency"].(map[string]any)["min"] = 5000 },
		"empty latency with quantiles": func(d map[string]any) {
			l := dash(d)["latency"].(map[string]any)
			l["sample_count"], l["excluded"], l["min"], l["p50"], l["max"] = 0, 3, 842, 842, 1204
		},
		"missing memory without reason": func(d map[string]any) { dash(d)["sampled_peak_rss_reason"] = nil },
		"present memory with reason":    func(d map[string]any) { dash(d)["sampled_peak_rss_bytes"] = json.Number("1024") },
		"present gpu memory with reason": func(d map[string]any) {
			dash(d)["sampled_peak_gpu_memory_bytes"] = json.Number("1024")
			dash(d)["sampled_peak_gpu_memory_reason"] = "resource_samples_missing"
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			doc := studioDocument(t, studioReportFixture)
			mutate(doc)
			if _, err := ParseStudioReport(studioBytes(t, doc)); err == nil {
				t.Fatal("invariant violation accepted")
			}
		})
	}
}

func TestStudioReportParserMatchesExportedSchema(t *testing.T) {
	schema := compileStudioSchema(t)
	withSections := studioDocumentWithSections(t)
	samples := map[string]json.RawMessage{"valid fixture": studioReportFixture, "valid optional sections": withSections}
	dashPath := func(keys ...string) []string { return append([]string{"runs", "0", "dashboard"}, keys...) }
	for _, probe := range []struct {
		name     string
		path     []string
		value    json.RawMessage
		sections bool
	}{
		{"unknown run field", []string{"runs", "0", "extra"}, json.RawMessage("1"), false},
		{"missing facets", []string{"runs", "0", "facets"}, nil, false},
		{"null model", []string{"runs", "0", "model"}, json.RawMessage("null"), false},
		{"bool threads", []string{"runs", "0", "threads"}, json.RawMessage("true"), false},
		{"zero context_size", []string{"runs", "0", "context_size"}, json.RawMessage("0"), true},
		{"bool context_size", []string{"runs", "0", "context_size"}, json.RawMessage("true"), true},
		{"null context_size", []string{"runs", "0", "context_size"}, json.RawMessage("null"), true},
		{"empty engine family", []string{"runs", "0", "profile", "engine", "family"}, json.RawMessage(`""`), true},
		{"null engine family", []string{"runs", "0", "profile", "engine", "family"}, json.RawMessage("null"), true},
		{"bad backend", []string{"runs", "0", "profile", "engine", "backend"}, json.RawMessage(`"gpu"`), false},
		{"bad state", []string{"runs", "0", "requests", "0", "state"}, json.RawMessage(`"unknown"`), false},
		{"unknown root field", []string{"extra"}, json.RawMessage("1"), false},
		{"gpu memory peak", dashPath("sampled_peak_gpu_memory_bytes"), json.RawMessage("6442450944"), false},
		{"gpu memory reason", dashPath("sampled_peak_gpu_memory_reason"), json.RawMessage(`"resource_samples_missing"`), false},
		{"string gpu memory peak", dashPath("sampled_peak_gpu_memory_bytes"), json.RawMessage(`"1"`), false},
		{"unknown throughput field", dashPath("throughput", "excluded_count"), json.RawMessage("0"), true},
		{"missing throughput reason", dashPath("throughput", "goodput_per_second_reason"), nil, true},
		{"decode speed without reason", dashPath("throughput", "decode_tokens_per_second_reason"), nil, true},
		{"null throughput section", dashPath("throughput"), json.RawMessage("null"), false},
		{"unknown interval field", dashPath("output_block_intervals", "excluded_interval_count"), json.RawMessage("0"), true},
		{"fractional interval count", dashPath("output_block_intervals", "interval_count"), json.RawMessage("1.5"), true},
		{"empty svg outputs", []string{"runs", "0", "svg_outputs"}, json.RawMessage("[]"), false},
		{"null svg outputs", []string{"runs", "0", "svg_outputs"}, json.RawMessage("null"), false},
		{"bad svg status", []string{"runs", "0", "svg_outputs", "0", "status"}, json.RawMessage(`"pending"`), true},
		{"unknown svg field", []string{"runs", "0", "svg_outputs", "0", "extra"}, json.RawMessage("1"), true},
		{"ok svg null payload", []string{"runs", "0", "svg_outputs", "0", "svg"}, json.RawMessage("null"), true},
		{"not_found svg nonzero bytes", []string{"runs", "0", "svg_outputs", "0"}, json.RawMessage(`{"case_id":"svg-pelican-01","prompt":"p","status":"not_found","svg":null,"bytes":1}`), true},
		{"too_large svg within limit", []string{"runs", "0", "svg_outputs", "0"}, json.RawMessage(`{"case_id":"svg-pelican-01","prompt":"p","status":"too_large","svg":null,"bytes":1}`), true},
	} {
		base := studioReportFixture
		if probe.sections {
			base = withSections
		}
		samples[probe.name] = studioPatch(t, base, probe.path, probe.value)
	}
	for name, raw := range samples {
		t.Run(name, func(t *testing.T) {
			schemaErr := schema.Validate(studioDocument(t, raw))
			_, parseErr := ParseStudioReport(raw)
			if (schemaErr == nil) != (parseErr == nil) {
				t.Fatalf("schema err=%v parser err=%v", schemaErr, parseErr)
			}
		})
	}
}

func compileStudioSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	raw, err := os.ReadFile("../../../schemas/studio_report.schema.json")
	if os.IsNotExist(err) {
		if os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatalf("CI precondition missing: repository schema not available (%v)", err)
		}
		t.Skip("repository schema not available")
	}
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("studio_report.schema.json", doc); err != nil {
		t.Fatal(err)
	}
	compiled, err := compiler.Compile("studio_report.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}

func studioPatch(t *testing.T, raw json.RawMessage, path []string, value json.RawMessage) json.RawMessage {
	t.Helper()
	var rewrite func(json.RawMessage, []string) json.RawMessage
	rewrite = func(cur json.RawMessage, p []string) json.RawMessage {
		if len(p) == 0 {
			return value
		}
		if idx, err := strconv.Atoi(p[0]); err == nil {
			var items []json.RawMessage
			if err := json.Unmarshal(cur, &items); err != nil || idx < 0 || idx >= len(items) {
				t.Fatalf("studio fixture array error idx=%d err=%v", idx, err)
			}
			items[idx] = rewrite(items[idx], p[1:])
			return studioBytes(t, items)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(cur, &obj); err != nil {
			t.Fatalf("decode studio fixture object: %v", err)
		}
		if child := rewrite(obj[p[0]], p[1:]); child == nil {
			delete(obj, p[0])
		} else {
			obj[p[0]] = child
		}
		return studioBytes(t, obj)
	}
	patched := rewrite(raw, path)
	if patched == nil {
		t.Fatal("studio fixture root cannot be deleted")
	}
	return patched
}

func studioDocumentWithSections(t *testing.T) json.RawMessage {
	t.Helper()
	svg := `<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`
	encodedSVG, _ := json.Marshal(svg)
	raw := studioPatch(t, studioReportFixture, []string{"runs", "0", "dashboard", "throughput"}, json.RawMessage(`{"requests_per_second":0.25,"requests_per_second_reason":null,"output_tokens_per_second":12.5,"output_tokens_per_second_reason":null,"goodput_per_second":0,"goodput_per_second_reason":null,"decode_tokens_per_second":31.9,"decode_tokens_per_second_reason":null}`))
	raw = studioPatch(t, raw, []string{"runs", "0", "dashboard", "output_block_intervals"}, json.RawMessage(`{"interval_count":25,"request_count":3,"min":0,"p50":120.5,"p95":400,"p95_reason":null,"max":900.25,"reason":null}`))
	raw = studioPatch(t, raw, []string{"runs", "0", "context_size"}, json.RawMessage("8192"))
	raw = studioPatch(t, raw, []string{"runs", "0", "profile", "engine", "family"}, json.RawMessage(`"mlx-lm"`))
	return studioPatch(t, raw, []string{"runs", "0", "svg_outputs"}, studioBytes(t, []map[string]any{{
		"case_id": "svg-pelican-01", "prompt": "Generate an animated SVG of a pelican riding a bicycle",
		"status": "ok", "svg": json.RawMessage(encodedSVG), "bytes": len(svg),
	}}))
}

func TestParseAssetScanEngineMetadata(t *testing.T) {
	scan, err := ParseAssetScan([]byte(`{"definition":"asset-scan.v1","models":[],"model_requests_sent":0,"engines":[{` +
		`"path":"/opt/engines/llama-cpp-b8508/llama-server","receipt":"/opt/engines/llama-cpp-b8508/engine-prepare.json",` +
		`"family":"llama-cpp","version":"b8508","distribution":"b8508-cuda","install_mode":"binary","managed":true,"deletable":true,"modified_ns":1764400000000000000}]}`))
	if err != nil || len(scan.Engines) != 1 {
		t.Fatalf("ParseAssetScan = %+v, %v", scan, err)
	}
	eng := scan.Engines[0]
	if eng.Family != "llama-cpp" || eng.Version != "b8508" || eng.Distribution != "b8508-cuda" || eng.InstallMode != "binary" ||
		eng.Managed == nil || !*eng.Managed || eng.Deletable == nil || !*eng.Deletable {
		t.Fatalf("unexpected engine metadata: %+v", eng)
	}
}

func TestParseAssetScanEngineBackwardCompatible(t *testing.T) {
	scan, err := ParseAssetScan([]byte(`{"definition":"asset-scan.v1","models":[],"model_requests_sent":0,"engines":[{"path":"/usr/local/bin/llama-server","receipt":null,"modified_ns":123}]}`))
	if err != nil || len(scan.Engines) != 1 || scan.Engines[0].Managed != nil {
		t.Fatalf("unexpected legacy engine decode: %+v, %v", scan, err)
	}
}

func TestParseAssetScanModelDeletable(t *testing.T) {
	scan, err := ParseAssetScan([]byte(`{"definition":"asset-scan.v1","engines":[],"model_requests_sent":0,"models":[` +
		`{"path":"C:\\old\\models\\a.gguf","format":"gguf","available":true,"deletable":true},` +
		`{"path":"E:\\linked\\b.gguf","format":"gguf","available":true,"deletable":false},` +
		`{"path":"D:\\AI\\models\\c.gguf","format":"gguf","available":true}]}`))
	if err != nil || len(scan.Models) != 3 {
		t.Fatalf("ParseAssetScan = %+v, %v", scan, err)
	}
	if m := scan.Models; m[0].Deletable == nil || !*m[0].Deletable || m[1].Deletable == nil || *m[1].Deletable || m[2].Deletable != nil {
		t.Fatalf("unexpected deletable values: %+v", m)
	}
	if _, err := ParseAssetScan([]byte(`{"definition":"asset-scan.v1","engines":[],"model_requests_sent":0,"models":[{"path":"/m/a.gguf","format":"gguf","available":true,"deletable":null}]}`)); err == nil {
		t.Fatal("null deletable accepted")
	}
}

func TestCandidateDescriptionAcceptsLocalStrataHighBudgetAndContext(t *testing.T) {
	hash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	raw := studioBytes(t, map[string]any{
		"schema_version": 3, "definition": "local-engine-description.v2", "family": "strata",
		"launch": map[string]any{
			"kind": "direct_process", "argv": []string{"/strata/python", "/strata/server.py"},
			"working_directory": "/strata", "environment": map[string]string{}, "ownership": "operator",
		},
		"assets": map[string]any{
			"installation": map[string]any{"path": "/candidate/installation.json", "sha256": hash, "declaration_sha256": hash},
			"model":        map[string]any{"path": "/models/Qwen4.strata", "kind": "strata"},
			"template":     map[string]any{"path": "/candidate/chat-template.jinja", "sha256": hash},
		},
		"generation": map[string]any{"temperature": 0, "max_tokens": 32512, "reasoning_mode": "on"},
		"conditions": map[string]any{"context_size": 131072},
		"endpoint":   map[string]any{"url": "http://127.0.0.1:48857", "server_pid": 1, "process_start_ticks": 1},
		"safety":     map[string]any{"interval_seconds": 1, "check_environment": false},
		"bound":      false, "effective_parameters": nil, "effective_template": nil,
		"effective_unknown_reason": "requires_live_engine_observation", "model_requests_sent": 0,
	})
	parsed, err := ParseCandidateDescriptionDetails(raw)
	if err != nil || parsed.Assets.Model.Kind != "strata" || parsed.Generation.MaxTokens != 32512 {
		t.Fatalf("high-budget strata candidate rejected/altered: %+v err=%v", parsed, err)
	}
}

func TestParseEngineDetectAcceptsCompleteStrataCandidate(t *testing.T) {
	parsed, err := ParseEngineDetect([]byte(`{"definition":"local-engine-detect.v1","model_requests_sent":0,"candidates":[{` +
		`"family":"strata","executable":"/opt/strata/terminal/0.1.74/python/bin/python","working_directory":"/opt/strata",` +
		`"runtime_roots":["/opt/strata/terminal/0.1.74"],"data_dir":"/opt/strata/Strata-data",` +
		`"version":"0.1.74","model_configs":["/opt/strata/install/strata-qwen4-35b-a3b-compact.json"],"label":"strata · 0.1.74"}]}`))
	if err != nil || len(parsed.Candidates) != 1 || parsed.Candidates[0].Family != StrataFamily || len(parsed.Candidates[0].ModelConfigs) != 1 {
		t.Fatalf("unexpected Strata detection result: %+v err=%v", parsed, err)
	}
}

func TestParseEngineDetectAndServePlanSupportOMLXAndRejectLMStudio(t *testing.T) {
	parsed, err := ParseEngineDetect([]byte(`{"definition":"local-engine-detect.v1","model_requests_sent":0,"candidates":[{` +
		`"family":"omlx","executable":"/Users/dev/.venvs/omlx/bin/omlx","working_directory":"/Users/dev/.venvs/omlx",` +
		`"runtime_roots":["/Users/dev/.venvs/omlx"],"label":"oMLX"}]}`))
	if err != nil || len(parsed.Candidates) != 1 || parsed.Candidates[0].Family != "omlx" {
		t.Fatalf("expected oMLX detect candidate, got %+v err=%v", parsed, err)
	}
	if _, err := ParseEngineDetect([]byte(`{"definition":"local-engine-detect.v1","model_requests_sent":0,"candidates":[{` +
		`"family":"lmstudio","executable":"/usr/local/bin/lms","working_directory":"/usr/local/bin",` +
		`"runtime_roots":["/usr/local/bin"],"label":"LM Studio"}]}`)); err == nil {
		t.Fatal("expected lmstudio detect candidate to be rejected")
	}
	plan, err := ParseServePlan([]byte(`{"schema_version":3,"argv":["/Users/dev/.venvs/omlx/bin/omlx","serve","--model-dir","/models/qwen"],` +
		`"environment":{},"working_directory":"/Users/dev/.venvs/omlx","endpoint":"http://127.0.0.1:8000",` +
		`"model_path":"/models/qwen","model_kind":"directory","context_size":8192,"family":"omlx","adapter":"local_openai_v1","local":true}`))
	if err != nil || plan.Family != "omlx" {
		t.Fatalf("expected oMLX serve plan to parse, got %+v err=%v", plan, err)
	}
}
