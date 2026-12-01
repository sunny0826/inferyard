package pages

import (
	"testing"

	"inferyard/studio/internal/core"
)

func TestCompareSpeedRowMatchesTheRatioMetric(t *testing.T) {
	d10, o30, d20, o90 := 10.0, 30.0, 20.0, 90.0
	left := &core.ReportCompareMetrics{DecodeTokensPerSecond: &d10, OutputTokensPerSecond: &o30}
	right := &core.ReportCompareMetrics{DecodeTokensPerSecond: &d20, OutputTokensPerSecond: &o90}
	// A 2.00x decode ratio must sit next to decode speeds, not the 30/90 output throughput.
	speed, ratio := compareSpeedKeys(core.CompareSpeedDecode)
	if speed != "nodes.compare.decode" || ratio != "nodes.compare.speedup_decode" {
		t.Fatalf("decode labels %s / %s", speed, ratio)
	}
	if l, r := core.CompareSpeed(left, core.CompareSpeedDecode), core.CompareSpeed(right, core.CompareSpeedDecode); *l != 10 || *r != 20 {
		t.Fatalf("decode values %v / %v", *l, *r)
	}
	if speed, ratio := compareSpeedKeys(core.CompareSpeedOutput); speed != "nodes.compare.output" || ratio != "nodes.compare.speedup" {
		t.Fatalf("output labels %s / %s", speed, ratio)
	}
}
