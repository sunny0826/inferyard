package pages

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
)

type pageTableState struct {
	layout        components.TableState
	scroll        ui.ScrollState
	lastViewportW float32
	Selected      *int
	Key           func(int) any
	Label         func(int) string
	selectedKey   any
	focus         ui.Handle
	clicked       bool
	submitted     bool
}

func pageTableLeastWidth(c *ui.Context, s *pageTableState, columns []ui.TableColumn) float32 {
	var least float32
	minFlex := c.Theme().Space(15)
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
			least += max(col.MinWidth, minFlex)
		}
	}
	return least
}

func (s *pageTableState) Focus(c *ui.Context) { s.focus.Focus(c) }

func pageTable(c *ui.Context, s *pageTableState, label string, columns []ui.TableColumn, count int, cell func(int, int)) ui.Element {
	s.clicked = false
	s.submitted = false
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
	least := pageTableLeastWidth(c, s, columns)
	effectiveW := s.lastViewportW
	if effectiveW <= 0 {
		winW, _ := c.Size()
		effectiveW = winW
	}
	axes := components.ScrollVertical
	if effectiveW > 0 && effectiveW < least {
		axes = components.ScrollBoth
	}
	viewport := components.ScrollView(c, components.ScrollViewOptions{Axes: axes}).FillWidth().MinWidth(0).TrackScroll(&s.scroll)
	if w := viewport.LayoutBounds().W; w > 0 {
		prevNeedsH := s.lastViewportW > 0 && s.lastViewportW < least
		nextNeedsH := w < least
		s.lastViewportW = w
		if nextNeedsH != (axes == components.ScrollBoth) || prevNeedsH != nextNeedsH {
			c.After(time.Millisecond)
		}
	} else if s.lastViewportW == 0 {
		c.After(time.Millisecond)
	}
	return viewport.Children(func() {
		rows := make([]ui.Element, count)
		tbl := components.Table(c, &s.layout, columns, func() {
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
					t := tokens(c)
					row.Background(t.Color.AccentSelection).TextColor(t.Color.FgPrimary)
				} else if !row.Pressed() && row.Hovered() {
					row.Background(tokens(c).Color.SurfaceHover)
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
}
