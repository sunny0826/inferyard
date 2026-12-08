//go:build ui_debug && !release

package pages

import (
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
)

type syntaxPalette struct {
	keyword, str, number, typ, comment, key ui.Color
}

func codeSyntaxPalette(dark bool) syntaxPalette {
	if dark {
		return syntaxPalette{
			keyword: ui.Hex("#c4b5fd"),
			str:     ui.Hex("#6ee7b7"),
			number:  ui.Hex("#fcd34d"),
			typ:     ui.Hex("#93c5fd"),
			comment: ui.Hex("#6c7789"),
			key:     ui.Hex("#93c5fd"),
		}
	}
	return syntaxPalette{
		keyword: ui.Hex("#6d28d9"),
		str:     ui.Hex("#0f766e"),
		number:  ui.Hex("#b45309"),
		typ:     ui.Hex("#1d4ed8"),
		comment: ui.Hex("#64748b"),
		key:     ui.Hex("#1d4ed8"),
	}
}

var syntaxKeywords = map[string]bool{
	"func": true, "type": true, "struct": true, "interface": true, "return": true, "if": true, "else": true,
	"for": true, "range": true, "defer": true, "go": true, "select": true, "case": true, "switch": true,
	"package": true, "import": true, "var": true, "const": true, "map": true, "chan": true, "default": true,
	"def": true, "class": true, "async": true, "await": true, "from": true, "as": true, "with": true,
	"let": true, "export": true, "function": true, "fn": true, "pub": true, "impl": true, "match": true,
	"true": true, "false": true, "nil": true, "null": true, "None": true, "True": true, "False": true,
}

var syntaxTypes = map[string]bool{
	"string": true, "int": true, "int64": true, "int32": true, "uint64": true, "float64": true, "float32": true,
	"bool": true, "byte": true, "rune": true, "error": true, "any": true, "context": true, "Context": true,
	"number": true, "boolean": true, "void": true, "Promise": true, "String": true,
}

func highlightCodeSpans(code, lang string, dark bool, baseFg ui.Color) []ui.Span {
	pal := codeSyntaxPalette(dark)
	isJSON := strings.EqualFold(strings.TrimSpace(lang), "json")
	isHashComment := strings.EqualFold(lang, "python") || strings.EqualFold(lang, "py") ||
		strings.EqualFold(lang, "bash") || strings.EqualFold(lang, "sh") || strings.EqualFold(lang, "yaml")
	var spans []ui.Span
	var plain strings.Builder
	flush := func() {
		if plain.Len() > 0 {
			spans = append(spans, ui.Span{Text: plain.String(), Color: baseFg})
			plain.Reset()
		}
	}
	n := len(code)
	for i := 0; i < n; {
		if !isJSON && i+1 < n && code[i] == '/' && code[i+1] == '/' {
			flush()
			end := strings.IndexByte(code[i:], '\n')
			if end < 0 {
				end = n - i
			}
			spans = append(spans, ui.Span{Text: code[i : i+end], Color: pal.comment, Italic: true})
			i += end
			continue
		}
		if isHashComment && code[i] == '#' {
			flush()
			end := strings.IndexByte(code[i:], '\n')
			if end < 0 {
				end = n - i
			}
			spans = append(spans, ui.Span{Text: code[i : i+end], Color: pal.comment, Italic: true})
			i += end
			continue
		}
		if code[i] == '"' || code[i] == '\'' || code[i] == '`' {
			quote := code[i]
			j := i + 1
			for j < n {
				if code[j] == '\\' && quote != '`' && j+1 < n {
					j += 2
					continue
				}
				if code[j] == quote {
					j++
					break
				}
				if code[j] == '\n' && quote != '`' {
					break
				}
				j++
			}
			flush()
			col := pal.str
			if isJSON && quote == '"' {
				rest := strings.TrimLeft(code[j:], " \t")
				if strings.HasPrefix(rest, ":") {
					col = pal.key
				}
			}
			spans = append(spans, ui.Span{Text: code[i:j], Color: col})
			i = j
			continue
		}
		if code[i] >= '0' && code[i] <= '9' && (i == 0 || !isIdentByte(code[i-1])) {
			j := i + 1
			for j < n && ((code[j] >= '0' && code[j] <= '9') || code[j] == '.' || code[j] == '_') {
				j++
			}
			flush()
			spans = append(spans, ui.Span{Text: code[i:j], Color: pal.number})
			i = j
			continue
		}
		if isIdentStart(code[i]) {
			j := i + 1
			for j < n && isIdentByte(code[j]) {
				j++
			}
			word := code[i:j]
			if syntaxKeywords[word] {
				flush()
				spans = append(spans, ui.Span{Text: word, Color: pal.keyword, Weight: 500})
			} else if syntaxTypes[word] || (len(word) > 1 && unicode.IsUpper(rune(word[0])) && !isJSON) {
				flush()
				spans = append(spans, ui.Span{Text: word, Color: pal.typ})
			} else {
				plain.WriteString(word)
			}
			i = j
			continue
		}
		plain.WriteByte(code[i])
		i++
	}
	flush()
	if len(spans) == 0 {
		return []ui.Span{{Text: code, Color: baseFg}}
	}
	return spans
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentByte(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}
