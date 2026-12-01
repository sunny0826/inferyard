package pages

import (
	"testing"

	"inferyard/studio/internal/core"
)

func round1Item(idx, round int, passed int64, output float64, decode *float64) core.SweepItem {
	mem := float64(1 << 30)
	return core.SweepItem{SweepPlanItem: core.SweepPlanItem{Index: idx, Status: core.SweepItemDone}, Round: round,
		Metrics: &core.ReportCompareMetrics{Passed: &passed, OutputTokensPerSecond: &output, DecodeTokensPerSecond: decode, PeakMemoryBytes: &mem}}
}

func TestRound1OrderFollowsTheMetricItWasPromotedUnder(t *testing.T) {
	d32, d40 := 32.0, 40.0
	// A wins round 1 on decode speed; a round-2 run without decode speed later flips the batch to output.
	a, b := round1Item(0, 1, 110, 6, &d32), round1Item(1, 1, 90, 25, &d40)
	rec := core.SweepRecord{SpeedFloorTPS: 20, Items: []core.SweepItem{a, b, round1Item(2, 2, 108, 7, nil)},
		Combo: &core.SweepCombo{Promoted: []int{0}, PromotedAt: "t", PromotedSpeedMetric: core.SweepSpeedDecode}}
	got := sweepRound1Order(rec, []core.SweepItem{b, a})
	if got[0].Index != 0 {
		t.Fatalf("round 1 must keep the promoted item first: %v", []int{got[0].Index, got[1].Index})
	}
}
