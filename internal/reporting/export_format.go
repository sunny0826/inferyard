package reporting

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"inferyard/internal/contracts/canonicaljson"
)

// FlatRows flattens each metric observation in analysis for tabular CSV/Markdown export,
// matching cli/src/inferyard/reporting/export.py:flat_rows.
func FlatRows(analysisDoc map[string]any) []map[string]any {
	aid := analysisDoc["analysis_id"]
	metrics := asMapSlice(analysisDoc["metrics"])
	rows := make([]map[string]any, 0, len(metrics))
	for _, metric := range metrics {
		row := make(map[string]any, len(metric)+4)
		row["export_analysis_id"] = aid
		for k, v := range metric {
			if k == "group" {
				continue
			}
			row[k] = v
		}
		for gk, gv := range asMap(metric["group"]) {
			row["group_"+gk] = gv
		}
		rows = append(rows, row)
	}
	return rows
}

// FormatScalar formats a single JSON scalar/composite value identically to export.py:scalar.
func FormatScalar(value any) (string, error) {
	if value == nil {
		return "", nil
	}
	switch v := value.(type) {
	case string:
		return v, nil
	case bool:
		if v {
			return "true", nil
		}
		return "false", nil
	case int:
		return strconv.FormatInt(int64(v), 10), nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	case int32:
		return strconv.FormatInt(int64(v), 10), nil
	case float64, float32:
		b, err := canonicaljson.Marshal(v, canonicaljson.Options{})
		if err != nil {
			return "", err
		}
		return string(b), nil
	case json.Number:
		s := string(v)
		if strings.ContainsAny(s, ".eE") {
			b, err := canonicaljson.Marshal(v, canonicaljson.Options{})
			if err != nil {
				return "", err
			}
			return string(b), nil
		}
		return s, nil
	case map[string]any, []any, []string, []map[string]any:
		b, err := canonicaljson.Marshal(v, canonicaljson.Options{})
		if err != nil {
			return "", err
		}
		return string(b), nil
	default:
		return fmt.Sprint(v), nil
	}
}

func isPythonSpace(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	return r == 0x1c || r == 0x1d || r == 0x1e || r == 0x1f
}

// CSVCell applies export.py:csv_cell formula-injection neutralization to string values.
func CSVCell(value any) (string, error) {
	text, err := FormatScalar(value)
	if err != nil {
		return "", err
	}
	if _, isStr := value.(string); !isStr {
		return text, nil
	}
	trimmed := strings.TrimLeftFunc(text, isPythonSpace)
	if strings.HasPrefix(trimmed, "=") || strings.HasPrefix(trimmed, "+") ||
		strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "@") ||
		strings.HasPrefix(text, "\t") || strings.HasPrefix(text, "\r") || strings.HasPrefix(text, "\n") {
		return "'" + text, nil
	}
	return text, nil
}

// pythonHTMLEscape mirrors Python html.escape(s, quote=True) byte-for-byte.
func pythonHTMLEscape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&#x27;")
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// MarkdownCell mirrors export.py:markdown_cell byte-for-byte.
func MarkdownCell(value any) (string, error) {
	raw, err := FormatScalar(value)
	if err != nil {
		return "", err
	}
	escaped := pythonHTMLEscape(raw)
	var b strings.Builder
	b.Grow(len(escaped))
	for i := 0; i < len(escaped); i++ {
		c := escaped[i]
		switch c {
		case '\\', '`', '*', '_', '|', '[', ']', '(', ')', '!':
			b.WriteByte('\\')
			b.WriteByte(c)
		case '\r':
			b.WriteString("&#13;")
		case '\n':
			b.WriteString("<br>")
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), nil
}

// FormattedFiles renders analysis.json, metrics.csv, and metrics.md with byte-for-byte Python parity.
func FormattedFiles(analysisDoc map[string]any) (map[string][]byte, error) {
	rows := FlatRows(analysisDoc)
	colSet := map[string]bool{}
	for _, row := range rows {
		for k := range row {
			colSet[k] = true
		}
	}
	columns := make([]string, 0, len(colSet))
	for k := range colSet {
		columns = append(columns, k)
	}
	sort.Strings(columns)

	var csvBuf bytes.Buffer
	w := csv.NewWriter(&csvBuf)
	if err := w.Write(columns); err != nil {
		return nil, err
	}
	for _, row := range rows {
		rec := make([]string, len(columns))
		for i, col := range columns {
			cell, err := CSVCell(row[col])
			if err != nil {
				return nil, err
			}
			rec[i] = cell
		}
		if err := w.Write(rec); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}

	aidCell, err := MarkdownCell(analysisDoc["analysis_id"])
	if err != nil {
		return nil, err
	}
	dashes := make([]string, len(columns))
	for i := range columns {
		dashes[i] = "---"
	}
	mdLines := make([]string, 0, 7+len(rows))
	mdLines = append(mdLines,
		"# Analysis "+aidCell,
		"",
		"Missing values are empty; status and missing_reason retain their meaning.",
		"CSV formula-like text is prefixed with an apostrophe. Numeric values are unchanged.",
		"",
		"| "+strings.Join(columns, " | ")+" |",
		"| "+strings.Join(dashes, " | ")+" |",
	)
	for _, row := range rows {
		cells := make([]string, len(columns))
		for i, col := range columns {
			cell, err := MarkdownCell(row[col])
			if err != nil {
				return nil, err
			}
			cells[i] = cell
		}
		mdLines = append(mdLines, "| "+strings.Join(cells, " | ")+" |")
	}

	analysisBytes, err := canonicaljson.MarshalCompact(analysisDoc)
	if err != nil {
		return nil, err
	}
	return map[string][]byte{
		"analysis.json": analysisBytes,
		"metrics.csv":   csvBuf.Bytes(),
		"metrics.md":    []byte(strings.Join(mdLines, "\n") + "\n"),
	}, nil
}
