package redaction

import (
	"reflect"
	"strings"
	"testing"
)

func TestGoldenRedactSensitiveTextEdgeCases(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"plain message without secrets", "plain message without secrets"},
		{"invalid choice: '--token=secret123' hf_abcdef123456 ghp_1234567890ab Basic dXNlcjpwYXNz", "invalid choice: '--token=***' *** *** Basic ***"},
		{"--top-k 40 --some-flag-k foo -k plainsecret99 foo--k bar -k=eqsecret", "--top-k 40 --some-flag-k foo -k *** foo--k bar -k=***"},
		{`--API-KEY "multi word" --passwd 'single word' --password="" --secret=''`, `--API-KEY *** --passwd *** --password=*** --secret=***`},
		{"--credential_file=cred123 --auth-token tok999 -hft hfval1 -HFT=hfval2", "--credential_file=*** --auth-token *** -hft *** -HFT=***"},
		{"https://alice:hunter2@127.0.0.1:8080/v1?x=1 http+unix://user@host/path ftp://noauth.local", "https://***@127.0.0.1:8080/v1?x=1 http+unix://***@host/path ftp://noauth.local"},
		{"Authorization: Bearer tok123, authorization:Basic dXNlcjpwYXNz; Authorization: rawtok", "Authorization: Bearer ***, authorization:Basic ***; Authorization: ***"},
		{"Bearer abc_123 basic xyz== myBearer keepme 令牌Bearer keepme", "Bearer *** basic *** myBearer keepme 令牌Bearer keepme"},
		{"密钥-k keepme (-k maskme) '-k=maskme2'", "密钥-k keepme (-k *** '-k=***'"},
		{"sk-1234567 sk-12345678 sk-abc_def-1234 hf_1234567 hf_12345678 gho_12345678 ghu_12345678 ghs_12345678 ghr_12345678", "sk-1234567 *** *** hf_1234567 *** *** *** *** ***"},
		{"multiline\n--secret=\"line1\"\n\"line2\" --token 'unterminated\nnext'", "multiline\n--secret=***\n\"line2\" --token 'unterminated\nnext'"},
	}
	for i, c := range cases {
		if got := RedactSensitiveText(c.in); got != c.want {
			t.Errorf("case[%d] %q\n got: %q\nwant: %q", i, c.in, got, c.want)
		}
	}
}

func TestGoldenSanitizeTextAndBytesEdgeCases(t *testing.T) {
	textCases := []struct {
		raw        string
		limit      int
		singleLine bool
		want       string
	}{
		{"", 512, false, ""},
		{"\x1b[31mred\x1b[0m\r\nline\x00\x07\x0b\x0c\x7f\u0085\u009f\t2\rline 3", 512, false, "red\nline\t2\nline 3"},
		{"\x1b[?25l  hello\r\n\tworld  \u00a0 你好世界 ", 12, true, "hello world "},
		{"  你好世界和平测试  ", 5, false, "界和平测试"},
		{"  你好世界和平测试  ", 5, true, "你好世界和"},
		{"a\u2028b\u2029c\t\nd", 512, true, "a b c d"},
	}
	for i, c := range textCases {
		if got := SanitizeText(c.raw, c.limit, c.singleLine); got != c.want {
			t.Errorf("text[%d] got %q, want %q", i, got, c.want)
		}
	}

	byteCases := []struct {
		raw        []byte
		singleLine bool
		want       string
	}{
		{[]byte{}, false, ""},
		{[]byte("ok \x1b[32m--token=sec123\x1b[0m\r\n"), true, "ok --token=***"},
		{[]byte{'A', 0xff, 0xfe, 'B', 0xe2, 0x82, 'C', 0xf0, 0x9f, 0x98, 'D', 0xed, 0xa0, 0x80, 'E'}, false, "A\ufffd\ufffdB\ufffdC\ufffdD\ufffd\ufffd\ufffdE"},
		{[]byte{0xc0, 0xaf, 0xe0, 0x80, 0xaf, 0xf0, 0x80, 0x80, 0xaf, 0xf4, 0x90, 0x80, 0x80}, true, strings.Repeat("\ufffd", 13)},
		{append(append([]byte("头"), 0xf0, 0x9f, 0x98, 0x80, 0xe2, 0x82), "尾"...), false, "头😀\ufffd尾"},
	}
	for i, c := range byteCases {
		if got := SanitizeBytes(c.raw, 512, c.singleLine); got != c.want {
			t.Errorf("bytes[%d] got %q, want %q", i, got, c.want)
		}
	}
}

func TestGoldenExtractSubprocessErrorAndArgv(t *testing.T) {
	errCases := []struct {
		stderr   string
		rc       int
		maxLines int
		maxChars int
		want     string
	}{
		{"", 1, 5, 512, "exit 1"},
		{"  \x00\x1b[31m\x1b[0m  \n", 137, 5, 512, "exit 137"},
		{"error: first --token=sec1\nline 1\nError: second https://u:pw@host\nline 2\nline 3", 2, 2, 512, "Error: second https://***@host\nline 2"},
		{"help: top\n    cont\n   three-space-kept\n    Traceback (most recent call last):\n    ValueError: boom", 1, 5, 512, "Traceback (most recent call last):\nValueError: boom"},
		{"info\nX uppercase anchor\nnext line", 1, 5, 512, "X uppercase anchor\nnext line"},
		{"help: only help\n    still help\n    more help", 3, 2, 512, "still help\nmore help"},
		{"Resolving\nResolved 2\nUsing Python 3.12\nCreating virtual environment\nPrepared 1\nDownloaded 1\nInstalled 1\nAudited 1", 1, 3, 512, "Downloaded 1\nInstalled 1\nAudited 1"},
		{"Resolving\n真实错误中文信息很长一二三四五六七八九十\nInstalled 1", 1, 5, 8, "真实错误中文信息"},
	}
	for i, c := range errCases {
		if got := ExtractSubprocessError(c.stderr, c.rc, c.maxLines, c.maxChars); got != c.want {
			t.Errorf("errCase[%d] got %q, want %q", i, got, c.want)
		}
	}

	argvCases := []struct {
		text string
		argv []string
		want string
	}{
		{"", []string{"-kSecret"}, ""},
		{"unrecognized arguments: --password alpha bravo", []string{"--password", "alpha bravo"}, "unrecognized arguments: --password ***"},
		{"unrecognized arguments: -hftTokenPad99== -hft=EqVal", []string{"-hftTokenPad99==", "-hft=EqVal"}, "unrecognized arguments: -hft*** -hft=***"},
		{"overlap secret-long and secret and -kShort -kShortLong", []string{"--token=secret", "--api-key=secret-long", "-kShort", "-kShortLong"}, "overlap *** and *** and -k*** -k***"},
		{"中文密钥 --token 秘密值 并且 Bearer sk-1234567890", []string{"--token", "秘密值"}, "中文密钥 --token *** 并且 Bearer ***"},
		{"flag next: --token --other val", []string{"--token", "--other", "val"}, "flag next: --token *** val"},
	}
	for i, c := range argvCases {
		if got := RedactArgvSecrets(c.text, c.argv); got != c.want {
			t.Errorf("argvCase[%d] got %q, want %q", i, got, c.want)
		}
	}
}

func TestGoldenStreamRedactorEdgeCases(t *testing.T) {
	splitRunes := func(s string, step int) []string {
		rs := []rune(s)
		parts := make([]string, 0, (len(rs)+step-1)/step)
		for i := 0; i < len(rs); i += step {
			parts = append(parts, string(rs[i:min(i+step, len(rs))]))
		}
		return parts
	}
	cases := []struct {
		name    string
		secrets []string
		chunks  []string
		joined  string
		changed bool
	}{
		{"1-byte ascii", []string{"fixture-secret-7f39"}, splitRunes("pre fixture-secret-7f39 post", 1), "pre [REDACTED] post", true},
		{"2-byte ascii", []string{"fixture-secret-7f39"}, splitRunes("pre fixture-secret-7f39 post", 2), "pre [REDACTED] post", true},
		{"overlap shorter complete", []string{"abcdef", "abc"}, []string{"abc", "def", "xabcdefy"}, "[REDACTED]defx[REDACTED]y", true},
		{"overlap rollback inner", []string{"abcdef", "bcd"}, []string{"abc", "d", "x", "abc", "def"}, "a[REDACTED]x[REDACTED]", true},
		{"overlap 1-char and long", []string{"abcdef", "b"}, []string{"ab", "x", "ab", "cdef"}, "a[REDACTED]x[REDACTED]", true},
		{"repeated prefix aaab", []string{"aaab"}, splitRunes("aaaaaabaaa", 1), "aaa[REDACTED]aaa", true},
		{"partial rollback final", []string{"secret-xyz"}, []string{"hello sec", "ret-ab", " secret-x"}, "hello secret-ab secret-x", false},
		{"regex metachars", []string{`a.b+c*?[0-9](x)$^\\`}, splitRunes(`pre a.b+c*?[0-9](x)$^\\ post`, 2), "pre [REDACTED] post", true},
		{"unicode 1-rune", []string{"密钥-émoji😀-99"}, splitRunes("前缀 密钥-émoji😀-99 后缀 密钥-é", 1), "前缀 [REDACTED] 后缀 密钥-é", true},
		{"unicode 2-rune", []string{"密钥-émoji😀-99", "密钥"}, splitRunes("测试 密钥-émoji😀-99 和 密钥-x", 2), "测试 [REDACTED]-émoji😀-99 和 [REDACTED]-x", true},
		{"single char secret", []string{"X"}, []string{"aX", "Xb", "c"}, "a[REDACTED][REDACTED]bc", true},
		{"empty secrets", nil, []string{"abc", "def"}, "abcdef", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := NewRedactor(c.secrets...)
			s := r.Stream()
			var b strings.Builder
			for _, ch := range c.chunks {
				b.WriteString(s.Feed(ch, false))
			}
			b.WriteString(s.Feed("", true))
			if b.String() != c.joined {
				t.Errorf("joined = %q, want %q", b.String(), c.joined)
			}
			if s.Changed() != c.changed || r.Changed() != c.changed {
				t.Errorf("changed=(%v,%v), want %v", s.Changed(), r.Changed(), c.changed)
			}
		})
	}

	// Self-secret "[REDACTED]" does not report changed when output equals input.
	rSelf := NewRedactor("[REDACTED]")
	cleaned := rSelf.Clean(map[string]any{"k": "[REDACTED]"})
	if !reflect.DeepEqual(cleaned, map[string]any{"k": "[REDACTED]"}) {
		t.Fatalf("unexpected self-secret clean: %#v", cleaned)
	}
}
