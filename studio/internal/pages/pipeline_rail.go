package pages

import (
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/design"
)

type (
	workflowStepItem     = design.WorkflowStepItem
	workflowProgressInfo = design.WorkflowProgressInfo
	pipelineCardOptions  = design.PipelineCardOptions
)

func pipelineTargetWeights(n, current int) []float32 {
	return design.PipelineTargetWeights(n, current)
}

func pipelineStepScale(c *ui.Context, failed bool) stateColorScale {
	return design.PipelineStepScale(c, failed)
}

func staticStatusDot(c *ui.Context, color ui.Color) { design.StaticStatusDot(c, color) }

func pipelineCard(c *ui.Context, spec pipelineCardOptions) {
	if spec.StepBadge == nil && spec.StepCount != "" {
		spec.StepBadge = func() {
			inlineBadge(c, spec.StepCount, spec.StepKind, badgeOptions{Size: sizeSM})
		}
	}
	design.PipelineCard(c, spec)
}

func pipelineRail(c *ui.Context, spec pipelineCardOptions) {
	design.PipelineRail(c, spec)
}
