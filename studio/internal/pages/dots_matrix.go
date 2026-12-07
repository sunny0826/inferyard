package pages

import (
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/design"
	"inferyard/studio/internal/dots"
)

type dotMatrixOptions = design.DotMatrixOptions

func dotLoaderGrid(size float32) int { return design.DotLoaderGrid(size) }
func dotStatusGrid(size float32) int { return design.DotStatusGrid(size) }

func dotLoader(c *ui.Context, pattern dots.PatternName, size float32, color ui.Color, label string) ui.Element {
	return design.DotLoader(c, pattern, size, color, label)
}
func dotStatusMorph(c *ui.Context, key string, pattern dots.PatternName, size float32, color ui.Color, label string) ui.Element {
	return design.DotStatusMorph(c, key, pattern, size, color, label)
}
func dotProgressMorph(c *ui.Context, key string, pattern dots.PatternName, value float64, size float32, color ui.Color, label string) ui.Element {
	return design.DotProgressMorph(c, key, pattern, value, size, color, label)
}
func dotProgressRing(c *ui.Context, key string, value float64, size float32, color ui.Color, label string) ui.Element {
	return design.DotProgressRing(c, key, value, size, color, label)
}
func dotMatrix(c *ui.Context, opts dotMatrixOptions) ui.Element {
	return design.DotMatrix(c, opts)
}
