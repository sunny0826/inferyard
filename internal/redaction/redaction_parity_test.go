package redaction

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func runPythonParity[T any](t *testing.T, script string, payload any) T {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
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
	} else if uvPath, err := exec.LookPath("uv"); err == nil {
		cmd = exec.Command(uvPath, "run", "--frozen", "--project", cliDir, "python", "-B", "-c", script)
	} else {
		t.Skip("neither cli/.venv nor uv available for Python parity check")
	}
	inBytes, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	cmd.Dir = root
	cmd.Stdin = bytes.NewReader(inBytes)
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	var out T
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal python output: %v\nraw: %s", err, stdout.String())
	}
	return out
}

func TestParityRedactSensitiveText(t *testing.T) {
	cases := []string{
		"",
		"plain message without secrets",
		"invalid choice: '--token=secret123' hf_abcdef123456 ghp_1234567890ab Basic dXNlcjpwYXNz",
		"--top-k 40 --some-flag-k foo -k plainsecret99 foo--k bar -k=eqsecret",
		`--API-KEY "multi word" --passwd 'single word' --password="" --secret=''`,
		"--credential_file=cred123 --auth-token tok999 -hft hfval1 -HFT=hfval2",
		"https://alice:hunter2@127.0.0.1:8080/v1?x=1 http+unix://user@host/path ftp://noauth.local",
		"Authorization: Bearer tok123, authorization:Basic dXNlcjpwYXNz; Authorization: rawtok",
		"Bearer abc_123 basic xyz== myBearer keepme 令牌Bearer keepme",
		"密钥-k keepme (-k maskme) '-k=maskme2'",
		"sk-1234567 sk-12345678 sk-abc_def-1234 hf_1234567 hf_12345678 gho_12345678 ghu_12345678 ghs_12345678 ghr_12345678",
		"multiline\n--secret=\"line1\"\n\"line2\" --token 'unterminated\nnext'",
	}
	want := runPythonParity[[]string](t, `
import json, sys
from inferyard.contracts.redaction import redact_sensitive_text
json.dump([redact_sensitive_text(c) for c in json.load(sys.stdin)], sys.stdout, ensure_ascii=False)
`, cases)
	for i, c := range cases {
		if got := RedactSensitiveText(c); got != want[i] {
			t.Errorf("case[%d] %q\n got: %q\nwant: %q", i, c, got, want[i])
		}
	}
}

func TestParitySanitizeTextAndBytes(t *testing.T) {
	type textCase struct {
		Raw        string `json:"raw"`
		Limit      int    `json:"limit"`
		SingleLine bool   `json:"single_line"`
	}
	textCases := []textCase{
		{"", 512, false},
		{"\x1b[31mred\x1b[0m\r\nline\x00\x07\x0b\x0c\x7f\u0085\u009f\t2\rline 3", 512, false},
		{"\x1b[?25l  hello\r\n\tworld  \u00a0 你好世界 ", 12, true},
		{strings.Repeat("a", 505) + " https://u:p@host --api-key=sec99 Bearer sk-abcdefgh1234", 535, true},
		{"  你好世界和平测试  ", 5, false},
		{"  你好世界和平测试  ", 5, true},
		{"a\u2028b\u2029c\t\nd", 512, true},
	}
	rawBlobs := [][]byte{
		{},
		[]byte("ok \x1b[32m--token=sec123\x1b[0m\r\n"),
		{'A', 0xff, 0xfe, 'B', 0xe2, 0x82, 'C', 0xf0, 0x9f, 0x98, 'D', 0xed, 0xa0, 0x80, 'E'},
		{0xc0, 0xaf, 0xe0, 0x80, 0xaf, 0xf0, 0x80, 0x80, 0xaf, 0xf4, 0x90, 0x80, 0x80},
		append(append([]byte("头"), 0xf0, 0x9f, 0x98, 0x80, 0xe2, 0x82), "尾"...),
	}
	type bytesCase struct {
		B64        string `json:"b64"`
		Limit      int    `json:"limit"`
		SingleLine bool   `json:"single_line"`
	}
	byteCases := make([]bytesCase, len(rawBlobs))
	for i, b := range rawBlobs {
		byteCases[i] = bytesCase{base64.StdEncoding.EncodeToString(b), 512, i%2 == 1}
	}
	want := runPythonParity[struct {
		Text  []string `json:"text"`
		Bytes []string `json:"bytes"`
	}](t, `
import base64, json, sys
from inferyard.contracts.redaction import sanitize_text
req = json.load(sys.stdin)
json.dump({
    "text": [sanitize_text(c["raw"], limit=c["limit"], single_line=c["single_line"]) for c in req["text"]],
    "bytes": [sanitize_text(base64.b64decode(c["b64"]), limit=c["limit"], single_line=c["single_line"]) for c in req["bytes"]],
}, sys.stdout, ensure_ascii=False)
`, map[string]any{"text": textCases, "bytes": byteCases})

	for i, c := range textCases {
		if got := SanitizeText(c.Raw, c.Limit, c.SingleLine); got != want.Text[i] {
			t.Errorf("text[%d] got %q, want %q", i, got, want.Text[i])
		}
	}
	for i, c := range byteCases {
		if got := SanitizeBytes(rawBlobs[i], c.Limit, c.SingleLine); got != want.Bytes[i] {
			t.Errorf("bytes[%d] got %q, want %q", i, got, want.Bytes[i])
		}
	}
}

func TestParityExtractSubprocessError(t *testing.T) {
	type errCase struct {
		Stderr     string `json:"stderr"`
		Returncode int    `json:"returncode"`
		MaxLines   int    `json:"max_lines"`
		MaxChars   int    `json:"max_chars"`
	}
	cases := []errCase{
		{"", 1, 5, 512},
		{"  \x00\x1b[31m\x1b[0m  \n", 137, 5, 512},
		{"Using CPython 3.12.8\n  × No solution found:\n  ╰─▶ pkg missing\n      unsatisfiable.\n\n  help: pass --frozen\n        extra help\n", 1, 5, 512},
		{"error: first --token=sec1\nline 1\nError: second https://u:pw@host\nline 2\nline 3", 2, 2, 512},
		{"help: top\n    cont\n   three-space-kept\n    Traceback (most recent call last):\n    ValueError: boom", 1, 5, 512},
		{"info\nX uppercase anchor\nnext line", 1, 5, 512},
		{"help: only help\n    still help\n    more help", 3, 2, 512},
		{"Resolving\nResolved 2\nUsing Python 3.12\nCreating virtual environment\nPrepared 1\nDownloaded 1\nInstalled 1\nAudited 1", 1, 3, 512},
		{"Resolving\n真实错误中文信息很长一二三四五六七八九十\nInstalled 1", 1, 5, 8},
	}
	want := runPythonParity[[]string](t, `
import json, sys
from inferyard.contracts.redaction import extract_subprocess_error
json.dump([
    extract_subprocess_error(c["stderr"], c["returncode"], max_lines=c["max_lines"], max_chars=c["max_chars"])
    for c in json.load(sys.stdin)
], sys.stdout, ensure_ascii=False)
`, cases)
	for i, c := range cases {
		if got := ExtractSubprocessError(c.Stderr, c.Returncode, c.MaxLines, c.MaxChars); got != want[i] {
			t.Errorf("case[%d] got %q, want %q", i, got, want[i])
		}
	}
}

func TestParityRedactArgvSecrets(t *testing.T) {
	type argvCase struct {
		Text string   `json:"text"`
		Argv []string `json:"argv"`
	}
	cases := []argvCase{
		{"", []string{"-kSecret"}},
		{"unrecognized arguments: --password alpha bravo", []string{"--password", "alpha bravo"}},
		{"unrecognized arguments: -kExampleValue42== -k=ExplicitEq88== --top-k 40", []string{"-kExampleValue42==", "-k=ExplicitEq88==", "--top-k", "40"}},
		{"unrecognized arguments: -hftTokenPad99== -hft=EqVal", []string{"-hftTokenPad99==", "-hft=EqVal"}},
		{"overlap secret-long and secret and -kShort -kShortLong", []string{"--token=secret", "--api-key=secret-long", "-kShort", "-kShortLong"}},
		{"中文密钥 --token 秘密值 并且 Bearer sk-1234567890", []string{"--token", "秘密值"}},
		{"flag next: --token --other val", []string{"--token", "--other", "val"}},
	}
	want := runPythonParity[[]string](t, `
import json, sys
from inferyard.contracts.redaction import redact_argv_secrets
json.dump([redact_argv_secrets(c["text"], c["argv"]) for c in json.load(sys.stdin)], sys.stdout, ensure_ascii=False)
`, cases)
	for i, c := range cases {
		if got := RedactArgvSecrets(c.Text, c.Argv); got != want[i] {
			t.Errorf("case[%d] got %q, want %q", i, got, want[i])
		}
	}
}

func TestParityRedactorCleanAndContains(t *testing.T) {
	type cleanCase struct {
		Secrets []string `json:"secrets"`
		Value   any      `json:"value"`
	}
	cases := []cleanCase{
		{
			[]string{"", "sec", "secret-long", "sec", "密钥"},
			map[string]any{"hdr-secret-long": []any{"a secret-long b sec c 密钥", float64(42), true, nil}, "nested": map[string]any{"密钥-k": "plain"}},
		},
		{[]string{}, map[string]any{"k": []any{"unchanged", float64(1)}}},
		{[]string{"missing"}, map[string]any{"k": []any{"clean", false}}},
		{[]string{"[REDACTED]"}, map[string]any{"k": "[REDACTED]"}},
	}
	want := runPythonParity[[]struct {
		Cleaned              any  `json:"cleaned"`
		ChangedAfterClean    bool `json:"changed_after_clean"`
		Contains             bool `json:"contains"`
		ChangedAfterContains bool `json:"changed_after_contains"`
	}](t, `
import json, sys
from inferyard.contracts.redaction import Redactor
res = []
for c in json.load(sys.stdin):
    r1, r2 = Redactor(c["secrets"]), Redactor(c["secrets"])
    cleaned, has = r1.clean(c["value"]), r2.contains_secret(c["value"])
    res.append({"cleaned": cleaned, "changed_after_clean": r1.changed, "contains": has, "changed_after_contains": r2.changed})
json.dump(res, sys.stdout, ensure_ascii=False)
`, cases)

	for i, c := range cases {
		r1, r2 := NewRedactor(c.Secrets...), NewRedactor(c.Secrets...)
		cleaned, has := r1.Clean(c.Value), r2.ContainsSecret(c.Value)
		if !reflect.DeepEqual(cleaned, want[i].Cleaned) || r1.Changed() != want[i].ChangedAfterClean {
			t.Errorf("case[%d] clean=(%#v,%v), want (%#v,%v)", i, cleaned, r1.Changed(), want[i].Cleaned, want[i].ChangedAfterClean)
		}
		if has != want[i].Contains || r2.Changed() != want[i].ChangedAfterContains {
			t.Errorf("case[%d] contains=(%v,%v), want (%v,%v)", i, has, r2.Changed(), want[i].Contains, want[i].ChangedAfterContains)
		}
	}
}

func TestParityStreamRedactor(t *testing.T) {
	type streamCase struct {
		Name    string   `json:"name"`
		Secrets []string `json:"secrets"`
		Chunks  []string `json:"chunks"`
	}
	splitRunes := func(s string, step int) []string {
		rs := []rune(s)
		parts := make([]string, 0, (len(rs)+step-1)/step)
		for i := 0; i < len(rs); i += step {
			parts = append(parts, string(rs[i:min(i+step, len(rs))]))
		}
		return parts
	}
	cases := []streamCase{
		{"1-byte ascii", []string{"fixture-secret-7f39"}, splitRunes("pre fixture-secret-7f39 post", 1)},
		{"2-byte ascii", []string{"fixture-secret-7f39"}, splitRunes("pre fixture-secret-7f39 post", 2)},
		{"overlap shorter complete", []string{"abcdef", "abc"}, []string{"abc", "def", "xabcdefy"}},
		{"overlap rollback inner", []string{"abcdef", "bcd"}, []string{"abc", "d", "x", "abc", "def"}},
		{"overlap 1-char and long", []string{"abcdef", "b"}, []string{"ab", "x", "ab", "cdef"}},
		{"repeated prefix aaab", []string{"aaab"}, splitRunes("aaaaaabaaa", 1)},
		{"partial rollback final", []string{"secret-xyz"}, []string{"hello sec", "ret-ab", " secret-x"}},
		{"regex metachars", []string{`a.b+c*?[0-9](x)$^\\`}, splitRunes(`pre a.b+c*?[0-9](x)$^\\ post`, 2)},
		{"unicode 1-rune", []string{"密钥-émoji😀-99"}, splitRunes("前缀 密钥-émoji😀-99 后缀 密钥-é", 1)},
		{"unicode 2-rune", []string{"密钥-émoji😀-99", "密钥"}, splitRunes("测试 密钥-émoji😀-99 和 密钥-x", 2)},
		{"single char secret", []string{"X"}, []string{"aX", "Xb", "c"}},
		{"empty secrets", nil, []string{"abc", "def"}},
	}
	want := runPythonParity[[]struct {
		Emitted         []string `json:"emitted"`
		Joined          string   `json:"joined"`
		StreamChanged   bool     `json:"stream_changed"`
		RedactorChanged bool     `json:"redactor_changed"`
	}](t, `
import json, sys
from inferyard.contracts.redaction import Redactor
res = []
for c in json.load(sys.stdin):
    r = Redactor(c["secrets"] or [])
    s = r.stream()
    emitted = [s.feed(ch) for ch in c["chunks"]] + [s.feed("", final=True)]
    res.append({"emitted": emitted, "joined": "".join(emitted), "stream_changed": s.changed, "redactor_changed": r.changed})
json.dump(res, sys.stdout, ensure_ascii=False)
`, cases)

	for i, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			r := NewRedactor(c.Secrets...)
			s := r.Stream()
			emitted := make([]string, 0, len(c.Chunks)+1)
			for _, ch := range c.Chunks {
				emitted = append(emitted, s.Feed(ch, false))
			}
			emitted = append(emitted, s.Feed("", true))
			if !reflect.DeepEqual(emitted, want[i].Emitted) || strings.Join(emitted, "") != want[i].Joined {
				t.Errorf("emitted mismatch\n got: %q\nwant: %q", emitted, want[i].Emitted)
			}
			if s.Changed() != want[i].StreamChanged || r.Changed() != want[i].RedactorChanged {
				t.Errorf("changed=(%v,%v), want (%v,%v)", s.Changed(), r.Changed(), want[i].StreamChanged, want[i].RedactorChanged)
			}
		})
	}
}
