package core

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	SweepMaxItems = 24

	SweepAxisContextSize RunParamField = "context_size"

	SweepItemPending  = "pending"
	SweepItemExcluded = "excluded"

	SweepExcludeInvalidCombo   = "invalid_combo"
	SweepExcludeIncompatible   = "format_incompatible"
	SweepExcludeContextLimit   = "context_exceeds_model"
	SweepExcludeMemoryExceeded = "memory_exceeded"
	SweepExcludePlatform       = "engine_platform_unsupported"
)

// SweepAxis is one tuned parameter and its candidate values, in user order.
type SweepAxis struct {
	Field  RunParamField `json:"field"`
	Values []string      `json:"values"`
}

type SweepPlanRequest struct {
	Base StandaloneStartRequest `json:"base"`
	Axes []SweepAxis            `json:"axes"`
}

type SweepPlanItem struct {
	Index       int                      `json:"index"`
	Family      string                   `json:"family,omitempty"`
	Values      map[RunParamField]string `json:"values"`
	Params      RunParams                `json:"params"`
	Request     StandaloneStartRequest   `json:"request"`
	Status      string                   `json:"status"`
	Reason      string                   `json:"reason,omitempty"`
	EstimatedGB *float64                 `json:"estimated_gb,omitempty"`
	AvailableGB *float64                 `json:"available_gb,omitempty"`
}

type SweepPlan struct {
	Family string          `json:"family"`
	Items  []SweepPlanItem `json:"items"`
}

// SweepAxesForFamily lists the fields a sweep may tune for an engine family.
func SweepAxesForFamily(family string) []RunParamField {
	switch {
	case isLlamaFamily(family):
		return []RunParamField{SweepAxisContextSize, RunParamGPULayers, RunParamThreads, RunParamFlashAttn, RunParamKVCacheType}
	case family == "vllm":
		return []RunParamField{SweepAxisContextSize, RunParamGPUMemoryUtil, RunParamKVCacheDtype}
	}
	return nil
}

// SweepValueKey canonicalizes a valid candidate so "04" and "4" count as one value.
func SweepValueKey(field RunParamField, v string) string {
	if field == RunParamGPUMemoryUtil {
		f, _ := strconv.ParseFloat(v, 64)
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		return strconv.FormatInt(n, 10)
	}
	return v
}

func sweepValueKey(field RunParamField, v string) string { return SweepValueKey(field, v) }

func isFloatCacheType(v string) bool { return v == "f32" || v == "f16" || v == "bf16" }

var vllmFP8CacheDtypes = []string{"fp8", "fp8_e4m3", "fp8_e5m2"}

// syncLeftoverGPULayers mirrors the last valued -ngl left in ExtraArgs into GPULayers so budget and launch agree.
func syncLeftoverGPULayers(p *RunParams) {
	spans := collectRunParamSpans(p.ExtraArgs, []runParamSpec{gpuLayerSpec})[gpuLayerSpec.key]
	for i := len(spans) - 1; i >= 0; i-- {
		if !spans[i].valid {
			continue
		}
		if n, err := strconv.Atoi(spans[i].val); err == nil && n >= -1 {
			p.GPULayers = &n
		} else {
			p.GPULayers = nil
		}
		return
	}
}

func lastFlagValue(args []string, spec runParamSpec) (string, bool) {
	return effectiveRunParamValue(collectRunParamSpans(args, []runParamSpec{spec})[spec.key])
}

func isDecimalFloatLiteral(v string) bool {
	if v == "" || strings.TrimSpace(v) != v {
		return false
	}
	for _, r := range v {
		if !((r >= '0' && r <= '9') || r == '.' || r == '+' || r == '-' || r == 'e' || r == 'E') {
			return false
		}
	}
	return true
}

// ValidSweepValue reports whether v is a valid candidate value for the given sweep axis.
func ValidSweepValue(field RunParamField, v string) bool {
	switch field {
	case SweepAxisContextSize:
		n, err := strconv.ParseInt(v, 10, 64)
		return err == nil && n > 0
	case RunParamGPULayers:
		n, err := strconv.Atoi(v)
		return err == nil && n >= -1
	case RunParamThreads:
		n, err := strconv.Atoi(v)
		return err == nil && n > 0
	case RunParamFlashAttn:
		return v == "on" || v == "off"
	case RunParamKVCacheType:
		return v == "f16" || v == "q8_0" || v == "q4_0"
	case RunParamGPUMemoryUtil:
		if !isDecimalFloatLiteral(v) {
			return false
		}
		f, err := strconv.ParseFloat(v, 64)
		return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 && f <= 1
	case RunParamKVCacheDtype:
		return v == "auto" || slices.Contains(vllmFP8CacheDtypes, v)
	}
	return false
}

func validSweepValue(field RunParamField, v string) bool { return ValidSweepValue(field, v) }

func setSweepValue(p *RunParams, field RunParamField, v string) {
	switch field {
	case SweepAxisContextSize:
		p.ContextSize, _ = strconv.ParseInt(v, 10, 64)
	case RunParamGPULayers:
		n, _ := strconv.Atoi(v)
		p.GPULayers = &n
	case RunParamThreads:
		n, _ := strconv.Atoi(v)
		p.Threads = &n
	case RunParamFlashAttn:
		p.FlashAttn = v
	case RunParamKVCacheType:
		p.KVCacheType = v
	case RunParamGPUMemoryUtil:
		p.GPUMemoryUtil = v
	case RunParamKVCacheDtype:
		p.KVCacheDtype = v
	}
}

func validateSweepAxes(family string, axes []SweepAxis) (int, *ApiError) {
	allowed := SweepAxesForFamily(family)
	if len(allowed) == 0 {
		return 0, Err("sweep_engine_unsupported")
	}
	if len(axes) == 0 {
		return 0, Err("invalid_input")
	}
	total, seen := 1, map[RunParamField]bool{}
	for _, axis := range axes {
		if !slices.Contains(allowed, axis.Field) || seen[axis.Field] || len(axis.Values) == 0 {
			return 0, Err("invalid_input")
		}
		seen[axis.Field] = true
		uniq := map[string]bool{}
		for _, v := range axis.Values {
			if !validSweepValue(axis.Field, v) || uniq[sweepValueKey(axis.Field, v)] {
				return 0, Err("invalid_input")
			}
			uniq[sweepValueKey(axis.Field, v)] = true
		}
		total *= len(axis.Values)
		if total > SweepMaxItems {
			return 0, Err("sweep_too_large")
		}
	}
	return total, nil
}

// BuildSweepItems expands the axes over the base request without memory checks.
func BuildSweepItems(family string, base StandaloneStartRequest, axes []SweepAxis, contextLimit *int64) ([]SweepPlanItem, *ApiError) {
	if apiErr := validateStandaloneStartRequest(base); apiErr != nil {
		return nil, apiErr
	}
	if HasForbiddenStandaloneExtraArgs(base.ExtraArgs) {
		return nil, Err("invalid_input")
	}
	total, apiErr := validateSweepAxes(family, axes)
	if apiErr != nil {
		return nil, apiErr
	}
	base.PresetName, base.Port, base.LANAccess = "", 0, false
	base.ExtraArgs, _ = sanitizeExtraArgs(base.ExtraArgs)
	baseParams := ParseRunParams(family, base)
	var changed []RunParamField
	for _, axis := range axes {
		if axis.Field != SweepAxisContextSize {
			changed = append(changed, axis.Field)
		}
	}
	items := make([]SweepPlanItem, 0, total)
	for i := range total {
		values := map[RunParamField]string{}
		p := baseParams
		rest := i
		for a := len(axes) - 1; a >= 0; a-- {
			v := axes[a].Values[rest%len(axes[a].Values)]
			rest /= len(axes[a].Values)
			values[axes[a].Field] = v
			setSweepValue(&p, axes[a].Field, v)
		}
		p = p.DropShadowedFlags(family, changed...)
		if isLlamaFamily(family) {
			syncLeftoverGPULayers(&p)
		}
		item := SweepPlanItem{Index: i, Values: values, Params: p, Request: p.Apply(family, base), Status: SweepItemPending}
		if apiErr := validateStandaloneStartRequest(item.Request); apiErr != nil {
			return nil, apiErr
		}
		cacheV, _ := lastFlagValue(item.Request.ExtraArgs, cacheVSpec)
		flash, _ := lastFlagValue(item.Request.ExtraArgs, flashAttnSpec)
		switch {
		case isLlamaFamily(family) && cacheV != "" && !isFloatCacheType(cacheV) && flash == "off":
			item.Status, item.Reason = SweepItemExcluded, SweepExcludeInvalidCombo
		case contextLimit != nil && *contextLimit > 0 && p.ContextSize > *contextLimit:
			item.Status, item.Reason = SweepItemExcluded, SweepExcludeContextLimit
		}
		items = append(items, item)
	}
	return items, nil
}

// PlanSweep plans on this machine.
func (s *Service) PlanSweep(req SweepPlanRequest) (SweepPlan, *ApiError) {
	return s.PlanSweepOn(LocalNodeID, req)
}

// PlanSweepOn builds the grid and excludes combos that cannot fit when the sweep runs alone on the node.
func (s *Service) PlanSweepOn(nodeID string, req SweepPlanRequest) (SweepPlan, *ApiError) {
	src, apiErr := s.sweepPlanSourceFor(nodeID)
	if apiErr != nil {
		return SweepPlan{}, apiErr
	}
	engine, ok := src.engine(req.Base.Engine)
	if !ok {
		return SweepPlan{}, Err("not_found")
	}
	model, ok := src.model(req.Base.Model)
	if !ok {
		return SweepPlan{}, Err("not_found")
	}
	family := engine.Family
	items, apiErr := BuildSweepItems(family, req.Base, req.Axes, model.ContextLength)
	if apiErr != nil {
		return SweepPlan{}, apiErr
	}
	if !CompatibleStandaloneEngine(model, engine) {
		for i := range items {
			if items[i].Status == SweepItemPending {
				items[i].Status, items[i].Reason = SweepItemExcluded, SweepExcludeIncompatible
			}
		}
	}
	excludeUnrunnable(items, src.platform, func(SweepPlanItem) string { return family })
	excludeOverBudget(items, src.budget)
	return SweepPlan{Family: family, Items: items}, nil
}

// excludeOverBudget drops pending items whose memory estimate exceeds what the node has when the sweep runs alone.
func excludeOverBudget(items []SweepPlanItem, budgetFor func(StandaloneStartRequest) ServiceMemoryBudget) {
	for i := range items {
		if items[i].Status != SweepItemPending {
			continue
		}
		budget := budgetFor(items[i].Request)
		if !budget.Known {
			continue
		}
		est, avail := budget.EstimatedGB, budget.AvailableGB
		items[i].EstimatedGB, items[i].AvailableGB = &est, &avail
		if est > avail+1e-6 {
			items[i].Status, items[i].Reason = SweepItemExcluded, SweepExcludeMemoryExceeded
		}
	}
}

func findRegistryEntry(entries []registryEntry, name string) (registryEntry, bool) {
	if name == "" {
		return registryEntry{}, false
	}
	for _, e := range entries {
		if e.model.Name == name || e.engine.Name == name {
			return e, true
		}
	}
	return registryEntry{}, false
}
