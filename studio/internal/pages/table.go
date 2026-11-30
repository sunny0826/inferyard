package pages

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
)

type pageTableState struct {
	layout      components.TableState
	Selected    *int
	Key         func(int) any
	Label       func(int) string
	selectedKey any
	focus       ui.Handle
	clicked     bool
	submitted   bool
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
	viewport := components.ScrollView(c, components.ScrollViewOptions{Axes: components.ScrollBoth}).FillWidth().MinWidth(0)
	return viewport.Children(func() {
		rows := make([]ui.Element, count)
		components.Table(c, &s.layout, columns, func() {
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
		}).Width(viewport.LayoutBounds().W).Shrink(0).Label(label)
		if i := selectedRow(s, count); i >= 0 {
			rows[i].Bind(&s.focus)
		}
	})
}
