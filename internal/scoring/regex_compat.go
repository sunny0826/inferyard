package scoring

import (
	"fmt"
	"strings"
	"time"

	"github.com/dlclark/regexp2"
)

const regexMatchTimeout = 2 * time.Second

// CompiledRegex wraps a pure-Go PCRE-compatible regexp2 engine with Python re semantics.
type CompiledRegex struct {
	raw string
	re  *regexp2.Regexp
}

type regexFlagState struct {
	ic    bool
	ascii bool
}

// CompilePythonRegex compiles a Python re pattern with re.MULTILINE semantics under CGO_ENABLED=0.
func CompilePythonRegex(pattern string) (*CompiledRegex, error) {
	translated := translatePythonRegex(pattern)
	opts := regexp2.RegexOptions(regexp2.Multiline | regexp2.Unicode)
	re, err := regexp2.Compile(translated, opts)
	if err != nil {
		return nil, fmt.Errorf("compile regex %q: %w", pattern, err)
	}
	re.MatchTimeout = regexMatchTimeout
	return &CompiledRegex{raw: pattern, re: re}, nil
}

// MatchString reports whether the regex matches anywhere in text (equivalent to Python re.search).
func (c *CompiledRegex) MatchString(text string) (bool, error) {
	return c.re.MatchString(text)
}

// translatePythonRegex aligns Python re constructs with regexp2 while keeping
// regexp2's native (?i) intact for named groups, backreferences, and hex escapes:
// - (?P<name>...) -> (?<name>...) (copying group name verbatim), (?P=name) -> \k<name>
// - \Z -> \z
// - Strips Python-only (?a)/(?u) flags from engine directives
// - Under (?i) without (?a): adds Python's extra non-ASCII foldings (İ/ı, K, ſ)
// - Under (?a): wraps generated ASCII \w/\W/\d/\D/\s/\S/\b/\B (and literal i/k under (?ai))
//   in (?-i:...) so regexp2 never Unicode-folds İ/K into ASCII classes or boundaries.
func translatePythonRegex(pat string) string {
	var b strings.Builder
	b.Grow(len(pat) + 32)
	stack := []regexFlagState{{ic: false, ascii: false}}
	cur := func() regexFlagState { return stack[len(stack)-1] }

	for i := 0; i < len(pat); {
		ch := pat[i]
		if ch == '\\' {
			if i+1 >= len(pat) {
				b.WriteByte(ch)
				i++
				continue
			}
			next := pat[i+1]
			if next == 'Z' {
				b.WriteString(`\z`)
				i += 2
				continue
			}
			if cur().ascii {
				if repl, ok := asciiOutsideEscape(next); ok {
					b.WriteString(repl)
					i += 2
					continue
				}
			}
			end := skipEscape(pat, i)
			b.WriteString(pat[i:end])
			i = end
			continue
		}

		switch ch {
		case '[':
			end := scanCharClassEnd(pat, i)
			b.WriteString(translateCharClass(pat[i:end], cur()))
			i = end
		case '(':
			if strings.HasPrefix(pat[i:], "(?P<") {
				if gt := strings.IndexByte(pat[i+4:], '>'); gt >= 0 {
					b.WriteString("(?<")
					b.WriteString(pat[i+4 : i+4+gt+1])
					stack = append(stack, cur())
					i += 4 + gt + 1
					continue
				}
			}
			if strings.HasPrefix(pat[i:], "(?P=") {
				if rp := strings.IndexByte(pat[i+4:], ')'); rp >= 0 {
					b.WriteString(`\k<` + pat[i+4:i+4+rp] + `>`)
					i += 4 + rp + 1
					continue
				}
			}
			if strings.HasPrefix(pat[i:], "(?<") && !strings.HasPrefix(pat[i:], "(?<=") && !strings.HasPrefix(pat[i:], "(?<!") {
				if gt := strings.IndexByte(pat[i+3:], '>'); gt >= 0 {
					b.WriteString(pat[i : i+3+gt+1])
					stack = append(stack, cur())
					i += 3 + gt + 1
					continue
				}
			}
			if strings.HasPrefix(pat[i:], "(?") {
				consumed, emitted, nextState, scoped := parseInlineFlags(pat, i, cur())
				if consumed > 0 {
					if scoped {
						stack = append(stack, nextState)
					} else {
						stack[len(stack)-1] = nextState
					}
					b.WriteString(emitted)
					i += consumed
					continue
				}
			}
			stack = append(stack, cur())
			b.WriteByte(ch)
			i++
		case ')':
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			b.WriteByte(ch)
			i++
		default:
			st := cur()
			if st.ic {
				if st.ascii {
					if isolated := isolatedASCIILiteral(ch); isolated != "" {
						b.WriteString(isolated)
						i++
						continue
					}
				} else if expanded := expandedLiteralForByte(ch); expanded != "" {
					b.WriteString(expanded)
					i++
					continue
				}
			}
			b.WriteByte(ch)
			i++
		}
	}
	return b.String()
}

func scanCharClassEnd(pat string, start int) int {
	i := start + 1
	if i < len(pat) && pat[i] == '^' {
		i++
	}
	if i < len(pat) && pat[i] == ']' {
		i++
	}
	for i < len(pat) {
		if pat[i] == '\\' {
			i = skipEscape(pat, i)
			continue
		}
		if pat[i] == ']' {
			return i + 1
		}
		i++
	}
	return len(pat)
}

func classHasASCIIEscape(cls string) bool {
	for i := 1; i+1 < len(cls); i++ {
		if cls[i] == '\\' {
			switch cls[i+1] {
			case 'w', 'W', 'd', 'D', 's', 'S':
				return true
			}
			i = skipEscape(cls, i) - 1
		}
	}
	return false
}

func translateCharClass(cls string, st regexFlagState) string {
	if len(cls) < 2 || cls[len(cls)-1] != ']' {
		return cls
	}
	innerStart := 1
	negated := false
	if innerStart < len(cls)-1 && cls[innerStart] == '^' {
		negated = true
		innerStart++
	}
	inner := cls[innerStart : len(cls)-1]
	isolate := st.ascii && classHasASCIIEscape(cls)

	var b strings.Builder
	if isolate {
		b.WriteString("(?-i:")
	}
	b.WriteByte('[')
	if negated {
		b.WriteByte('^')
	}
	for i := 0; i < len(inner); {
		if inner[i] == '\\' {
			if i+1 < len(inner) && st.ascii {
				if repl, ok := asciiClassEscape(inner[i+1]); ok {
					b.WriteString(repl)
					i += 2
					continue
				}
			}
			end := skipEscape(inner, i)
			b.WriteString(inner[i:end])
			i = end
			continue
		}
		if i+2 < len(inner) && inner[i+1] == '-' && inner[i+2] != '\\' {
			lo, hi := inner[i], inner[i+2]
			b.WriteString(inner[i : i+3])
			if st.ic {
				if isolate {
					b.WriteString(asciiCaseCounterpartRange(lo, hi))
				} else if !st.ascii {
					b.WriteString(extraFoldingsForRange(lo, hi))
				}
			}
			i += 3
			continue
		}
		ch := inner[i]
		b.WriteByte(ch)
		if st.ic {
			if isolate {
				if cp, ok := asciiCaseCounterpartByte(ch); ok {
					b.WriteByte(cp)
				}
			} else if !st.ascii {
				b.WriteString(extraFoldingsForByte(ch))
			}
		}
		i++
	}
	b.WriteByte(']')
	if isolate {
		b.WriteByte(')')
	}
	return b.String()
}

func skipEscape(pat string, pos int) int {
	if pos+1 >= len(pat) {
		return len(pat)
	}
	switch pat[pos+1] {
	case 'u':
		if pos+6 <= len(pat) {
			return pos + 6
		}
	case 'U':
		if pos+10 <= len(pat) {
			return pos + 10
		}
	case 'x':
		if pos+4 <= len(pat) {
			return pos + 4
		}
	}
	return pos + 2
}

func asciiClassEscape(ch byte) (string, bool) {
	switch ch {
	case 'w':
		return `A-Za-z0-9_`, true
	case 'W':
		return `\x00-\x2f\x3a-\x40\x5b-\x5e\x60\x7b-` + "\U0010ffff", true
	case 'd':
		return `0-9`, true
	case 'D':
		return `\x00-\x2f\x3a-` + "\U0010ffff", true
	case 's':
		return " \t\n\r\f\v", true
	case 'S':
		return `\x00-\x08\x0e-\x1f\x21-` + "\U0010ffff", true
	default:
		return "", false
	}
}

func asciiOutsideEscape(ch byte) (string, bool) {
	switch ch {
	case 'w':
		return `(?-i:[A-Za-z0-9_])`, true
	case 'W':
		return `(?-i:[^A-Za-z0-9_])`, true
	case 'd':
		return `(?-i:[0-9])`, true
	case 'D':
		return `(?-i:[^0-9])`, true
	case 's':
		return "(?-i:[ \t\n\r\f\v])", true
	case 'S':
		return "(?-i:[^ \t\n\r\f\v])", true
	case 'b':
		return `(?-i:(?:(?<=[A-Za-z0-9_])(?![A-Za-z0-9_])|(?<![A-Za-z0-9_])(?=[A-Za-z0-9_])))`, true
	case 'B':
		return `(?-i:(?:(?<=[A-Za-z0-9_])(?=[A-Za-z0-9_])|(?<![A-Za-z0-9_])(?![A-Za-z0-9_])))`, true
	default:
		return "", false
	}
}

func parseInlineFlags(pat string, start int, cur regexFlagState) (int, string, regexFlagState, bool) {
	j := start + 2
	if j >= len(pat) {
		return 0, "", cur, false
	}
	next := cur
	neg := false
	seenFlag := false
	var posFlags, negFlags strings.Builder
	for j < len(pat) {
		c := pat[j]
		switch c {
		case 'i':
			next.ic = !neg
			seenFlag = true
			appendFlag(&posFlags, &negFlags, neg, c)
		case 'a':
			next.ascii = !neg
			seenFlag = true
		case 'u':
			if !neg {
				next.ascii = false
			}
			seenFlag = true
		case 'm', 's', 'x':
			seenFlag = true
			appendFlag(&posFlags, &negFlags, neg, c)
		case 'L':
			seenFlag = true
		case '-':
			if neg {
				return 0, "", cur, false
			}
			neg = true
		case ')':
			if !seenFlag {
				return 0, "", cur, false
			}
			return j + 1 - start, buildInlineFlagGroup(posFlags.String(), negFlags.String(), false), next, false
		case ':':
			if !seenFlag {
				return 0, "", cur, false
			}
			return j + 1 - start, buildInlineFlagGroup(posFlags.String(), negFlags.String(), true), next, true
		default:
			return 0, "", cur, false
		}
		j++
	}
	return 0, "", cur, false
}

func appendFlag(pos, neg *strings.Builder, isNeg bool, ch byte) {
	if isNeg {
		neg.WriteByte(ch)
	} else {
		pos.WriteByte(ch)
	}
}

func buildInlineFlagGroup(pos, neg string, scoped bool) string {
	flags := pos
	if neg != "" {
		flags += "-" + neg
	}
	if scoped {
		return "(?" + flags + ":"
	}
	if flags == "" {
		return ""
	}
	return "(?" + flags + ")"
}

// isolatedASCIILiteral blocks the only two non-ASCII code points (İ, K) that
// regexp2's native (?i) folds into ASCII letters.
func isolatedASCIILiteral(ch byte) string {
	switch ch {
	case 'i', 'I':
		return `(?-i:[iI])`
	case 'k', 'K':
		return `(?-i:[kK])`
	default:
		return ""
	}
}

func asciiCaseCounterpartByte(ch byte) (byte, bool) {
	if ch >= 'a' && ch <= 'z' {
		return ch - ('a' - 'A'), true
	}
	if ch >= 'A' && ch <= 'Z' {
		return ch + ('a' - 'A'), true
	}
	return 0, false
}

func asciiCaseCounterpartRange(lo, hi byte) string {
	if lo > hi {
		return ""
	}
	var out strings.Builder
	if a, b := max(lo, byte('a')), min(hi, byte('z')); a <= b {
		out.WriteByte(a - ('a' - 'A'))
		if a < b {
			out.WriteByte('-')
			out.WriteByte(b - ('a' - 'A'))
		}
	}
	if a, b := max(lo, byte('A')), min(hi, byte('Z')); a <= b {
		out.WriteByte(a + ('a' - 'A'))
		if a < b {
			out.WriteByte('-')
			out.WriteByte(b + ('a' - 'A'))
		}
	}
	return out.String()
}

func extraFoldingsForByte(ch byte) string {
	switch ch {
	case 'i', 'I':
		return `\u0130\u0131`
	case 'k', 'K':
		return `\u212a`
	case 's', 'S':
		return `\u017f`
	default:
		return ""
	}
}

func extraFoldingsForRange(lo, hi byte) string {
	if lo > hi {
		return ""
	}
	var out strings.Builder
	contains := func(a, b byte) bool {
		return (lo <= a && a <= hi) || (lo <= b && b <= hi)
	}
	if contains('i', 'I') {
		out.WriteString(`\u0130\u0131`)
	}
	if contains('k', 'K') {
		out.WriteString(`\u212a`)
	}
	if contains('s', 'S') {
		out.WriteString(`\u017f`)
	}
	return out.String()
}

func expandedLiteralForByte(ch byte) string {
	switch ch {
	case 'i', 'I':
		return `[iI\u0130\u0131]`
	case 'k', 'K':
		return `[kK\u212a]`
	case 's', 'S':
		return `[sS\u017f]`
	default:
		return ""
	}
}
