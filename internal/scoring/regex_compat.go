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

// translatePythonRegex aligns Python re constructs with regexp2:
// - (?P<name>...) -> (?<name>...) and (?P=name) -> \k<name>
// - \Z -> \z (strict end-of-string in Python)
// - Active (?i) Unicode foldings for ASCII letters matching non-ASCII code points:
//   i/I <-> U+0130(İ), U+0131(ı); k/K <-> U+212A(K); s/S <-> U+017F(ſ).
func translatePythonRegex(pat string) string {
	var b strings.Builder
	b.Grow(len(pat) + 32)
	// Flag stack tracks (ignoreCase, asciiOnly) per paren group.
	stack := []regexFlagState{{ic: false, ascii: false}}
	cur := func() regexFlagState { return stack[len(stack)-1] }
	inClass := false
	classStart := false

	for i := 0; i < len(pat); {
		ch := pat[i]
		if ch == '\\' {
			if i+1 >= len(pat) {
				b.WriteByte(ch)
				i++
				continue
			}
			next := pat[i+1]
			if !inClass && next == 'Z' {
				b.WriteString(`\z`)
				i += 2
				continue
			}
			if cur().ascii {
				if asciiRepl, ok := asciiEscapeReplacement(next, inClass); ok {
					b.WriteString(asciiRepl)
					i += 2
					classStart = false
					continue
				}
			}
			// Preserve escaped sequence verbatim (\uXXXX, \xXX, \d, \s, \w, etc.)
			end := skipEscape(pat, i)
			b.WriteString(pat[i:end])
			i = end
			classStart = false
			continue
		}

		if inClass {
			if ch == ']' && !classStart {
				inClass = false
				b.WriteByte(ch)
				i++
				continue
			}
			classStart = false
			// Handle character range a-z inside class under (?i).
			if i+2 < len(pat) && pat[i+1] == '-' && pat[i+2] != ']' && pat[i+2] != '\\' {
				lo, hi := pat[i], pat[i+2]
				b.WriteString(pat[i : i+3])
				st := cur()
				if st.ic {
					if st.ascii {
						b.WriteString(asciiCaseCounterpartRange(lo, hi))
					} else {
						b.WriteString(extraFoldingsForRange(lo, hi))
					}
				}
				i += 3
				continue
			}
			st := cur()
			if st.ic {
				if st.ascii {
					if cp, ok := asciiCaseCounterpartByte(ch); ok {
						b.WriteByte(ch)
						b.WriteByte(cp)
						i++
						continue
					}
				} else if extra := extraFoldingsForByte(ch); extra != "" {
					b.WriteByte(ch)
					b.WriteString(extra)
					i++
					continue
				}
			}
			b.WriteByte(ch)
			i++
			continue
		}

		switch ch {
		case '[':
			inClass = true
			classStart = true
			b.WriteByte(ch)
			i++
			if i < len(pat) && pat[i] == '^' {
				b.WriteByte('^')
				i++
			}
		case '(':
			if strings.HasPrefix(pat[i:], "(?P<") {
				b.WriteString("(?<")
				stack = append(stack, cur())
				i += 4
				continue
			}
			if strings.HasPrefix(pat[i:], "(?P=") {
				closeIdx := strings.IndexByte(pat[i+4:], ')')
				if closeIdx >= 0 {
					name := pat[i+4 : i+4+closeIdx]
					b.WriteString(`\k<` + name + `>`)
					i += 4 + closeIdx + 1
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
					if cp, ok := asciiCaseCounterpartByte(ch); ok {
						b.WriteByte('[')
						b.WriteByte(ch)
						b.WriteByte(cp)
						b.WriteByte(']')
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

func asciiEscapeReplacement(ch byte, inClass bool) (string, bool) {
	if inClass {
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
	switch ch {
	case 'w':
		return `[A-Za-z0-9_]`, true
	case 'W':
		return `[^A-Za-z0-9_]`, true
	case 'd':
		return `[0-9]`, true
	case 'D':
		return `[^0-9]`, true
	case 's':
		return "[ \t\n\r\f\v]", true
	case 'S':
		return "[^ \t\n\r\f\v]", true
	case 'b':
		return `(?:(?<=[A-Za-z0-9_])(?![A-Za-z0-9_])|(?<![A-Za-z0-9_])(?=[A-Za-z0-9_]))`, true
	case 'B':
		return `(?:(?<=[A-Za-z0-9_])(?=[A-Za-z0-9_])|(?<![A-Za-z0-9_])(?![A-Za-z0-9_]))`, true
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
			applyEngineIgnoreCase(&posFlags, &negFlags, cur, next)
			return j + 1 - start, buildInlineFlagGroup(posFlags.String(), negFlags.String(), false), next, false
		case ':':
			if !seenFlag {
				return 0, "", cur, false
			}
			applyEngineIgnoreCase(&posFlags, &negFlags, cur, next)
			return j + 1 - start, buildInlineFlagGroup(posFlags.String(), negFlags.String(), true), next, true
		default:
			return 0, "", cur, false
		}
		j++
	}
	return 0, "", cur, false
}

// applyEngineIgnoreCase enables regexp2's Unicode (?i) only when ic && !ascii.
// Under ascii mode, ASCII case-insensitivity is expanded explicitly so regexp2
// never folds Unicode characters (e.g. U+0131 ı, U+212A K) into ASCII classes.
func applyEngineIgnoreCase(pos, neg *strings.Builder, prev, next regexFlagState) {
	prevEngineIC := prev.ic && !prev.ascii
	nextEngineIC := next.ic && !next.ascii
	if nextEngineIC && !prevEngineIC {
		pos.WriteByte('i')
	} else if !nextEngineIC && prevEngineIC {
		neg.WriteByte('i')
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
