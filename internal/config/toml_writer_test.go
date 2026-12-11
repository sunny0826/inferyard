package config

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func sampleLocalCandidateDoc() map[string]any {
	h := strings.Repeat("a", 64)
	return map[string]any{
		"schema_version": int64(3), "definition": LocalConfigDefinition,
		"device": map[string]any{"id": "LAB-MACOS-001", "client_position": "same_host_native"},
		"bundle": map[string]any{"path": "/tmp/core.json", "version": "2026.04"},
		"model":  map[string]any{"display_name": "Qwen3-8B", "local_path": "/tmp/m.gguf", "template_sha256": h},
		"engine": map[string]any{
			"adapter": LocalAdapter, "family": "llama-cpp", "backend": "metal",
			"installation_path": "/tmp/inst.json", "installation_sha256": h,
			"startup_args": []any{"-m", "/tmp/m.gguf", "-c", "8192", "--jinja"},
			"environment":  map[string]any{}, "tuning": map[string]any{"prompt_cache": "disabled"},
		},
		"endpoint":   map[string]any{"url": "http://127.0.0.1:48857", "server_pid": int64(1), "process_start_ticks": int64(1)},
		"generation": map[string]any{"temperature": int64(0), "max_tokens": int64(1024), "reasoning_mode": "off"},
		"conditions": map[string]any{
			"context_size": int64(8192), "ac_online": true,
			"macos_power_policy": map[string]any{"source": "macos.iokit.power-policy.v1", "low_power_mode": int64(0), "power_mode": "unsupported", "power_mode_supported": false},
		},
		"safety":    map[string]any{"interval_seconds": int64(1), "check_environment": false},
		"execution": map[string]any{"timeout_seconds": int64(180), "warmup_prompt": "请只回答：准备就绪"},
		"evidence":  map[string]any{"parameter_evidence": []any{}, "service_evidence": []any{}},
		"output":    map[string]any{"root": "/tmp/r", "min_disk_bytes": int64(5368709120)},
	}
}

func sampleBoundCommunityDoc() map[string]any {
	h := strings.Repeat("b", 64)
	return map[string]any{
		"schema_version": int64(3),
		"bundle":         map[string]any{"path": `C:\inferyard\core.json`, "version": "2026.04"},
		"endpoint":       map[string]any{"url": "http://127.0.0.1:48857", "server_pid": int64(4242), "process_start_ticks": int64(987654321)},
		"engine": map[string]any{
			"adapter": "prism_llama_server_v1", "backend": "cuda", "binary_path": `C:\bin\llama-server.exe`,
			"startup_args":   []any{"-m", `C:\Users\runner\qwen3.gguf`, "--chat-template-kwargs", `{"enable_thinking":true}`},
			"asset_manifest": []any{map[string]any{"path": `C:\bin\llama-server.exe`, "role": "engine", "bytes": int64(2048), "sha256": h}},
		},
		"generation": map[string]any{"temperature": 0.7, "top_p": 0.8, "top_k": int64(20), "min_p": 0.0, "presence_penalty": 1.5, "repeat_penalty": 1.0, "stop": []any{}},
	}
}

func sampleTrickyDoc() map[string]any {
	return map[string]any{
		"schema_version": int64(3),
		"win_path":       `C:\Users\demo\new\tab\model.gguf`,
		"unc_path":       `\\server\share\dir\file.bin`,
		"quotes":         "say \"hi\" and 'bye' and \"\"\"triple\"\"\"",
		"newlines":       "line1\nline2\r\nline3\r\tindented",
		"controls":       "\x00\x01\x08\x0c\x1f\x7f",
		"html":           `<tag attr="x">&amp;</tag>`,
		"unicode":        "中文：准备就绪 / 日本語 / 🚀 / café",
		"floats":         []any{0.0, math.Copysign(0, -1), 1.0, 0.7, 1e-5, 1e16},
		"ints":           []any{int64(0), int64(-42), int64(math.MinInt64), int64(math.MaxInt64)},
		"bools":          []any{true, false},
		"inline_tables":  []any{map[string]any{"": "empty", "a.b": int64(1), "nested": map[string]any{"ok": true, "tags": []any{"x", "y"}}}},
		"special_keys": map[string]any{
			"": "empty", "a.b": "dot", "foo bar": "space",
			"a\"b\\c": "escaped", "键名": "unicode", "\x7f": "del",
			"sub.table": map[string]any{"inner key": "val"},
		},
	}
}

func TestTOMLWriterDeterministicOrderingAndStructure(t *testing.T) {
	doc := sampleLocalCandidateDoc()
	first, err := RenderTOML(doc)
	if err != nil {
		t.Fatalf("RenderTOML: %v", err)
	}
	for i := 0; i < 20; i++ {
		if again, err := RenderTOML(doc); err != nil || again != first {
			t.Fatalf("nondeterministic iter %d: err=%v", i, err)
		}
	}
	lines := strings.Split(strings.TrimSuffix(first, "\n"), "\n")
	if lines[0] != "# "+DefaultTOMLComment || lines[1] != "schema_version = 3" || lines[2] != `definition = "local-engine-config.v1"` {
		t.Fatalf("bad header: %q", lines[:3])
	}
	for _, want := range []string{"\n[engine]\n", "\n[engine.environment]\n", "\n[engine.tuning]\n", "\n[conditions.macos_power_policy]\n"} {
		if !strings.Contains(first, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if bound, err := RenderTOMLWithComment(map[string]any{"b": "two", "a": int64(1)}, BoundTOMLComment); err != nil || bound != "# "+BoundTOMLComment+"\na = 1\nb = \"two\"\n" {
		t.Fatalf("bound = %q, %v", bound, err)
	}
	if empty, err := RenderTOML(map[string]any{}); err != nil || empty != "# "+DefaultTOMLComment+"\n" {
		t.Fatalf("empty = %q, %v", empty, err)
	}
}

func TestTOMLWriterTypesEscapingAndSpecialKeys(t *testing.T) {
	doc := sampleTrickyDoc()
	doc["go_typed"] = map[string]any{
		"i": int(7), "u": uint32(9), "big": big.NewInt(123456),
		"ji": json.Number("42"), "jf": json.Number("1.25"), "f32": float32(0.5),
		"ss": []string{"a", `b\c`}, "is": []int{1, 2}, "i64s": []int64{3, 4},
		"fs": []float64{0.0, 2.5}, "bs": []bool{true, false},
		"ms": []map[string]any{{"k": "v"}}, "sm": map[string]string{"ENV_A": "1"},
	}
	rendered, err := RenderTOML(doc)
	if err != nil {
		t.Fatalf("RenderTOML: %v", err)
	}
	if !strings.Contains(rendered, `\u007f`) || !strings.Contains(rendered, `<tag attr=\"x\">&amp;</tag>`) {
		t.Fatalf("unexpected escaping:\n%s", rendered)
	}
	if err := VerifyTOMLRoundTrip(rendered, doc); err != nil {
		t.Fatalf("VerifyTOMLRoundTrip: %v", err)
	}
	aot := "[[items]]\nname = \"a\"\ncount = 1\n\n[[items]]\nname = \"b\"\ncount = 2\n"
	if err := VerifyTOMLRoundTrip(aot, map[string]any{"items": []map[string]any{{"name": "a", "count": 1}, {"name": "b", "count": 2}}}); err != nil {
		t.Fatalf("array-of-tables: %v", err)
	}
}

func TestTOMLWriterRejectsInvalidValuesAndMismatches(t *testing.T) {
	var nilBig *big.Int
	var nilMap map[string]any
	var nilSlice []string
	tooBig := new(big.Int).Add(big.NewInt(math.MaxInt64), big.NewInt(1))

	for name, doc := range map[string]map[string]any{
		"nil_doc": nil, "nil_val": {"x": nil}, "nil_nested": {"s": map[string]any{"x": nil}},
		"nil_map": {"s": nilMap}, "nil_slice": {"a": nilSlice}, "nil_big": {"n": nilBig},
		"nan64": {"x": math.NaN()}, "pos_inf": {"x": math.Inf(1)}, "neg_inf": {"x": math.Inf(-1)},
		"nan32": {"x": float32(math.NaN())}, "u64_ovf": {"x": uint64(math.MaxInt64) + 1},
		"big_ovf": {"x": tooBig}, "jnum_nan": {"x": json.Number("NaN")},
		"bad_utf8": {"x": string([]byte{0xff, 0xfe})}, "bad_key": {string([]byte{0xff}): "ok"},
		"unsupported": {"x": struct{}{}},
	} {
		if _, err := RenderTOML(doc); err == nil {
			t.Fatalf("RenderTOML(%s) want error", name)
		}
	}
	for _, bad := range []string{"a\nb", "a\rb", "a\x7fb", string([]byte{0xff})} {
		if _, err := RenderTOMLWithComment(map[string]any{"a": 1}, bad); err == nil {
			t.Fatalf("bad comment %q want error", bad)
		}
	}
	for _, tc := range []struct {
		name, raw string
		exp       map[string]any
	}{
		{"int_vs_float", "x = 3\n", map[string]any{"x": 3.0}},
		{"float_vs_int", "x = 3.0\n", map[string]any{"x": int64(3)}},
		{"bool_vs_int", "x = true\n", map[string]any{"x": int64(1)}},
		{"missing", "a = 1\n", map[string]any{"a": int64(1), "b": int64(2)}},
		{"extra", "a = 1\nb = 2\n", map[string]any{"a": int64(1)}},
		{"arr_len", "a = [1, 2]\n", map[string]any{"a": []any{int64(1)}}},
		{"str_diff", "a = \"x\"\n", map[string]any{"a": "y"}},
		{"datetime", "d = 2026-01-01\n", map[string]any{"d": "2026-01-01"}},
		{"nan_toml", "x = nan\n", map[string]any{"x": 0.0}},
		{"bad_toml", "x = [unclosed\n", map[string]any{"x": []any{}}},
		{"nil_exp", "a = 1\n", nil},
	} {
		if err := VerifyTOMLRoundTrip(tc.raw, tc.exp); err == nil {
			t.Fatalf("VerifyTOMLRoundTrip(%s) want error", tc.name)
		}
	}
}

func TestTOMLWriterWriteVerifiedAtomicityAndSafety(t *testing.T) {
	dir := t.TempDir()
	doc := sampleLocalCandidateDoc()
	target := filepath.Join(dir, "candidate.toml")
	if err := WriteVerifiedTOML(target, doc); err != nil {
		t.Fatalf("WriteVerifiedTOML: %v", err)
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	want, err := RenderTOML(doc)
	if err != nil || string(raw) != want {
		t.Fatalf("written mismatch (err=%v)", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("leftover files: %v (%v)", entries, err)
	}
	if err := WriteVerifiedTOML(target, map[string]any{"schema_version": int64(3)}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrite err = %v", err)
	}
	if after, _ := os.ReadFile(target); string(after) != want {
		t.Fatal("existing file modified")
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Lstat(target); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v (%v)", info.Mode().Perm(), err)
		}
		realDst, liveLink := filepath.Join(dir, "out.txt"), filepath.Join(dir, "live.toml")
		dangling, danglingDst := filepath.Join(dir, "dangling.toml"), filepath.Join(dir, "never.toml")
		_ = os.WriteFile(realDst, []byte("keep"), 0o600)
		_ = os.Symlink(realDst, liveLink)
		_ = os.Symlink(danglingDst, dangling)
		if !errors.Is(WriteVerifiedTOML(liveLink, doc), os.ErrExist) || !errors.Is(WriteVerifiedTOML(dangling, doc), os.ErrExist) {
			t.Fatal("symlink write should fail with os.ErrExist")
		}
		if _, err := os.Lstat(danglingDst); !os.IsNotExist(err) {
			t.Fatal("dangling target created")
		}
	}
	badDst := filepath.Join(dir, "nope.toml")
	if WriteVerifiedTOML(badDst, map[string]any{"x": math.NaN()}) == nil {
		t.Fatal("NaN write should fail")
	}
	if _, err := os.Lstat(badDst); !os.IsNotExist(err) {
		t.Fatal("file created on error")
	}
	if WriteVerifiedTOML("", doc) == nil || WriteVerifiedTOML(filepath.Join(dir, "missing", "c.toml"), doc) == nil {
		t.Fatal("invalid paths should fail")
	}
}

func TestTOMLWriterRoundTripAllFixtures(t *testing.T) {
	localBound := sampleLocalCandidateDoc()
	ep := localBound["endpoint"].(map[string]any)
	ep["server_pid"], ep["process_start_ticks"] = int64(4242), int64(987654321)
	ep["binding_path"], ep["binding_sha256"] = "/tmp/bind/binding.json", strings.Repeat("d", 64)
	cases := []struct {
		name, comment string
		doc           map[string]any
	}{
		{"local_candidate", DefaultTOMLComment, sampleLocalCandidateDoc()},
		{"local_bound", DefaultTOMLComment, localBound},
		{"bound_community", BoundTOMLComment, sampleBoundCommunityDoc()},
		{"tricky_strings", DefaultTOMLComment, sampleTrickyDoc()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rendered, err := RenderTOMLWithComment(tc.doc, tc.comment)
			if err != nil {
				t.Fatalf("%s: RenderTOMLWithComment: %v", tc.name, err)
			}
			if !strings.HasPrefix(rendered, "# "+tc.comment+"\n") {
				t.Fatalf("%s: missing comment header", tc.name)
			}
			if err := VerifyTOMLRoundTrip(rendered, tc.doc); err != nil {
				t.Fatalf("%s: VerifyTOMLRoundTrip: %v", tc.name, err)
			}
			parsed, err := ParseTOML([]byte(rendered), "config", "invalid")
			if err != nil {
				t.Fatalf("%s: ParseTOML: %v", tc.name, err)
			}
			rerendered, err := RenderTOMLWithComment(parsed, tc.comment)
			if err != nil {
				t.Fatalf("%s: re-render: %v", tc.name, err)
			}
			if rerendered != rendered {
				t.Fatalf("%s: render not idempotent", tc.name)
			}
			b1, err := canonicaljson.MarshalCompact(tc.doc)
			if err != nil {
				t.Fatal(err)
			}
			b2, err := canonicaljson.MarshalCompact(parsed)
			if err != nil {
				t.Fatal(err)
			}
			if string(b1) != string(b2) {
				t.Fatalf("%s: canonical JSON mismatch after TOML roundtrip", tc.name)
			}
		})
	}
}
