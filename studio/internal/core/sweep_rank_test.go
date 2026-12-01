package core

import (
	"slices"
	"testing"
)

func rankItem(idx int, passed int64, speed float64) SweepItem {
	return SweepItem{SweepPlanItem: SweepPlanItem{Index: idx, Status: SweepItemDone},
		Metrics: &ReportCompareMetrics{Passed: ptr(passed), OutputTokensPerSecond: ptr(speed), PeakMemoryBytes: ptr(float64(1 << 30))}}
}

func withMemory(it SweepItem, gib float64) SweepItem {
	it.Metrics.PeakMemoryBytes = ptr(gib * (1 << 30))
	return it
}

func TestRecommendSweepAppliesFloorQualityAndTieRules(t *testing.T) {
	cases := []struct {
		name   string
		items  []SweepItem
		want   int
		reason string
	}{
		{"floor gates quality", []SweepItem{rankItem(0, 118, 12), rankItem(1, 100, 25)}, 1, SweepReasonOnlyQualified},
		{"quality first beyond tie window", []SweepItem{rankItem(0, 100, 90), rankItem(1, 103, 21)}, 1, SweepReasonBestQuality},
		{"tie within two questions picks faster", []SweepItem{rankItem(0, 102, 30), rankItem(1, 100, 45)}, 1, SweepReasonTieFaster},
		{"equal speed picks lower memory", []SweepItem{withMemory(rankItem(0, 100, 30), 6), withMemory(rankItem(1, 101, 30), 4)}, 1, SweepReasonTieLowerMemory},
		{"floor is inclusive", []SweepItem{rankItem(0, 90, 20), rankItem(1, 119, 19.9)}, 0, SweepReasonOnlyQualified},
	}
	for _, tc := range cases {
		got := RecommendSweep(tc.items, 20)
		if got.Index == nil || *got.Index != tc.want || got.Reason != tc.reason {
			t.Errorf("%s: got %+v want #%d %s", tc.name, got, tc.want, tc.reason)
		}
	}
}

func TestRankSweepItemsKeepsMissingMetricsOutOfRanking(t *testing.T) {
	incomplete := rankItem(2, 119, 99)
	incomplete.Metrics.QualityComplete = ptr(false)
	noSpeed := rankItem(3, 110, 0)
	noSpeed.Metrics.OutputTokensPerSecond = nil
	failed := rankItem(4, 120, 99)
	failed.Status = SweepItemFailed
	noMemory := rankItem(6, 118, 50)
	noMemory.Metrics.PeakMemoryBytes = nil
	items := []SweepItem{rankItem(0, 90, 30), rankItem(1, 95, 10), incomplete, noSpeed, failed, rankItem(5, 80, 15), noMemory}
	r := RankSweepItems(items, 20, nil)
	if !slices.Equal(r.Qualified, []int{0}) || !slices.Equal(r.BelowFloor, []int{5, 1}) || !slices.Equal(r.Unranked, []int{2, 3, 6}) {
		t.Fatalf("ranking %+v", r)
	}
	if got := SweepPromotion(r, 2); !slices.Equal(got, []int{0, 5}) {
		t.Fatalf("promotion %v", got)
	}
	onlyRound1 := RankSweepItems(items, 20, func(it SweepItem) bool { return it.Index < 2 })
	if !slices.Equal(onlyRound1.Qualified, []int{0}) || !slices.Equal(onlyRound1.BelowFloor, []int{1}) {
		t.Fatalf("filtered ranking %+v", onlyRound1)
	}
}

func TestRankSweepItemsOrdersRepeatedlyByRule(t *testing.T) {
	items := []SweepItem{rankItem(0, 110, 30), rankItem(1, 109, 50), rankItem(2, 100, 80), rankItem(3, 107, 70)}
	r := RankSweepItems(items, 20, nil)
	// 1 ties 0 and is faster; then 0 vs 3 (gap 3) keeps quality; 3 before 2.
	if !slices.Equal(r.Qualified, []int{1, 0, 3, 2}) {
		t.Fatalf("order %v", r.Qualified)
	}
}

func TestRecommendSweepWithoutQualifiedListsNearestThree(t *testing.T) {
	items := []SweepItem{rankItem(0, 100, 5), rankItem(1, 100, 18), rankItem(2, 100, 12), rankItem(3, 100, 19), rankItem(4, 100, 1)}
	got := RecommendSweep(items, 20)
	if got.Index != nil || got.Reason != "" || !slices.Equal(got.Nearest, []int{3, 1, 2}) {
		t.Fatalf("no-qualified recommendation %+v", got)
	}
}

func withDecode(it SweepItem, tps float64) SweepItem {
	it.Metrics.DecodeTokensPerSecond = ptr(tps)
	return it
}

func TestSweepRanksByDecodeOnlyWhenEveryItemHasIt(t *testing.T) {
	// Output throughput says #0 is too slow; decode speed says both clear the floor, so quality picks #0.
	slow, fast := withDecode(rankItem(0, 110, 6), 32), withDecode(rankItem(1, 90, 25), 40)
	got := RecommendSweep([]SweepItem{slow, fast}, 20)
	if got.SpeedMetric != SweepSpeedDecode || got.Index == nil || *got.Index != 0 {
		t.Fatalf("decode batch: %+v", got)
	}
	// One item without decode speed (e.g. vLLM) puts the whole batch back on output throughput.
	mixed := RecommendSweep([]SweepItem{withDecode(rankItem(0, 110, 6), 32), rankItem(1, 90, 25)}, 20)
	if mixed.SpeedMetric != SweepSpeedOutput || mixed.Index == nil || *mixed.Index != 1 {
		t.Fatalf("mixed batch must not mix metrics: %+v", mixed)
	}
	if SweepSpeedMetricFor(nil) != SweepSpeedOutput {
		t.Fatal("empty batch should default to output throughput")
	}
}

func TestSweepDisplayMetricHonoursTheSavedRecommendation(t *testing.T) {
	items := []SweepItem{withDecode(rankItem(0, 110, 6), 32)}
	live := SweepRecord{Items: items}
	if SweepDisplayMetric(live) != SweepSpeedDecode {
		t.Fatal("a running batch shows its live metric")
	}
	// A record saved before speed_metric existed was ranked by output throughput.
	old := SweepRecord{Items: items, Recommendation: &SweepRecommendation{Nearest: []int{0}}}
	if SweepDisplayMetric(old) != SweepSpeedOutput {
		t.Fatal("older recommendations must keep showing output throughput")
	}
	saved := SweepRecord{Items: items, Recommendation: &SweepRecommendation{SpeedMetric: SweepSpeedDecode}}
	if SweepDisplayMetric(saved) != SweepSpeedDecode {
		t.Fatal("saved metric ignored")
	}
}
