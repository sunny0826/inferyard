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
		ui.Column(c).FillWidth().Gap(tokens(c).Density.Hairline).Children(func() { kvChildren(c, cache.data, "", *open) })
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

func kvChildren(c *ui.Context, data any, path string, open map[string]*bool) {
	switch value := data.(type) {
	case map[string]any:
		if len(value) == 0 {
			ui.Text(c, tr(c, "common.none")).Selectable()
		}
		for _, key := range kvKeys(value) {
			kvNode(c, key, value[key], path, open)
		}
	case []any:
		if len(value) == 0 {
			ui.Text(c, tr(c, "common.none")).Selectable()
		}
		for i, item := range value {
			kvNode(c, fmt.Sprintf("[%d]", i), item, path, open)
		}
	default:
		ui.Text(c, kvValue(c, "", value)).Selectable()
	}
}

func kvNode(c *ui.Context, label string, value any, parent string, open map[string]*bool) {
	encoded, _ := json.Marshal(label)
	path := parent + "/" + string(encoded)
	t := tokens(c)
	switch value.(type) {
	case map[string]any, []any:
		if open[path] == nil {
			expanded := true
			open[path] = &expanded
		}
		exp := open[path]
		k := motionAccordion
		tk := k.tokens()
		ui.Column(c.Key(path)).FillWidth().Gap(t.Density.Hairline).Children(func() {
			p := ui.CollapsibleBase(c, exp)
			trigger := p.Trigger.AlignSelf(ui.Start).AlignItems(ui.Center).Gap(t.Density.Tight).
				Padding(2, t.Density.Tight).Radius(t.Radius.XS)
			turn := float32(0)
			if *exp {
				turn = 1
			}
			if !c.Preferences().ReduceMotion {
				turn = trigger.AnimateTo("kv-chevron", turn, k.curve(tk.Duration, motionEaseOut))
			}
			trigger.Children(func() {
				foldArrow(c, 90*turn)
				ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).SingleLine()
			})
			collapseReveal(c, path+"-children", *exp, t.Density.Hairline, func() {
				ui.Column(c).FillWidth().Padding(0, 0, 0, t.Density.Section).Gap(t.Density.Hairline).Children(func() {
					kvChildren(c, value, path, open)
				})
			})
		})
	default:
		ui.Row(c.Key(path)).FillWidth().AlignItems(ui.Start).Gap(t.Density.Row).Padding(2, 0).Children(func() {
			ui.Text(c, label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).Shrink(0)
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
