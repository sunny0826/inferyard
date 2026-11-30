package core

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
)

func comboAssets() ([]EngineAsset, []ModelAsset) {
	ctx := int64(4096)
	engines := []EngineAsset{{Name: "llama", Family: "llama-cpp"}, {Name: "vllm", Family: "vllm"}}
	models := []ModelAsset{{Name: "a.gguf", Format: "gguf", Available: true, ContextLength: &ctx}, {Name: "b.gguf", Format: "gguf", Available: true},
		{Name: "c-hf", Format: "directory", Available: true}}
	return engines, models
}

func TestBuildSweepCombosExcludesIncompatibleAndBoundsRound2(t *testing.T) {
	engines, models := comboAssets()
	req, apiErr := NormalizeSweepComboRequest(SweepComboRequest{Engines: []string{"llama", "vllm"}, Models: []string{"a.gguf", "b.gguf", "c-hf"},
		Round2Axes: []SweepFamilyAxes{
			{Family: "llama-cpp", Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"2", "4"}}}},
			{Family: "vllm", Axes: []SweepAxis{{Field: RunParamGPUMemoryUtil, Values: []string{"0.8", "0.85", "0.9"}}}},
		}})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if req.ContextSize != SweepDefaultComboContext || req.PromoteK != SweepDefaultPromoteK {
		t.Fatalf("defaults %+v", req)
	}
	plan := BuildSweepCombos(req, engines, models)
	if len(plan.Items) != 6 {
		t.Fatalf("items %d", len(plan.Items))
	}
	var pending []string
	for _, it := range plan.Items {
		if it.Status == SweepItemPending {
			pending = append(pending, it.Request.Engine+"/"+it.Request.Model)
		} else if it.Reason != SweepExcludeIncompatible {
			t.Fatalf("unexpected exclusion %+v", it)
		}
	}
	if !slices.Equal(pending, []string{"llama/a.gguf", "llama/b.gguf", "vllm/c-hf"}) {
		t.Fatalf("pending %v", pending)
	}
	if plan.Items[0].Request.ContextSize != 4096 || plan.Items[1].Request.ContextSize != SweepDefaultComboContext || plan.Items[5].Family != "vllm" {
		t.Fatalf("context clamp or family %+v", plan.Items)
	}
	if apiErr := FinishSweepComboPlan(req, &plan); apiErr != nil || plan.Round2Max != 7 {
		t.Fatalf("round2 max %d err %v", plan.Round2Max, apiErr)
	}
	req.PromoteK = 1
	if apiErr := FinishSweepComboPlan(req, &plan); apiErr != nil || plan.Round2Max != 3 {
		t.Fatalf("round2 max k=1 %d err %v", plan.Round2Max, apiErr)
	}
}

func TestNormalizeSweepComboRequestRejectsBadInput(t *testing.T) {
	many := make([]string, 25)
	for i := range many {
		many[i] = string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	cases := map[string]SweepComboRequest{
		"invalid_input":   {Engines: []string{"e", "e"}, Models: []string{"m"}},
		"sweep_too_large": {Engines: []string{"e"}, Models: many},
	}
	for code, req := range cases {
		if _, apiErr := NormalizeSweepComboRequest(req); apiErr == nil || apiErr.Code != code {
			t.Errorf("%s: got %v", code, apiErr)
		}
	}
	if _, apiErr := NormalizeSweepComboRequest(SweepComboRequest{Engines: []string{"e"}, Models: []string{"m"},
		Round2Axes: []SweepFamilyAxes{{Family: "mlx-lm", Axes: []SweepAxis{{Field: SweepAxisContextSize, Values: []string{"4096"}}}}}}); apiErr == nil {
		t.Fatal("round-2 axes accepted for an engine family that cannot be tuned")
	}
}

func comboRunnerRecord(id string, contexts ...int64) SweepRecord {
	rec := sweepRunnerRecord(id, contexts...)
	rec.Mode, rec.Axes, rec.SpeedFloorTPS = SweepModeCombo, nil, 20
	rec.Combo = &SweepCombo{Engines: []string{"e"}, Models: []string{"m"}, ContextSize: 8192, PromoteK: 2, TieQuestions: SweepTieQuestions,
		Round2Axes: []SweepFamilyAxes{{Family: "llama-cpp", Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"1", "2"}}}}}}
	for i := range rec.Items {
		rec.Items[i].Round, rec.Items[i].Family = sweepComboRound, "llama-cpp"
	}
	return rec
}

func comboMetrics(passed int64, speed float64) ReportCompareMetrics {
	return ReportCompareMetrics{Passed: ptr(passed), OutputTokensPerSecond: ptr(speed), PeakMemoryBytes: ptr(float64(1 << 30))}
}

func TestComboSweepPromotesTopKIntoRound2AndRecommends(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.keyFor = func(req StandaloneStartRequest) int64 {
		if req.Threads != nil {
			return req.ContextSize + int64(*req.Threads)
		}
		return req.ContextSize
	}
	f.metrics = map[int64]ReportCompareMetrics{
		1000: comboMetrics(100, 30), 2000: comboMetrics(90, 50), 3000: comboMetrics(119, 10),
		1001: comboMetrics(100, 35), 1002: comboMetrics(99, 45),
	}
	rec := comboRunnerRecord("combo", 1000, 2000, 3000)
	waitSweepDone(t, startFakeSweep(t, env.s, f, rec))
	got, apiErr := env.s.LoadSweep("combo")
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if got.State != SweepStateCompleted || !slices.Equal(got.Combo.Promoted, []int{0, 1}) || got.Combo.PromotedAt == "" {
		t.Fatalf("state %s combo %+v", got.State, got.Combo)
	}
	if want := []string{"svc-1000", "svc-2000", "svc-3000", "svc-1001", "svc-1002", "svc-2001", "svc-2002"}; !slices.Equal(f.started, want) {
		t.Fatalf("run order %v", f.started)
	}
	for _, it := range got.Items[3:] {
		if it.Round != sweepParamRound || it.Parent == nil || it.Status != SweepItemDone {
			t.Fatalf("round-2 item %+v", it)
		}
	}
	if *got.Items[3].Parent != 0 || *got.Items[5].Parent != 1 || got.Items[6].Index != 6 {
		t.Fatalf("round-2 parents %+v", got.Items[3:])
	}
	r := got.Recommendation
	if r == nil || r.Index == nil || *r.Index != 4 || r.Reason != SweepReasonTieFaster {
		t.Fatalf("recommendation %+v", r)
	}
}

func TestComboSweepWithoutQualifiedStillTunesClosestAndReportsNearest(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	f := newFakeSweepTarget()
	f.metrics = map[int64]ReportCompareMetrics{1000: comboMetrics(100, 5), 2000: comboMetrics(100, 15), 3000: comboMetrics(100, 10)}
	rec := comboRunnerRecord("slow", 1000, 2000, 3000)
	rec.Combo.Round2Axes = nil
	waitSweepDone(t, startFakeSweep(t, env.s, f, rec))
	got, _ := env.s.LoadSweep("slow")
	if !slices.Equal(got.Combo.Promoted, []int{1, 2}) || len(got.Items) != 3 {
		t.Fatalf("promotion %+v items %d", got.Combo, len(got.Items))
	}
	if r := got.Recommendation; r == nil || r.Index != nil || !slices.Equal(r.Nearest, []int{1, 2, 0}) {
		t.Fatalf("recommendation %+v", got.Recommendation)
	}
}

func TestComboSweepAwaitingPromotionCountsAsOpen(t *testing.T) {
	rec := comboRunnerRecord("open", 1000)
	rec.Items[0].Status = SweepItemDone
	if !hasOpenSweepItems(&rec) {
		t.Fatal("a combo batch that has not promoted yet must resume as interrupted, not complete")
	}
	rec.Combo.PromotedAt = now()
	if hasOpenSweepItems(&rec) {
		t.Fatal("promoted batch with settled items is still open")
	}
}

func TestStartSweepComboPlansRoundOneOnRealRegistry(t *testing.T) {
	gib := int64(1 << 30)
	hw, _ := json.Marshal(map[string]any{"hardware": map[string]any{"apple_silicon": true, "memory_total_bytes": 32 * gib, "memory_available_bytes": 30 * gib}})
	s, _, engine := setupMultiServiceTestEnv(t, map[string]int64{"small.gguf": gib, "huge.gguf": 80 * gib}, hw)
	f := newFakeSweepTarget()
	s.sweepTarget = f
	rec, apiErr := s.StartSweep(context.Background(), SweepStartRequest{Combo: &SweepComboRequest{
		Engines: []string{engine}, Models: []string{"small.gguf", "huge.gguf"}, ContextSize: 4096, PromoteK: 1,
		Round2Axes: []SweepFamilyAxes{{Family: "llama-cpp", Axes: []SweepAxis{{Field: SweepAxisContextSize, Values: []string{"2048", "4096"}}}}},
	}})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	s.waitSweepDone()
	got, apiErr := s.LoadSweep(rec.ID)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if !got.IsCombo() || len(got.Hardware.Hardware) == 0 || got.Base.Model != "small.gguf" || got.State != SweepStateCompleted {
		t.Fatalf("record %+v", got)
	}
	if got.Items[0].Round != sweepComboRound || got.Items[1].Status != SweepItemExcluded || got.Items[1].Reason != SweepExcludeMemoryExceeded {
		t.Fatalf("round 1 %+v", got.Items[:2])
	}
	// The 4096 value equals round 1's own config, so only 2048 is new in round 2.
	if len(got.Items) != 3 || got.Items[2].Request.ContextSize != 2048 || !slices.Equal(got.Combo.Promoted, []int{0}) {
		t.Fatalf("round 2 %+v", got.Items)
	}
	if got.Recommendation == nil || got.Recommendation.Index == nil {
		t.Fatalf("recommendation %+v", got.Recommendation)
	}
}
