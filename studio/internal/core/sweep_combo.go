package core

import (
	"cmp"
	"log"
	"slices"
	"strings"
)

// SweepDefaultComboContext is the shared round-1 context, clamped to each model's limit.
const SweepDefaultComboContext = 8192

// SweepComboRequest is the round-1 engine × model funnel plus the per-family round-2 grid.
type SweepComboRequest struct {
	Engines     []string          `json:"engines"`
	Models      []string          `json:"models"`
	ContextSize int64             `json:"context_size,omitempty"`
	PromoteK    int               `json:"promote_k,omitempty"`
	Round2Axes  []SweepFamilyAxes `json:"round2_axes,omitempty"`
}

// SweepComboPlan previews round 1; Round2Max is the worst-case round-2 size over any top-K promotion.
type SweepComboPlan struct {
	Items     []SweepPlanItem `json:"items"`
	Round2Max int             `json:"round2_max"`
}

func uniqueNames(names []string) bool {
	seen := map[string]bool{}
	for _, n := range names {
		if strings.TrimSpace(n) == "" || seen[n] {
			return false
		}
		seen[n] = true
	}
	return len(names) > 0
}

// NormalizeSweepComboRequest validates inputs and fills defaults for context and K.
func NormalizeSweepComboRequest(req SweepComboRequest) (SweepComboRequest, *ApiError) {
	req = clone(req)
	if !uniqueNames(req.Engines) || !uniqueNames(req.Models) || req.ContextSize < 0 || req.PromoteK < 0 || req.PromoteK > SweepMaxItems {
		return req, Err("invalid_input")
	}
	if len(req.Engines)*len(req.Models) > SweepMaxItems {
		return req, Err("sweep_too_large")
	}
	req.ContextSize = cmp.Or(req.ContextSize, SweepDefaultComboContext)
	req.PromoteK = cmp.Or(req.PromoteK, SweepDefaultPromoteK)
	seen := map[string]bool{}
	for _, fa := range req.Round2Axes {
		if seen[fa.Family] {
			return req, Err("invalid_input")
		}
		seen[fa.Family] = true
		if _, apiErr := validateSweepAxes(fa.Family, fa.Axes); apiErr != nil {
			return req, apiErr
		}
	}
	return req, nil
}

func sweepComboFamily(eng EngineAsset) string { return cmp.Or(eng.Family, "llama-cpp") }

func comboAxesFor(req SweepComboRequest, family string) []SweepAxis {
	c := SweepCombo{Round2Axes: req.Round2Axes}
	return c.round2Axes(family)
}

func sweepGridSize(axes []SweepAxis) int {
	if len(axes) == 0 {
		return 0
	}
	n := 1
	for _, a := range axes {
		n *= len(a.Values)
	}
	return n
}

// BuildSweepCombos expands engines × models at default parameters; engines and models follow req order.
func BuildSweepCombos(req SweepComboRequest, engines []EngineAsset, models []ModelAsset) SweepComboPlan {
	items := make([]SweepPlanItem, 0, len(engines)*len(models))
	for _, eng := range engines {
		for _, m := range models {
			ctx := req.ContextSize
			if m.ContextLength != nil && *m.ContextLength > 0 {
				ctx = min(ctx, *m.ContextLength)
			}
			it := SweepPlanItem{Index: len(items), Family: sweepComboFamily(eng), Status: SweepItemPending,
				Request: StandaloneStartRequest{Model: m.Name, Engine: eng.Name, ContextSize: ctx}}
			if !CompatibleStandaloneEngine(m, eng) {
				it.Status, it.Reason = SweepItemExcluded, SweepExcludeIncompatible
			}
			items = append(items, it)
		}
	}
	return SweepComboPlan{Items: items}
}

// FinishSweepComboPlan bounds round 2 by the K largest grids among combos that can still run.
func FinishSweepComboPlan(req SweepComboRequest, plan *SweepComboPlan) *ApiError {
	var sizes []int
	for _, it := range plan.Items {
		if it.Status == SweepItemPending {
			sizes = append(sizes, sweepGridSize(comboAxesFor(req, it.Family)))
		}
	}
	slices.SortFunc(sizes, func(a, b int) int { return b - a })
	plan.Round2Max = 0
	for _, n := range sizes[:min(req.PromoteK, len(sizes))] {
		plan.Round2Max += n
	}
	switch {
	case len(sizes) == 0:
		return Err("sweep_nothing_to_run")
	case plan.Round2Max > SweepMaxItems:
		return Err("sweep_too_large")
	}
	return nil
}

// PlanSweepCombos plans round 1 on this machine.
func (s *Service) PlanSweepCombos(req SweepComboRequest) (SweepComboPlan, *ApiError) {
	return s.PlanSweepCombosOn(LocalNodeID, req)
}

// PlanSweepCombosOn previews round 1 on a node, excluding incompatible and over-budget combos.
func (s *Service) PlanSweepCombosOn(nodeID string, req SweepComboRequest) (SweepComboPlan, *ApiError) {
	req, apiErr := NormalizeSweepComboRequest(req)
	if apiErr != nil {
		return SweepComboPlan{}, apiErr
	}
	src, apiErr := s.sweepPlanSourceFor(nodeID)
	if apiErr != nil {
		return SweepComboPlan{}, apiErr
	}
	engines := make([]EngineAsset, 0, len(req.Engines))
	for _, name := range req.Engines {
		e, ok := src.engine(name)
		if !ok {
			return SweepComboPlan{}, Err("not_found")
		}
		engines = append(engines, e)
	}
	models := make([]ModelAsset, 0, len(req.Models))
	for _, name := range req.Models {
		m, ok := src.model(name)
		if !ok {
			return SweepComboPlan{}, Err("not_found")
		}
		models = append(models, m)
	}
	plan := BuildSweepCombos(req, engines, models)
	excludeUnrunnable(plan.Items, src.platform, func(it SweepPlanItem) string { return it.Family })
	excludeOverBudget(plan.Items, src.budget)
	return plan, FinishSweepComboPlan(req, &plan)
}

func sameStartRequest(a, b StandaloneStartRequest) bool {
	eqInt := func(x, y *int) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	return a.Model == b.Model && a.Engine == b.Engine && a.ContextSize == b.ContextSize &&
		eqInt(a.GPULayers, b.GPULayers) && eqInt(a.Threads, b.Threads) && slices.Equal(a.ExtraArgs, b.ExtraArgs)
}

func nextSweepIndex(items []SweepItem) int {
	next := 0
	for _, it := range items {
		next = max(next, it.Index+1)
	}
	return next
}

// promoteSweep freezes the round-1 top K and appends each one's round-2 grid; it reports whether items were added.
func (s *Service) promoteSweep(t sweepTarget, rec *SweepRecord) bool {
	if !rec.IsCombo() || rec.Combo.PromotedAt != "" {
		return false
	}
	c := rec.Combo
	c.PromotedSpeedMetric = SweepSpeedMetricFor(rec.Items)
	ranking := RankSweepItemsBy(rec.Items, rec.SpeedFloorTPS, c.PromotedSpeedMetric, func(it SweepItem) bool { return it.Round == sweepComboRound })
	c.Promoted, c.PromotedAt = SweepPromotion(ranking, c.PromoteK), now()
	next, added := nextSweepIndex(rec.Items), false
	for _, idx := range c.Promoted {
		parent, ok := rec.ItemByIndex(idx)
		axes := c.round2Axes(parent.Family)
		if !ok || len(axes) == 0 {
			continue
		}
		items, apiErr := t.PlanItems(parent.Request, axes)
		if apiErr != nil {
			log.Printf("sweep %s: round 2 plan for item %d failed: %s", rec.ID, idx, apiErr.Code)
			continue
		}
		for _, pi := range items {
			if sameStartRequest(pi.Request, parent.Request) {
				continue
			}
			pi.Index, pi.Family = next, parent.Family
			next++
			p := idx
			rec.Items = append(rec.Items, SweepItem{SweepPlanItem: pi, Round: sweepParamRound, Parent: &p})
			added = true
		}
	}
	s.persistSweep(rec)
	return added
}

func sweepItemsFromComboPlan(plan SweepComboPlan) []SweepItem {
	items := make([]SweepItem, 0, len(plan.Items))
	for _, it := range plan.Items {
		items = append(items, SweepItem{SweepPlanItem: it, Round: sweepComboRound})
	}
	return items
}

// sweepPrep plans a batch's first items; it is called again after hardware capture and after services stop.
type sweepPrep struct {
	engines []string
	plan    func() (family string, items []SweepItem, apiErr *ApiError)
}

func (s *Service) sweepPrepFor(req SweepStartRequest, rec *SweepRecord) (sweepPrep, *ApiError) {
	if req.Combo == nil {
		planReq := SweepPlanRequest{Base: req.Base, Axes: req.Axes}
		return sweepPrep{engines: []string{req.Base.Engine}, plan: func() (string, []SweepItem, *ApiError) {
			plan, apiErr := s.PlanSweepOn(rec.NodeID, planReq)
			if apiErr != nil {
				return "", nil, apiErr
			}
			items, apiErr := sweepItemsFromPlan(plan)
			return plan.Family, items, apiErr
		}}, nil
	}
	combo, apiErr := NormalizeSweepComboRequest(*req.Combo)
	if apiErr != nil {
		return sweepPrep{}, apiErr
	}
	rec.Mode, rec.Axes = SweepModeCombo, nil
	rec.Combo = &SweepCombo{Engines: combo.Engines, Models: combo.Models, ContextSize: combo.ContextSize,
		PromoteK: combo.PromoteK, TieQuestions: SweepTieQuestions, Round2Axes: combo.Round2Axes}
	return sweepPrep{engines: combo.Engines, plan: func() (string, []SweepItem, *ApiError) {
		plan, apiErr := s.PlanSweepCombosOn(rec.NodeID, combo)
		if apiErr != nil {
			return "", nil, apiErr
		}
		return "", sweepItemsFromComboPlan(plan), nil
	}}, nil
}
