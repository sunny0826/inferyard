package pages

import (
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/design"
)

const tactileButtonBaseLabelSize = design.TactileButtonBaseLabelSize

type tactileButtonMetrics = design.TactileButtonMetrics

func tactileButtonMetricsForLabel(labelSize float32) tactileButtonMetrics {
	return design.TactileButtonMetricsForLabel(labelSize)
}
func tactileButtonLabelSize(c *ui.Context, size controlSize) float32 {
	return design.TactileButtonLabelSize(c, size)
}
func tactileButtonMetricsFor(c *ui.Context, size controlSize) tactileButtonMetrics {
	return design.TactileButtonMetricsFor(c, size)
}
func scaledButtonDuration(c *ui.Context, d time.Duration) time.Duration {
	return design.ScaledButtonDuration(c, d)
}
func applyTactileButtonMaterial(c *ui.Context, b ui.Element, vt tactileVariantTokens, m tactileButtonMetrics) (labelColor, underlineColor ui.Color, hovered, pressed bool) {
	return design.ApplyTactileButtonMaterial(c, b, vt, m)
}
func applyDeferredButtonFace(b ui.Element, rad float32, hoverBg, pressedBg, hoverBorder, pressedBorder ui.Color) {
	design.ApplyDeferredButtonFace(b, rad, hoverBg, pressedBg, hoverBorder, pressedBorder)
}
