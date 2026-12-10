package scoring

import (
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

type classAtom struct {
	raw    string
	r      rune
	isChar bool
	next   int
}

func readClassAtom(inner string, pos int) classAtom {
	if inner[pos] == '\\' {
		end := skipEscape(inner, pos)
		raw := inner[pos:end]
		if r, ok := decodeHexUnicodeEscape(raw); ok {
			return classAtom{raw: raw, r: r, isChar: true, next: end}
		}
		return classAtom{raw: raw, next: end}
	}
	r, size := utf8.DecodeRuneInString(inner[pos:])
	return classAtom{raw: inner[pos : pos+size], r: r, isChar: true, next: pos + size}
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
		if inner[i] == '\\' && i+1 < len(inner) && st.ascii {
			if repl, ok := asciiClassEscape(inner[i+1]); ok {
				b.WriteString(repl)
				i += 2
				continue
			}
		}
		lo := readClassAtom(inner, i)
		if lo.isChar && lo.next+1 < len(inner) && inner[lo.next] == '-' {
			hi := readClassAtom(inner, lo.next+1)
			if hi.isChar {
				b.WriteString(lo.raw)
				b.WriteByte('-')
				b.WriteString(hi.raw)
				if st.ic && lo.r < 0x80 && hi.r < 0x80 {
					if isolate {
						b.WriteString(asciiCaseCounterpartRange(byte(lo.r), byte(hi.r)))
					} else if !st.ascii {
						b.WriteString(extraFoldingsForRange(byte(lo.r), byte(hi.r)))
					}
				}
				i = hi.next
				continue
			}
		}
		b.WriteString(lo.raw)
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
	return b.String()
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
