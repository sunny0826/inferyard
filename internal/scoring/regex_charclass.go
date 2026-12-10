package scoring

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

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
			i = skipClassEscape(pat, i)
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

type classAtom struct {
	raw       string
	r         rune
	isChar    bool
	shorthand bool
	next      int
}

func readClassAtom(inner string, pos int) classAtom {
	if inner[pos] == '\\' {
		end := skipClassEscape(inner, pos)
		raw := inner[pos:end]
		if len(raw) == 2 {
			switch raw[1] {
			case 'd', 'D', 'w', 'W', 's', 'S':
				return classAtom{raw: raw, shorthand: true, next: end}
			}
		}
		if r, ok := decodeClassEscape(raw); ok {
			return classAtom{raw: raw, r: r, isChar: true, next: end}
		}
		return classAtom{raw: raw, next: end}
	}
	r, size := utf8.DecodeRuneInString(inner[pos:])
	return classAtom{raw: inner[pos : pos+size], r: r, isChar: true, next: pos + size}
}

func safeClassLiteralRaw(atom classAtom) string {
	switch atom.raw {
	case "-", "]", "[", "^":
		return `\` + atom.raw
	default:
		return atom.raw
	}
}

func safeClassRangeEndpointRaw(atom classAtom) string {
	switch atom.r {
	case '-':
		return `\x2d`
	case ']':
		return `\x5d`
	case '[':
		return `\x5b`
	case '^':
		return `\x5e`
	default:
		return atom.raw
	}
}

func translateCharClass(cls string, st regexFlagState) (string, error) {
	if len(cls) < 2 || cls[len(cls)-1] != ']' {
		return cls, nil
	}
	innerStart := 1
	negated := false
	if innerStart < len(cls)-1 && cls[innerStart] == '^' {
		negated = true
		innerStart++
	}
	inner := cls[innerStart : len(cls)-1]
	isolate := st.ascii && (st.ic || classHasASCIIEscape(cls))

	var b strings.Builder
	if isolate {
		b.WriteString("(?-i:")
	}
	b.WriteByte('[')
	if negated {
		b.WriteByte('^')
	}
	for i := 0; i < len(inner); {
		lo := readClassAtom(inner, i)
		if lo.shorthand {
			if lo.next+1 < len(inner) && inner[lo.next] == '-' {
				hi := readClassAtom(inner, lo.next+1)
				return "", fmt.Errorf("bad character range %s-%s", lo.raw, hi.raw)
			}
			if st.ascii {
				if repl, ok := asciiClassEscape(lo.raw[1]); ok {
					b.WriteString(repl)
					i = lo.next
					continue
				}
			}
			b.WriteString(lo.raw)
			i = lo.next
			continue
		}
		if lo.isChar && lo.next+1 < len(inner) && inner[lo.next] == '-' {
			hi := readClassAtom(inner, lo.next+1)
			if hi.shorthand {
				return "", fmt.Errorf("bad character range %s-%s", lo.raw, hi.raw)
			}
			if hi.isChar {
				b.WriteString(safeClassRangeEndpointRaw(lo))
				b.WriteByte('-')
				b.WriteString(safeClassRangeEndpointRaw(hi))
				if st.ic {
					if isolate {
						b.WriteString(asciiCaseCounterpartRange(lo.r, hi.r))
					} else if !st.ascii {
						b.WriteString(extraFoldingsForRange(lo.r, hi.r))
					}
				}
				i = hi.next
				continue
			}
		}
		b.WriteString(safeClassLiteralRaw(lo))
		if st.ic && lo.isChar && lo.r < 0x80 {
			if isolate {
				if cp, ok := asciiCaseCounterpartByte(byte(lo.r)); ok {
					b.WriteByte(cp)
				}
			} else if !st.ascii {
				b.WriteString(extraFoldingsForByte(byte(lo.r)))
			}
		}
		i = lo.next
	}
	b.WriteByte(']')
	if isolate {
		b.WriteByte(')')
	}
	return b.String(), nil
}

func decodeHexUnicodeEscape(raw string) (rune, bool) {
	if len(raw) == 4 && raw[0] == '\\' && raw[1] == 'x' {
		v, err := strconv.ParseUint(raw[2:], 16, 32)
		return rune(v), err == nil
	}
	if len(raw) == 6 && raw[0] == '\\' && raw[1] == 'u' {
		v, err := strconv.ParseUint(raw[2:], 16, 32)
		return rune(v), err == nil
	}
	if len(raw) == 10 && raw[0] == '\\' && raw[1] == 'U' {
		v, err := strconv.ParseUint(raw[2:], 16, 32)
		return rune(v), err == nil
	}
	return 0, false
}

func decodeClassEscape(raw string) (rune, bool) {
	if len(raw) < 2 || raw[0] != '\\' {
		return 0, false
	}
	if r, ok := decodeHexUnicodeEscape(raw); ok {
		return r, true
	}
	next := raw[1]
	if next >= '0' && next <= '7' {
		v, err := strconv.ParseUint(raw[1:], 8, 32)
		if err == nil && v <= 0o377 {
			return rune(v), true
		}
		return 0, false
	}
	if len(raw) == 2 {
		switch next {
		case 'a':
			return '\a', true
		case 'b':
			return '\b', true
		case 'f':
			return '\f', true
		case 'n':
			return '\n', true
		case 'r':
			return '\r', true
		case 't':
			return '\t', true
		case 'v':
			return '\v', true
		case 'd', 'D', 'w', 'W', 's', 'S':
			return 0, false
		}
		if (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') || (next >= '0' && next <= '9') {
			return 0, false
		}
		return rune(next), true
	}
	r, size := utf8.DecodeRuneInString(raw[1:])
	if size == len(raw)-1 && r != utf8.RuneError {
		return r, true
	}
	return 0, false
}

func skipClassEscape(pat string, pos int) int {
	if pos+1 >= len(pat) {
		return len(pat)
	}
	if next := pat[pos+1]; next >= '0' && next <= '7' {
		end := pos + 2
		for end < len(pat) && end < pos+4 && pat[end] >= '0' && pat[end] <= '7' {
			end++
		}
		return end
	}
	return skipEscape(pat, pos)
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
	_, size := utf8.DecodeRuneInString(pat[pos+1:])
	return pos + 1 + size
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

// isolatedASCIIRune isolates literals that regexp2's native (?i) would fold across
// Unicode under (?ai): ASCII i/k (which fold to İ/K) and any non-ASCII rune (e.g. é/É).
func isolatedASCIIRune(r rune, raw string) string {
	if r >= 0x80 {
		return "(?-i:" + raw + ")"
	}
	switch r {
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

func asciiCaseCounterpartRange(lo, hi rune) string {
	if lo > hi {
		return ""
	}
	var out strings.Builder
	if a, b := max(lo, 'a'), min(hi, 'z'); a <= b {
		out.WriteByte(byte(a - ('a' - 'A')))
		if a < b {
			out.WriteByte('-')
			out.WriteByte(byte(b - ('a' - 'A')))
		}
	}
	if a, b := max(lo, 'A'), min(hi, 'Z'); a <= b {
		out.WriteByte(byte(a + ('a' - 'A')))
		if a < b {
			out.WriteByte('-')
			out.WriteByte(byte(b + ('a' - 'A')))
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

func extraFoldingsForRange(lo, hi rune) string {
	if lo > hi {
		return ""
	}
	var out strings.Builder
	contains := func(a, b rune) bool {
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
