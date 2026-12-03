package pages

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
)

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
		tk := k.tokens()
		turn := float32(0)
		if *exp {
			turn = 1
		}
		if !c.Preferences().ReduceMotion {
			turn = row.AnimateTo("kv-chevron", turn, k.curve(tk.Duration, motionEaseOut))
		}
		row.Children(func() {
			foldArrow(c, 90*turn)
			ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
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
			ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Shrink(0).SingleLine()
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
