package core

import (
	"math"
	"slices"
)

const (
	// SweepTieQuestions is the pass-count gap (out of 120 zh-core questions) treated as a tie.
	SweepTieQuestions    = 2
	SweepDefaultPromoteK = 3
	sweepNearestCount    = 3

	SweepReasonOnlyQualified  = "only_qualified"
	SweepReasonBestQuality    = "best_quality"
	SweepReasonTieFaster      = "tie_faster"
	SweepReasonTieLowerMemory = "tie_lower_memory"
)

// Speed metrics a batch ranks by, shared with report comparison: engine decode speed or output throughput.
const (
	SweepSpeedDecode = CompareSpeedDecode
	SweepSpeedOutput = CompareSpeedOutput
)

// SweepRecommendation is the final pick; Index is nil when no combo met the speed floor.
type SweepRecommendation struct {
	Index       *int   `json:"index,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Nearest     []int  `json:"nearest,omitempty"`
	SpeedMetric string `json:"speed_metric,omitempty"`
}

// SweepRanking orders finished items by item Index: Qualified best first, BelowFloor fastest first.
type SweepRanking struct {
	Qualified  []int `json:"qualified"`
	BelowFloor []int `json:"below_floor"`
	Unranked   []int `json:"unranked"`
}

// SweepSpeedMetricFor ranks by decode speed only when every finished item reports it, so a batch never mixes metrics.
func SweepSpeedMetricFor(items []SweepItem) string {
	seen := false
	for _, it := range items {
		if it.Status != SweepItemDone || it.Metrics == nil {
			continue
		}
		if it.Metrics.DecodeTokensPerSecond == nil {
			return SweepSpeedOutput
		}
		seen = true
	}
	if !seen {
		return SweepSpeedOutput
	}
	return SweepSpeedDecode
}

// SweepSpeedTPS is the speed the floor applies to under the batch's metric.
func SweepSpeedTPS(m *ReportCompareMetrics, metric string) *float64 {
	return CompareSpeed(m, metric)
}

func sweepPassed(m *ReportCompareMetrics) (int64, bool) {
	if m == nil || m.Passed == nil || (m.QualityComplete != nil && !*m.QualityComplete) {
		return 0, false
	}
	return *m.Passed, true
}

type sweepRankEntry struct {
	index  int
	passed int64
	speed  float64
	memory float64
}

func sweepEntry(it SweepItem, metric string) (sweepRankEntry, bool) {
	passed, okPassed := sweepPassed(it.Metrics)
	speed := SweepSpeedTPS(it.Metrics, metric)
	if !okPassed || speed == nil || math.IsNaN(*speed) || it.Metrics.PeakMemoryBytes == nil {
		return sweepRankEntry{}, false
	}
	return sweepRankEntry{index: it.Index, passed: passed, speed: *speed, memory: *it.Metrics.PeakMemoryBytes}, true
}

// SweepUnranked reports a finished item that lacks pass count, speed or peak memory and so sits out ranking.
func SweepUnranked(it SweepItem, metric string) bool {
	_, ok := sweepEntry(it, metric)
	return it.Status == SweepItemDone && !ok
}

// fasterOrLighter breaks a quality tie by speed, then lower peak memory, then plan order.
func fasterOrLighter(a, b sweepRankEntry) bool {
	if a.speed != b.speed {
		return a.speed > b.speed
	}
	if a.memory != b.memory {
		return a.memory < b.memory
	}
	return a.index < b.index
}

// pickBest applies quality-first with the tie window, returning the winner's position and why it won.
func pickBest(es []sweepRankEntry) (int, string) {
	maxPassed := es[0].passed
	for _, e := range es[1:] {
		maxPassed = max(maxPassed, e.passed)
	}
	best, tied := -1, 0
	for i, e := range es {
		if e.passed < maxPassed-SweepTieQuestions {
			continue
		}
		tied++
		if best < 0 || fasterOrLighter(e, es[best]) {
			best = i
		}
	}
	switch {
	case len(es) == 1:
		return best, SweepReasonOnlyQualified
	case tied == 1:
		return best, SweepReasonBestQuality
	}
	for i, e := range es {
		if i != best && e.passed >= maxPassed-SweepTieQuestions && e.speed == es[best].speed {
			return best, SweepReasonTieLowerMemory
		}
	}
	return best, SweepReasonTieFaster
}

// SweepDisplayMetric is the metric a result page shows: the saved recommendation's (older records ranked by
// output throughput), or the live batch metric while the batch has no recommendation yet.
func SweepDisplayMetric(rec SweepRecord) string {
	if rec.Recommendation != nil {
		if rec.Recommendation.SpeedMetric != "" {
			return rec.Recommendation.SpeedMetric
		}
		return SweepSpeedOutput
	}
	return SweepSpeedMetricFor(rec.Items)
}

// RankSweepItems ranks finished items that include accepts under the batch metric of items.
func RankSweepItems(items []SweepItem, floor float64, include func(SweepItem) bool) SweepRanking {
	return RankSweepItemsBy(items, floor, SweepSpeedMetricFor(items), include)
}

// RankSweepItemsBy ranks under a given metric; items missing pass count, speed or peak memory stay unranked.
func RankSweepItemsBy(items []SweepItem, floor float64, metric string, include func(SweepItem) bool) SweepRanking {
	r := SweepRanking{Qualified: []int{}, BelowFloor: []int{}, Unranked: []int{}}
	var qualified, below []sweepRankEntry
	for _, it := range items {
		if it.Status != SweepItemDone || (include != nil && !include(it)) {
			continue
		}
		e, ok := sweepEntry(it, metric)
		switch {
		case !ok:
			r.Unranked = append(r.Unranked, it.Index)
		case e.speed >= floor:
			qualified = append(qualified, e)
		default:
			below = append(below, e)
		}
	}
	for len(qualified) > 0 {
		i, _ := pickBest(qualified)
		r.Qualified = append(r.Qualified, qualified[i].index)
		qualified = slices.Delete(qualified, i, i+1)
	}
	slices.SortStableFunc(below, func(a, b sweepRankEntry) int {
		if fasterOrLighter(a, b) {
			return -1
		}
		return 1
	})
	for _, e := range below {
		r.BelowFloor = append(r.BelowFloor, e.index)
	}
	return r
}

// SweepPromotion takes the top k: qualified first, then the combos closest to the floor so tuning can lift them.
func SweepPromotion(r SweepRanking, k int) []int {
	all := append(slices.Clone(r.Qualified), r.BelowFloor...)
	return all[:min(k, len(all))]
}

// RecommendSweep picks one item across every round, or lists the closest misses when none meets the floor.
func RecommendSweep(items []SweepItem, floor float64) SweepRecommendation {
	metric := SweepSpeedMetricFor(items)
	var qualified []sweepRankEntry
	for _, it := range items {
		if it.Status != SweepItemDone {
			continue
		}
		if e, ok := sweepEntry(it, metric); ok && e.speed >= floor {
			qualified = append(qualified, e)
		}
	}
	if len(qualified) > 0 {
		i, reason := pickBest(qualified)
		idx := qualified[i].index
		return SweepRecommendation{Index: &idx, Reason: reason, SpeedMetric: metric}
	}
	below := RankSweepItems(items, floor, nil).BelowFloor
	return SweepRecommendation{Nearest: slices.Clone(below[:min(sweepNearestCount, len(below))]), SpeedMetric: metric}
}
