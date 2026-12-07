package pages

import (
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/design"
)

type (
	controlSize     = design.ControlSize
	designTokens    = design.Tokens
	controlTokens   = design.ControlTokens
	spacingTokens   = design.SpacingTokens
	typeTokens      = design.TypeTokens
	radiusTokens    = design.RadiusTokens
	shadowSpec      = design.ShadowSpec
	elevationTokens = design.ElevationTokens
	materialKind    = design.MaterialKind
	cardTokens      = design.CardTokens
	metricTokens    = design.MetricTokens
	stateKind       = design.StateKind
	stateColors     = design.StateColors
)

const (
	sizeMD = design.SizeMD
	sizeSM = design.SizeSM
	sizeLG = design.SizeLG

	materialCanvas   = design.MaterialCanvas
	materialSunken   = design.MaterialSunken
	materialCard     = design.MaterialCard
	materialInset    = design.MaterialInset
	materialControl  = design.MaterialControl
	materialFloating = design.MaterialFloating
	materialModal    = design.MaterialModal

	stateNeutral = design.StateNeutral
	stateActive  = design.StateActive
	stateInfo    = design.StateInfo
	stateSuccess = design.StateSuccess
	stateWarning = design.StateWarning
	stateDanger  = design.StateDanger
)

func tokens(c *ui.Context) designTokens             { return design.TokensOf(c) }
func concentricRadius(outer, padding float32) float32 { return design.ConcentricRadius(outer, padding) }
func applyShadow(el ui.Element, s shadowSpec) ui.Element {
	return design.ApplyShadow(el, s)
}
func applyMaterial(c *ui.Context, el ui.Element, kind materialKind) ui.Element {
	return design.ApplyMaterial(c, el, kind)
}
func stateColor(c *ui.Context, kind stateKind) ui.Color { return design.StateColor(c, kind) }
func stateScale(c *ui.Context, kind stateKind) stateColorScale {
	return design.StateScale(c, kind)
}
