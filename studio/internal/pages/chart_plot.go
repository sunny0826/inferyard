package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components/chart"
	"inferyard/studio/internal/design"
)

type (
	resourceHoverGroupState = design.ResourceHoverGroupState
	resourcePlotOptions     = design.ResourcePlotOptions
)

func resourceLinePlot(c *ui.Context, grp *resourceHoverGroupState, state *chart.State, data chart.Data, opts resourcePlotOptions) ui.Element {
	return design.ResourceLinePlot(c, grp, state, data, opts)
}
