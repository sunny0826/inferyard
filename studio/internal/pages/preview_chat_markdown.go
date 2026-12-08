//go:build ui_debug && !release

package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

type mdBlockKind int

const (
	mdParagraph mdBlockKind = iota
	mdHeading
	mdCode
	mdBulletList
	mdOrderedList
	mdQuote
	mdTable
	mdRule
)

type mdBlock struct {
	kind    mdBlockKind
	level   int
	lang    string
	text    string
	items   []string
	headers []string
	rows    [][]string
}

func parseMarkdownBlocks(raw string) []mdBlock {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var out []mdBlock
	i := 0
	for i < len(lines) {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			i++
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			lang := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
			i++
			var buf []string
			for i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
				buf = append(buf, lines[i])
				i++
			}
			if i < len(lines) {
				i++
			}
			out = append(out, mdBlock{kind: mdCode, lang: lang, text: strings.TrimRight(strings.Join(buf, "\n"), "\n")})
			continue
		}
		if trimmed == "---" || trimmed == "***" {
			out = append(out, mdBlock{kind: mdRule})
			i++
			continue
		}
		if lvl, text, ok := parseHeadingLine(trimmed); ok {
			out = append(out, mdBlock{kind: mdHeading, level: lvl, text: text})
			i++
			continue
		}
		if strings.HasPrefix(trimmed, "|") && i+1 < len(lines) && isTableSeparatorLine(lines[i+1]) {
			headers := splitTableRow(lines[i])
			i += 2
			var rows [][]string
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|") {
				rows = append(rows, splitTableRow(lines[i]))
				i++
			}
			out = append(out, mdBlock{kind: mdTable, headers: headers, rows: rows})
			continue
		}
		if strings.HasPrefix(trimmed, ">") {
			var q []string
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">") {
				q = append(q, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), ">")))
				i++
			}
			out = append(out, mdBlock{kind: mdQuote, text: strings.Join(q, "\n")})
			continue
		}
		if item, ok := parseBulletLine(trimmed); ok {
			items := []string{item}
			i++
			for i < len(lines) {
				if next, ok := parseBulletLine(strings.TrimSpace(lines[i])); ok {
					items = append(items, next)
					i++
					continue
				}
				break
			}
			out = append(out, mdBlock{kind: mdBulletList, items: items})
			continue
		}
		if item, ok := parseOrderedLine(trimmed); ok {
			items := []string{item}
			i++
			for i < len(lines) {
				if next, ok := parseOrderedLine(strings.TrimSpace(lines[i])); ok {
					items = append(items, next)
					i++
					continue
				}
				break
			}
			out = append(out, mdBlock{kind: mdOrderedList, items: items})
			continue
		}
		var para []string
		for i < len(lines) {
			t := strings.TrimSpace(lines[i])
			if t == "" || strings.HasPrefix(t, "```") || t == "---" || strings.HasPrefix(t, ">") {
				break
			}
			if _, _, ok := parseHeadingLine(t); ok {
				break
			}
			if _, ok := parseBulletLine(t); ok {
				break
			}
			if _, ok := parseOrderedLine(t); ok {
				break
			}
			if strings.HasPrefix(t, "|") && i+1 < len(lines) && isTableSeparatorLine(lines[i+1]) {
				break
			}
			para = append(para, lines[i])
			i++
		}
		if text := strings.TrimSpace(strings.Join(para, "\n")); text != "" {
			out = append(out, mdBlock{kind: mdParagraph, text: text})
		}
	}
	return out
}

func parseHeadingLine(trimmed string) (int, string, bool) {
	n := 0
	for n < len(trimmed) && n < 3 && trimmed[n] == '#' {
		n++
	}
	if n == 0 || n >= len(trimmed) || trimmed[n] != ' ' {
		return 0, "", false
	}
	return n, strings.TrimSpace(trimmed[n+1:]), true
}

func parseBulletLine(trimmed string) (string, bool) {
	if len(trimmed) > 2 && (trimmed[0] == '-' || trimmed[0] == '*') && trimmed[1] == ' ' {
		return strings.TrimSpace(trimmed[2:]), true
	}
	return "", false
}

func parseOrderedLine(trimmed string) (string, bool) {
	j := 0
	for j < len(trimmed) && trimmed[j] >= '0' && trimmed[j] <= '9' {
		j++
	}
	if j > 0 && j+1 < len(trimmed) && trimmed[j] == '.' && trimmed[j+1] == ' ' {
		return strings.TrimSpace(trimmed[j+2:]), true
	}
	return "", false
}

func isTableSeparatorLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.Contains(trimmed, "|") || !strings.Contains(trimmed, "-") {
		return false
	}
	for _, r := range trimmed {
		if r != '|' && r != '-' && r != ':' && r != ' ' && r != '\t' {
			return false
		}
	}
	return true
}

func splitTableRow(line string) []string {
	trimmed := strings.Trim(strings.TrimSpace(line), "|")
	parts := strings.Split(trimmed, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func (p *previewSession) renderMarkdownBlocks(c *ui.Context, msgID, raw string) {
	t := tokens(c)
	blocks := parseMarkdownBlocks(raw)
	for idx, blk := range blocks {
		key := fmt.Sprintf("%s-%d", msgID, idx)
		switch blk.kind {
		case mdHeading:
			size := pick(blk.level <= 2, t.Type.Section*1.12, t.Type.Body*1.04)
			topPad := pick(idx == 0, float32(0), float32(6))
			ui.Box(c.Key("md-h-"+key)).FillWidth().Padding(topPad, 0, 0, 0).Children(func() {
				ui.RichText(c, parseChatInlineSpans(c, blk.text)...).
					FontWeight(600).FontSize(size).LineHeight(1.4).TextColor(t.Color.FgPrimary).Selectable()
			})
		case mdParagraph:
			ui.RichText(c.Key("md-p-"+key), parseChatInlineSpans(c, blk.text)...).
				FontSize(t.Type.Body).LineHeight(1.65).TextColor(t.Color.FgPrimary).Selectable()
		case mdBulletList:
			ui.Column(c.Key("md-ul-"+key)).FillWidth().Gap(5).Children(func() {
				for j, item := range blk.items {
					ui.Row(c.Key(fmt.Sprintf("ul-%d", j))).FillWidth().AlignItems(ui.Start).Gap(6).Padding(0, 0, 0, 2).Children(func() {
						ui.Box(c).Width(14).Shrink(0).Padding(8, 0, 0, 4).Children(func() {
							ui.Box(c).Size(4.5, 4.5).Radius(t.Radius.Full).Background(t.Color.FgTertiary)
						})
						ui.RichText(c, parseChatInlineSpans(c, item)...).
							FontSize(t.Type.Body).LineHeight(1.6).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).Selectable()
					})
				}
			})
		case mdOrderedList:
			ui.Column(c.Key("md-ol-"+key)).FillWidth().Gap(5).Children(func() {
				for j, item := range blk.items {
					ui.Row(c.Key(fmt.Sprintf("ol-%d", j))).FillWidth().AlignItems(ui.Start).Gap(6).Children(func() {
						ui.Text(c, fmt.Sprintf("%d.", j+1)).FontSize(t.Type.Body).LineHeight(1.6).FontFeatures("tnum").
							TextColor(t.Color.FgTertiary).MinWidth(20).Shrink(0).SingleLine()
						ui.RichText(c, parseChatInlineSpans(c, item)...).
							FontSize(t.Type.Body).LineHeight(1.6).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).Selectable()
					})
				}
			})
		case mdQuote:
			ui.Row(c.Key("md-q-"+key)).FillWidth().Gap(10).Padding(2, 4, 2, 2).Children(func() {
				ui.Box(c).Width(2.5).FillHeight().Shrink(0).Radius(2).Background(t.Color.BorderStrong)
				ui.RichText(c, parseChatInlineSpans(c, blk.text)...).
					FontSize(t.Type.Body).LineHeight(1.6).TextColor(t.Color.FgSecondary).Grow(1).MinWidth(0).Selectable()
			})
		case mdTable:
			p.renderMarkdownTable(c, key, blk.headers, blk.rows)
		case mdRule:
			ui.Box(c.Key("md-hr-"+key)).FillWidth().Padding(4, 0).Children(func() { cardDivider(c) })
		case mdCode:
			p.renderMarkdownCodeBlock(c, key, blk.lang, blk.text)
		}
	}
}

func (p *previewSession) renderMarkdownTable(c *ui.Context, key string, headers []string, rows [][]string) {
	t := tokens(c)
	cols := len(headers)
	if cols == 0 {
		return
	}
	ui.Column(c.Key("md-tbl-"+key)).FillWidth().Radius(t.Radius.Control).Clip().
		Background(t.Color.Surface).Border(1, t.Color.BorderSubtle).Children(func() {
		ui.Grid(c).FillWidth().Columns(cols).Background(t.Color.Sunken).Children(func() {
			for _, h := range headers {
				ui.Box(c).FillWidth().Padding(7, 10).Children(func() {
					ui.RichText(c, parseChatInlineSpans(c, h)...).
						FontWeight(600).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Selectable()
				})
			}
		})
		for rIdx, row := range rows {
			cardDivider(c)
			ui.Grid(c.Key(fmt.Sprintf("r-%d", rIdx))).FillWidth().Columns(cols).Children(func() {
				for ci := range cols {
					cell := ""
					if ci < len(row) {
						cell = row[ci]
					}
					ui.Box(c).FillWidth().Padding(7, 10).Children(func() {
						ui.RichText(c, parseChatInlineSpans(c, cell)...).
							FontSize(t.Type.Caption).FontFeatures("tnum").LineHeight(1.45).TextColor(t.Color.FgPrimary).Selectable()
					})
				}
			})
		}
	})
}

func (p *previewSession) renderMarkdownCodeBlock(c *ui.Context, key, rawLang, rawCode string) {
	t := tokens(c)
	lang := strings.TrimSpace(rawLang)
	displayLang := lang
	if displayLang == "" {
		displayLang = tr(c, "preview.chat.code.plain")
	}
	codeBg := pick(c.Theme().Dark, t.Color.Sunken, t.Color.Surface)
	headBg := pick(c.Theme().Dark, t.Color.Surface, t.Color.Sunken)
	ui.Column(c.Key("chat-code-"+key)).FillWidth().Radius(10).Clip().
		Background(codeBg).Border(1, t.Color.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().Height(32).AlignItems(ui.Center).Background(headBg).
			Padding(0, 6, 0, 12).Gap(t.Density.Row).Children(func() {
			ui.Text(c, displayLang).Font("monospace").FontWeight(500).FontSize(t.Type.ShellLabel).
				TextColor(t.Color.FgSecondary).Grow(1).SingleLine()
			p.renderChatCopyAction(c, "code-"+key, tr(c, "preview.chat.action.copy_code"), true)
		})
		cardDivider(c)
		ui.Box(c).FillWidth().Padding(11, 13).Children(func() {
			spans := highlightCodeSpans(formatChatCodeBody(rawCode), lang, c.Theme().Dark, t.Color.FgPrimary)
			ui.RichText(c, spans...).Font("monospace").FontSize(t.Type.Caption).LineHeight(1.58).
				TextColor(t.Color.FgPrimary).Selectable()
		})
	})
}

func parseChatInlineSpans(c *ui.Context, raw string) []ui.Span {
	t := tokens(c)
	codeBg := pick(c.Theme().Dark, t.Color.SurfaceHover, t.Color.Sunken)
	var spans []ui.Span
	var plain strings.Builder
	flush := func() {
		if plain.Len() > 0 {
			spans = append(spans, ui.Span{Text: plain.String()})
			plain.Reset()
		}
	}
	for i := 0; i < len(raw); {
		if raw[i] == '`' {
			if end := strings.IndexByte(raw[i+1:], '`'); end > 0 {
				code := raw[i+1 : i+1+end]
				if !strings.ContainsRune(code, '\n') {
					flush()
					spans = append(spans, ui.Span{
						Text: code, Font: "monospace", Size: t.Type.Caption,
						Color: t.Color.FgPrimary, Background: codeBg, Radius: 4, PaddingX: 4, PaddingY: 1,
					})
					i += end + 2
					continue
				}
			}
		}
		if i+1 < len(raw) && raw[i] == '*' && raw[i+1] == '*' {
			if end := strings.Index(raw[i+2:], "**"); end > 0 {
				inner := raw[i+2 : i+2+end]
				if !strings.ContainsRune(inner, '\n') {
					flush()
					spans = append(spans, ui.Span{Text: inner, Weight: 600})
					i += end + 4
					continue
				}
			}
		}
		if i+1 < len(raw) && raw[i] == '~' && raw[i+1] == '~' {
			if end := strings.Index(raw[i+2:], "~~"); end > 0 {
				inner := raw[i+2 : i+2+end]
				if !strings.ContainsRune(inner, '\n') {
					flush()
					spans = append(spans, ui.Span{Text: inner, Strikethrough: true, Color: t.Color.FgSecondary})
					i += end + 4
					continue
				}
			}
		}
		if raw[i] == '*' && (i+1 >= len(raw) || raw[i+1] != '*') {
			if end := strings.IndexByte(raw[i+1:], '*'); end > 0 {
				inner := raw[i+1 : i+1+end]
				if !strings.ContainsRune(inner, '\n') {
					flush()
					spans = append(spans, ui.Span{Text: inner, Italic: true})
					i += end + 2
					continue
				}
			}
		}
		plain.WriteByte(raw[i])
		i++
	}
	flush()
	if len(spans) == 0 {
		return []ui.Span{{Text: raw}}
	}
	return spans
}
