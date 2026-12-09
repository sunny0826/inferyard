package pages

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	remixicon "inferyard/studio/internal/icons/kubai"
)

type pageTableState struct {
	layout          components.TableState
	scroll          ui.ScrollState
	lastViewportW   float32
	lastWinW        float32
	lastWinH        float32
	zeroWidthProbed bool
	Selected        *int
	Key             func(int) any
	Label           func(int) string
	selectedKey     any
	focus           ui.Handle
	clicked         bool
	submitted       bool
}

func pageTableMinColWidth(c *ui.Context, col ui.TableColumn, minFlex float32) float32 {
	w := max(col.MinWidth, minFlex)
	if col.Title != "" {
		tw, _ := c.MeasureText(0, ui.Span{Text: col.Title, Size: tokens(c).Type.Body, Weight: 600})
		need := tw + c.Theme().Space(5) + 8
		if col.Sortable {
			need += 14
		}
		if need > w {
			w = need
		}
	}
	return w
}

func pageTableNormalizedColumns(c *ui.Context, columns []ui.TableColumn) []ui.TableColumn {
	minFlex := c.Theme().Rem(5.5)
	out := make([]ui.TableColumn, len(columns))
	for i, col := range columns {
		if col.Width <= 0 && !col.Fixed {
			col.MinWidth = pageTableMinColWidth(c, col, minFlex)
		}
		out[i] = col
	}
	return out
}

func pageTableLeastWidth(c *ui.Context, s *pageTableState, columns []ui.TableColumn) float32 {
	var least float32
	minFlex := c.Theme().Rem(5.5)
	for _, col := range columns {
		id := col.ID
		if id == "" {
			id = col.Title
		}
		w := col.Width
		if v, ok := s.layout.Columns.Widths[id]; ok && !col.Fixed {
			w = v
		}
		if w > 0 {
			least += w
		} else {
			least += pageTableMinColWidth(c, col, minFlex)
		}
	}
	return least
}

func (s *pageTableState) Focus(c *ui.Context) { s.focus.Focus(c) }

func pageTable(c *ui.Context, s *pageTableState, label string, columns []ui.TableColumn, count int, cell func(int, int)) ui.Element {
	s.clicked, s.submitted = false, false
	if s.Selected == nil {
		index := -1
		s.Selected = &index
	}
	if s.selectedKey != nil {
		*s.Selected = -1
		for i := range count {
			if s.Key(i) == s.selectedKey {
				*s.Selected = i
				break
			}
		}
	}
	normCols := pageTableNormalizedColumns(c, columns)
	least := pageTableLeastWidth(c, s, normCols)
	winW, winH := c.Size()
	effectiveW := s.lastViewportW
	if effectiveW <= 0 {
		effectiveW = winW
	}
	axes := components.ScrollVertical
	if effectiveW > 0 && effectiveW < least {
		axes = components.ScrollBoth
	}
	t := tokens(c)
	canLeft := axes == components.ScrollBoth && s.scroll.X > 1
	canRight := axes == components.ScrollBoth && s.scroll.MaxX > 1 && s.scroll.X < s.scroll.MaxX-1
	fadeFrac := float32(0.06)
	if effectiveW > 0 {
		fadeFrac = min(0.12, max(0.03, 24/effectiveW))
	}
	host := ui.Box(c).FillWidth().MinWidth(0)
	var viewport ui.Element
	host.Children(func() {
		viewport = components.ScrollView(c, components.ScrollViewOptions{Axes: axes}).FillWidth().MinWidth(0).TrackScroll(&s.scroll)
		if g, ok := horizontalFadeMask(canLeft, canRight, fadeFrac); ok {
			viewport.MaskLinearGradient(g)
		}
		if w := viewport.LayoutBounds().W; w > 0 {
			prevNeedsH := s.lastViewportW > 0 && s.lastViewportW < least
			nextNeedsH := w < least
			s.lastViewportW = w
			s.lastWinW, s.lastWinH = winW, winH
			s.zeroWidthProbed = false
			if nextNeedsH != (axes == components.ScrollBoth) || prevNeedsH != nextNeedsH {
				c.After(time.Millisecond)
			}
		} else if s.lastViewportW == 0 {
			if !s.zeroWidthProbed || winW != s.lastWinW || winH != s.lastWinH {
				s.zeroWidthProbed = true
				s.lastWinW, s.lastWinH = winW, winH
				c.After(time.Millisecond)
			}
		}
		viewport.Children(func() {
			rows := make([]ui.Element, count)
			tbl := components.Table(c, &s.layout, normCols, func() {
				for i := range count {
					key := s.Key(i)
					rowLabel := fmt.Sprint(key)
					if s.Label != nil {
						rowLabel = s.Label(i)
					}
					selected := *s.Selected == i
					row := components.TableRow(c, key, rowLabel, selected, func(col int) { cell(i, col) }).FocusRingOffset(-2)
					rows[i] = row
					clicked := row.Clicked()
					submit := row.Shortcut(0, ui.KeyEnter) || row.DoubleClicked()
					if clicked || row.Focused() || submit {
						*s.Selected, s.selectedKey = i, key
						selected = true
						row.AccessSelected(true)
					}
					if selected {
						row.Background(t.Color.AccentSelection).TextColor(t.Color.FgPrimary)
					} else if !row.Pressed() && row.Hovered() {
						row.Background(t.Color.SurfaceHover)
					}
					if clicked {
						s.clicked = true
					}
					if submit {
						s.submitted = true
					}
				}
			}).Shrink(0).Label(label)
			if axes == components.ScrollBoth && effectiveW > 0 {
				tbl.Width(max(effectiveW, least))
			}
			if i := selectedRow(s, count); i >= 0 {
				rows[i].Bind(&s.focus)
			}
		})
		step := max(float32(120), effectiveW*0.6)
		if canLeft {
			btn := ui.ButtonBase(c.Key("tbl-left-"+label)).Absolute().Left(0).Top(0).Height(c.Theme().Space(8)).Width(20).
				AlignItems(ui.Center).Justify(ui.Center).Label(tr(c, "common.scroll_left"))
			btn.Children(func() { drawQuietChevron(c, true, t.Color.FgSecondary) })
			if btn.Clicked() {
				s.scroll.ScrollTo(max(0, s.scroll.X-step), s.scroll.Y, ui.Smooth)
			}
		}
		if canRight {
			btn := ui.ButtonBase(c.Key("tbl-right-"+label)).Absolute().Right(0).Top(0).Height(c.Theme().Space(8)).Width(20).
				AlignItems(ui.Center).Justify(ui.Center).Label(tr(c, "common.scroll_right"))
			btn.Children(func() { drawQuietChevron(c, false, t.Color.FgSecondary) })
			if btn.Clicked() {
				s.scroll.ScrollTo(min(s.scroll.MaxX, s.scroll.X+step), s.scroll.Y, ui.Smooth)
			}
		}
	})
	return viewport
}

func insetTableBox(c *ui.Context, key string, transition bool, body func()) {
	box := ui.Box(c)
	if key != "" {
		box = ui.Box(c.Key(key))
	}
	box.FillWidth().MinWidth(0).Clip()
	if transition {
		box.Transition(sizeHeightTransition(c))
	}
	applyMaterial(c, box, materialInset).Children(body)
}

func paginateSlice[T any](items []T, page *int, pageSize int) ([]T, int, int) {
	if pageSize <= 0 {
		pageSize = 50
	}
	totalPages := max(1, (len(items)+pageSize-1)/pageSize)
	cur := min(max(0, *page), totalPages-1)
	*page = cur
	if len(items) == 0 {
		return nil, 0, 1
	}
	start := cur * pageSize
	return items[start:min(start+pageSize, len(items))], cur, totalPages
}

func renderPagerArrows(c *ui.Context, page *int, totalPages int, prevTip, nextTip string) {
	if outlineIconButton(c, remixicon.ArrowLeft, prevTip).Disabled(totalPages <= 1 || *page == 0).Clicked() {
		*page--
	}
	if outlineIconButton(c, remixicon.ArrowRight, nextTip).Disabled(totalPages <= 1 || *page >= totalPages-1).Clicked() {
		*page++
	}
}

func renderPagerBar(c *ui.Context, page *int, totalPages int, statusText, prevTip, nextTip string, minHeight float32) {
	t := tokens(c)
	row := ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row)
	if minHeight > 0 {
		row.MinHeight(minHeight)
	}
	studioTooltipGroup(c, row, func() {
		ui.Text(c, statusText).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.FgSecondary).SingleLine()
		ui.Box(c).Grow(1)
		renderPagerArrows(c, page, totalPages, prevTip, nextTip)
	})
}

func searchQueryBox(c *ui.Context, query *string, placeholder string, width float32) ui.Element {
	box := studioTextBox(c, query).Width(width).MaxWidthPercent(100)
	if placeholder != "" {
		box.Placeholder(placeholder).Label(placeholder)
	}
	if box.Focused() && *query != "" && box.Shortcut(0, ui.KeyEscape) {
		*query = ""
	}
	return box
}

func tableNoMatchEmptyState(c *ui.Context, onClear func()) {
	emptyState(c, emptyStateOptions{
		Icon:        remixicon.FileSearch,
		Title:       tr(c, "common.table.no_match_title"),
		Description: tr(c, "common.table.no_match_desc"),
		Surface:     emptySunken,
		Action: func() {
			if onClear != nil {
				ghostButton(c, tr(c, "common.table.clear_filters")).OnClick(onClear)
			}
		},
	})
}

type flexTableCol struct {
	Title string
	Width float32 // 0 => Grow(1).MinWidth(0)
	Right bool
}

func flexTableHeader(c *ui.Context, padX, colGap float32, roleRow bool, cols []flexTableCol) {
	t := tokens(c)
	row := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(colGap).Padding(8, padX).Background(t.Color.Sunken)
	if roleRow {
		row.Role(ui.RoleRow)
	}
	hdr := func(text string) ui.Element {
		el := ui.Text(c, text).FontSize(t.Type.ShellLabel).FontWeight(600).TextColor(t.Color.FgTertiary).MinWidth(0).SingleLine()
		if roleRow {
			el.Role(ui.RoleColumnHeader)
		}
		studioTooltipIfTruncated(c, el, text, text, t.Type.ShellLabel, true)
		return el
	}
	row.Children(func() {
		for _, col := range cols {
			switch {
			case col.Title == "":
				ui.Box(c).Width(col.Width).Shrink(0)
			case col.Width <= 0:
				hdr(col.Title).Grow(1).MinWidth(0)
			case col.Right:
				ui.Row(c).Width(col.Width).Shrink(0).Justify(ui.End).ClipX().Children(func() { hdr(col.Title) })
			default:
				hdr(col.Title).Width(col.Width).Shrink(0)
			}
		}
	})
}

func secondaryCaption(c *ui.Context, text string) ui.Element {
	t := tokens(c)
	return ui.Text(c, text).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
}

func tertiaryCaption(c *ui.Context, text string) ui.Element {
	t := tokens(c)
	return ui.Text(c, text).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
}

type kvDecoded struct {
	raw  []byte
	data any
}

func kvview(c *ui.Context, key string, value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		return
	}
	c.Key(key)
	container := ui.Column(c)
	cache := ui.Local(container, "decoded", func() kvDecoded { return kvDecoded{} })
	if !bytes.Equal(cache.raw, raw) {
		var data any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if decoder.Decode(&data) != nil {
			return
		}
		cache.raw, cache.data = raw, data
	}
	open := ui.Local(container, "expanded", func() map[string]*bool { return map[string]*bool{} })
	container.Children(func() {
		if values, ok := cache.data.(map[string]any); ok && stringMap(values) {
			ui.Form(c, func() {
				for _, key := range kvKeys(values) {
					ui.Field(c.Key(key), key, func() { ui.Text(c, kvValue(c, key, values[key])).Selectable() })
				}
			})
			return
		}
		tree := ui.TreeBase(c)
		tree.Root.FillWidth().Children(func() { kvChildren(c, tree, cache.data, "", *open) })
	})
}

func stringMap(values map[string]any) bool {
	if len(values) == 0 {
		return false
	}
	for _, value := range values {
		if _, ok := value.(string); !ok {
			return false
		}
	}
	return true
}

func kvKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func kvChildren(c *ui.Context, tree ui.TreeParts, data any, path string, open map[string]*bool) {
	switch value := data.(type) {
	case map[string]any:
		if len(value) == 0 {
			ui.Text(c, tr(c, "common.none")).Selectable()
		}
		for _, key := range kvKeys(value) {
			kvNode(c, tree, key, value[key], path, open)
		}
	case []any:
		if len(value) == 0 {
			ui.Text(c, tr(c, "common.none")).Selectable()
		}
		for i, item := range value {
			kvNode(c, tree, fmt.Sprintf("[%d]", i), item, path, open)
		}
	default:
		ui.Text(c, kvValue(c, "", value)).Selectable()
	}
}

func kvNode(c *ui.Context, tree ui.TreeParts, label string, value any, parent string, open map[string]*bool) {
	encoded, _ := json.Marshal(label)
	path := parent + "/" + string(encoded)
	theme := c.Theme()
	t := tokens(c)
	c.Key(path)
	switch value.(type) {
	case map[string]any, []any:
		if open[path] == nil {
			expanded := true
			open[path] = &expanded
		}
		exp := open[path]
		p := tree.Item(exp)
		row := p.Row.MinHeight(theme.Space(7)).Gap(theme.Space(1)).AlignItems(ui.Center).
			Padding(0, theme.Space(2), 0, theme.Space(1+4*float32(p.Depth()))).Radius(theme.Radius)
		if row.Hovered() {
			row.Background(t.Color.SurfaceHover)
		}
		if row.Clicked() {
			*exp = !*exp
		}
		k := motionAccordion
		tk := k.Tokens(c)
		turn := float32(0)
		if *exp {
			turn = 1
		}
		if !c.Preferences().ReduceMotion {
			turn = row.AnimateTo("kv-chevron", turn, k.Curve(c, tk.Duration, motionEaseOut))
		}
		row.Children(func() {
			foldArrow(c, 90*turn)
			lbl := ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine()
			tooltipOnParentIfTruncated(c, row, lbl, label, label, t.Type.Caption, 400)
		})
		if grp := p.Group(func() { kvChildren(c, tree, value, path, open) }); grp.Valid() {
			grp.Transition(collapseTransition(c))
		}
	default:
		p := tree.Item(nil)
		row := p.Row.MinHeight(theme.Space(7)).Gap(theme.Space(1.5)).AlignItems(ui.Center).
			Padding(0, theme.Space(2), 0, theme.Space(1+4*float32(p.Depth()))).Radius(theme.Radius)
		if row.Hovered() {
			row.Background(t.Color.SurfaceHover)
		}
		row.Children(func() {
			ui.Box(c).Size(theme.Space(4), theme.Space(4)).Shrink(0).Role(ui.RoleNone)
			keyEl := ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MaxWidthPercent(45).MinWidth(0).SingleLine()
			studioTooltipIfTruncated(c, keyEl, label, label, t.Type.Caption, false)
			ui.Text(c, kvValue(c, label, value)).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).Selectable()
		})
	}
}

func kvValue(c *ui.Context, key string, value any) string {
	if value == nil {
		return tr(c, "common.missing")
	}
	if strings.HasSuffix(key, "_bytes") || key == "bytes" {
		if n, ok := value.(json.Number); ok {
			if size, err := n.Int64(); err == nil {
				return formatBytes(&size)
			}
		}
	}
	return fmt.Sprint(value)
}
