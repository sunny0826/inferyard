package scoring

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
)

const regexMatchTimeout = 2 * time.Second

// CompiledRegex wraps a pure-Go PCRE-compatible regexp2 engine with Python re semantics.
type CompiledRegex struct {
	raw string
	re  *regexp2.Regexp
}

type regexFlagState struct {
	ic      bool
	ascii   bool
	verbose bool
}

// CompilePythonRegex compiles a Python re pattern with re.MULTILINE semantics under CGO_ENABLED=0.
func CompilePythonRegex(pattern string) (*CompiledRegex, error) {
	translated, err := translatePythonRegex(pattern)
	if err != nil {
		return nil, fmt.Errorf("compile regex %q: %w", pattern, err)
	}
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
// regexp2's native (?i) intact for named groups, backreferences, and ASCII hex escapes.
func translatePythonRegex(pat string) (string, error) {
	var b strings.Builder
	b.Grow(len(pat) + 32)
	stack := []regexFlagState{{ic: false, ascii: false}}
	cur := func() regexFlagState { return stack[len(stack)-1] }

	for i := 0; i < len(pat); {
		ch := pat[i]
		if ch == '\\' {
			i = emitOutsideEscape(&b, pat, i, cur())
			continue
		}
		switch ch {
		case '#':
			if cur().verbose {
				if nl := strings.IndexByte(pat[i:], '\n'); nl >= 0 {
					b.WriteString(pat[i : i+nl+1])
					i += nl + 1
				} else {
					b.WriteString(pat[i:])
					i = len(pat)
				}
				continue
			}
			i = emitOutsideLiteral(&b, pat, i, cur())
		case '[':
			end := scanCharClassEnd(pat, i)
			cls, err := translateCharClass(pat[i:end], cur())
			if err != nil {
				return "", err
			}
			b.WriteString(cls)
			i = end
		case '(':
			i = emitParenConstruct(&b, pat, i, &stack)
		case ')':
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			b.WriteByte(ch)
			i++
		default:
			i = emitOutsideLiteral(&b, pat, i, cur())
		}
	}
	return b.String(), nil
}

func emitOutsideEscape(b *strings.Builder, pat string, i int, st regexFlagState) int {
	if i+1 >= len(pat) {
		b.WriteByte('\\')
		return i + 1
	}
	next := pat[i+1]
	if next == 'Z' {
		b.WriteString(`\z`)
		return i + 2
	}
	if st.ascii {
		if repl, ok := asciiOutsideEscape(next); ok {
			b.WriteString(repl)
			return i + 2
		}
	}
	end := skipEscape(pat, i)
	raw := pat[i:end]
	if st.ic {
		if r, ok := decodeHexUnicodeEscape(raw); ok {
			if st.ascii {
				if isolated := isolatedASCIIRune(r, raw); isolated != "" {
					b.WriteString(isolated)
					return end
				}
			} else if r < 0x80 {
				if expanded := expandedLiteralForByte(byte(r)); expanded != "" {
					b.WriteString(expanded)
					return end
				}
			}
		}
	}
	b.WriteString(raw)
	return end
}

func emitParenConstruct(b *strings.Builder, pat string, i int, stack *[]regexFlagState) int {
	cur := (*stack)[len(*stack)-1]
	if strings.HasPrefix(pat[i:], "(?#") {
		if end := scanCommentGroupEnd(pat, i); end > i {
			b.WriteString("(?#)")
			return end
		}
	}
	if strings.HasPrefix(pat[i:], "(?(") {
		if rp := strings.IndexByte(pat[i+3:], ')'); rp >= 0 {
			b.WriteString(pat[i : i+3+rp+1])
			*stack = append(*stack, cur)
			return i + 3 + rp + 1
		}
	}
	if strings.HasPrefix(pat[i:], "(?P<") {
		if gt := strings.IndexByte(pat[i+4:], '>'); gt >= 0 {
			b.WriteString("(?<")
			b.WriteString(pat[i+4 : i+4+gt+1])
			*stack = append(*stack, cur)
			return i + 4 + gt + 1
		}
	}
	if strings.HasPrefix(pat[i:], "(?P=") {
		if rp := strings.IndexByte(pat[i+4:], ')'); rp >= 0 {
			b.WriteString(`\k<` + pat[i+4:i+4+rp] + `>`)
			return i + 4 + rp + 1
		}
	}
	if strings.HasPrefix(pat[i:], "(?<") && !strings.HasPrefix(pat[i:], "(?<=") && !strings.HasPrefix(pat[i:], "(?<!") {
		if gt := strings.IndexByte(pat[i+3:], '>'); gt >= 0 {
			b.WriteString(pat[i : i+3+gt+1])
			*stack = append(*stack, cur)
			return i + 3 + gt + 1
		}
	}
	if strings.HasPrefix(pat[i:], "(?") {
		consumed, emitted, nextState, scoped := parseInlineFlags(pat, i, cur)
		if consumed > 0 {
			if scoped {
				*stack = append(*stack, nextState)
			} else {
				(*stack)[len(*stack)-1] = nextState
			}
			b.WriteString(emitted)
			return i + consumed
		}
	}
	*stack = append(*stack, cur)
	b.WriteByte('(')
	return i + 1
}

func emitOutsideLiteral(b *strings.Builder, pat string, i int, st regexFlagState) int {
	r, size := utf8.DecodeRuneInString(pat[i:])
	if st.ic {
		if st.ascii {
			if isolated := isolatedASCIIRune(r, pat[i:i+size]); isolated != "" {
				b.WriteString(isolated)
				return i + size
			}
		} else if r < 0x80 {
			if expanded := expandedLiteralForByte(byte(r)); expanded != "" {
				b.WriteString(expanded)
				return i + size
			}
		}
	}
	b.WriteString(pat[i : i+size])
	return i + size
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
		case 'x':
			next.verbose = !neg
			seenFlag = true
			appendFlag(&posFlags, &negFlags, neg, c)
		case 'm', 's':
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

func scanCommentGroupEnd(pat string, start int) int {
	for j := start + 3; j < len(pat); j++ {
		if pat[j] == '\\' && j+1 < len(pat) {
			j++
			continue
		}
		if pat[j] == ')' {
			return j + 1
		}
	}
	return -1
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
