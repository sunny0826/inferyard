package core

import (
	"slices"
	"strconv"
	"strings"
)

const (
	RunParamsTierBalanced   = "balanced"
	RunParamsTierMemory     = "memory"
	RunParamsTierThroughput = "throughput"
	RunParamsTierCustom     = "custom"
)

type RunParams struct {
	ContextSize    int64    `json:"context_size"`
	GPULayers      *int     `json:"gpu_layers,omitempty"`
	Threads        *int     `json:"threads,omitempty"`
	FlashAttn      string   `json:"flash_attn,omitempty"`
	KVCacheType    string   `json:"kv_cache_type,omitempty"`
	ParallelSlots  string   `json:"parallel_slots,omitempty"`
	GPUMemoryUtil  string   `json:"gpu_memory_utilization,omitempty"`
	TensorParallel string   `json:"tensor_parallel_size,omitempty"`
	KVCacheDtype   string   `json:"kv_cache_dtype,omitempty"`
	MaxNumSeqs     string   `json:"max_num_seqs,omitempty"`
	MaxTokens      string   `json:"max_tokens,omitempty"`
	OMLXMaxConc    string   `json:"omlx_max_concurrent_requests,omitempty"`
	OMLXMemGuard   string   `json:"omlx_memory_guard,omitempty"`
	OMLXHotCache   string   `json:"omlx_hot_cache_max_size,omitempty"`
	OMLXSSDCache   string   `json:"omlx_paged_ssd_cache_max_size,omitempty"`
	OMLXNoCache    string   `json:"omlx_no_cache,omitempty"`
	ExtraArgs      []string `json:"extra_args,omitempty"`
}

type runParamSpec struct {
	key      string
	names    []string
	boolean  bool
	flagOnly bool
	field    func(*RunParams) *string
}

var (
	gpuLayerFlagNames = []string{"--n-gpu-layers", "-ngl", "--gpu-layers"}
	threadFlagNames   = []string{"--threads", "-t"}
	flashAttnSpec     = runParamSpec{"-fa", []string{"-fa", "--flash-attn"}, true, false, func(p *RunParams) *string { return &p.FlashAttn }}
	parallelSpec      = runParamSpec{"-np", []string{"-np", "--parallel"}, false, false, func(p *RunParams) *string { return &p.ParallelSlots }}
	cacheKSpec        = runParamSpec{"-ctk", []string{"-ctk", "--cache-type-k"}, false, false, nil}
	cacheVSpec        = runParamSpec{"-ctv", []string{"-ctv", "--cache-type-v"}, false, false, nil}
	gpuLayerSpec      = runParamSpec{"-ngl", gpuLayerFlagNames, false, false, nil}
	threadSpec        = runParamSpec{"-t", threadFlagNames, false, false, nil}
	vllmSpecs         = []runParamSpec{
		{"--gpu-memory-utilization", []string{"--gpu-memory-utilization", "--device-memory-utilization"}, false, false, func(p *RunParams) *string { return &p.GPUMemoryUtil }},
		{"--tensor-parallel-size", []string{"--tensor-parallel-size", "-tp"}, false, false, func(p *RunParams) *string { return &p.TensorParallel }},
		{"--kv-cache-dtype", []string{"--kv-cache-dtype"}, false, false, func(p *RunParams) *string { return &p.KVCacheDtype }},
		{"--max-num-seqs", []string{"--max-num-seqs"}, false, false, func(p *RunParams) *string { return &p.MaxNumSeqs }},
	}
	mlxSpecs  = []runParamSpec{{"--max-tokens", []string{"--max-tokens"}, false, false, func(p *RunParams) *string { return &p.MaxTokens }}}
	omlxSpecs = []runParamSpec{
		{"--max-concurrent-requests", []string{"--max-concurrent-requests"}, false, false, func(p *RunParams) *string { return &p.OMLXMaxConc }},
		{"--memory-guard", []string{"--memory-guard"}, false, false, func(p *RunParams) *string { return &p.OMLXMemGuard }},
		{"--hot-cache-max-size", []string{"--hot-cache-max-size"}, false, false, func(p *RunParams) *string { return &p.OMLXHotCache }},
		{"--paged-ssd-cache-max-size", []string{"--paged-ssd-cache-max-size"}, false, false, func(p *RunParams) *string { return &p.OMLXSSDCache }},
		{"--no-cache", []string{"--no-cache"}, false, true, func(p *RunParams) *string { return &p.OMLXNoCache }},
	}
	drawerRunParamValues = map[string][]string{
		"-np": {"2", "4"}, "--gpu-memory-utilization": {"0.85", "0.90", "0.95"}, "--tensor-parallel-size": {"2", "4"},
		"--kv-cache-dtype": {"fp8"}, "--max-num-seqs": {"16", "64", "256"}, "--max-tokens": {"4096", "8192", "16384"},
		"-ctk": {"f16", "q8_0", "q4_0"}, "-fa": {"on"},
		"--max-concurrent-requests": {"1", "4", "8", "16"},
		"--memory-guard":            {"safe", "balanced", "aggressive"},
		"--hot-cache-max-size":      {"2GB", "4GB", "8GB", "16GB"},
		"--paged-ssd-cache-max-size": {"0", "10GB", "20GB", "50GB"},
		"--no-cache":                {"on"},
	}
)

func isLlamaFamily(family string) bool { return family == "" || family == "llama-cpp" }

func runParamSpecsForFamily(family string) []runParamSpec {
	switch {
	case isLlamaFamily(family):
		return []runParamSpec{flashAttnSpec, cacheKSpec, cacheVSpec, parallelSpec, gpuLayerSpec, threadSpec}
	case family == "vllm":
		return vllmSpecs
	case family == "mlx-lm":
		return mlxSpecs
	case family == "omlx":
		return omlxSpecs
	}
	return nil
}

func ParseRunParams(family string, req StandaloneStartRequest) RunParams {
	return parseRunParams(family, req, false, func(string, string) bool { return true })
}

func ParseDrawerRunParams(family string, req StandaloneStartRequest) RunParams {
	return parseRunParams(family, req, true, func(flag, value string) bool { return slices.Contains(drawerRunParamValues[flag], value) })
}

type runParamSpan struct {
	start, end  int
	val         string
	valid, bare bool
}

func canonicalParamFlag(flagName string) string {
	if strings.HasPrefix(flagName, "--") {
		return strings.ReplaceAll(flagName, "_", "-")
	}
	return flagName
}

func collectRunParamSpans(extra []string, specs []runParamSpec) map[string][]runParamSpan {
	return collectRunParamSpansMode(extra, specs, true)
}

func collectRunParamSpansMode(extra []string, specs []runParamSpec, normalizeLong bool) map[string][]runParamSpan {
	out := map[string][]runParamSpan{}
	for i := 0; i < len(extra); i++ {
		rawFlag, val, hasEq := strings.Cut(strings.TrimSpace(extra[i]), "=")
		flagName := rawFlag
		if normalizeLong {
			flagName = canonicalParamFlag(rawFlag)
		}
		for _, spec := range specs {
			if !slices.Contains(spec.names, flagName) {
				continue
			}
			switch {
			case spec.flagOnly:
				if hasEq {
					out[spec.key] = append(out[spec.key], runParamSpan{i, i, val, false, false})
				} else {
					out[spec.key] = append(out[spec.key], runParamSpan{i, i, "on", true, true})
				}
			case hasEq:
				out[spec.key] = append(out[spec.key], runParamSpan{i, i, val, true, false})
			case i+1 < len(extra) && isExtraValueToken(extra[i+1]):
				out[spec.key] = append(out[spec.key], runParamSpan{i, i + 1, extra[i+1], true, false})
				i++
			case spec.boolean:
				out[spec.key] = append(out[spec.key], runParamSpan{i, i, "on", true, true})
			default:
				out[spec.key] = append(out[spec.key], runParamSpan{i, i, "", false, false})
			}
			break
		}
	}
	return out
}

func effectiveRunParamValue(spans []runParamSpan) (string, bool) {
	if len(spans) == 0 {
		return "", false
	}
	for _, sp := range spans {
		if !sp.valid || sp.bare != spans[0].bare {
			return "", false
		}
	}
	last := spans[len(spans)-1].val
	return last, last != ""
}

func consumeParamSpans(consumed []bool, spans []runParamSpan) {
	for _, sp := range spans {
		for k := sp.start; k <= sp.end; k++ {
			consumed[k] = true
		}
	}
}

func applyParsedParamSpec(
	p *RunParams, spec runParamSpec, group []runParamSpan, perOccurrence bool,
	allow func(flag, value string) bool, consumed []bool,
) {
	if spec.field == nil {
		return
	}
	if perOccurrence {
		for _, sp := range group {
			if sp.valid && allow(spec.key, sp.val) {
				*spec.field(p) = sp.val
				consumeParamSpans(consumed, []runParamSpan{sp})
			}
		}
		return
	}
	if len(group) > 0 && group[0].bare && !spec.flagOnly {
		return
	}
	if v, ok := effectiveRunParamValue(group); ok && allow(spec.key, v) {
		*spec.field(p) = v
		consumeParamSpans(consumed, group)
	}
}

func applyLlamaParsedRunParams(
	p *RunParams, spans map[string][]runParamSpan, perOccurrence bool,
	allow func(flag, value string) bool, consumed []bool,
) {
	ks, vs := spans[cacheKSpec.key], spans[cacheVSpec.key]
	k, kok := effectiveRunParamValue(ks)
	v, vok := effectiveRunParamValue(vs)
	if perOccurrence {
		kok, vok = kok && len(ks) == 1, vok && len(vs) == 1
	}
	if kok && vok && k == v && allow(cacheKSpec.key, k) {
		p.KVCacheType = k
		consumeParamSpans(consumed, ks)
		consumeParamSpans(consumed, vs)
	}
	liftInt := func(spec runParamSpec, minValue int, dst **int) {
		val, ok := effectiveRunParamValue(spans[spec.key])
		if n, err := strconv.Atoi(val); ok && err == nil && n >= minValue && allow(spec.key, val) {
			*dst = &n
			consumeParamSpans(consumed, spans[spec.key])
		}
	}
	liftInt(gpuLayerSpec, -1, &p.GPULayers)
	liftInt(threadSpec, 1, &p.Threads)
}

func parseRunParams(family string, req StandaloneStartRequest, perOccurrence bool, allow func(flag, value string) bool) RunParams {
	p := RunParams{ContextSize: req.ContextSize, GPULayers: cloneValPtr(req.GPULayers), Threads: cloneValPtr(req.Threads)}
	extra := req.ExtraArgs
	consumed := make([]bool, len(extra))
	specs := runParamSpecsForFamily(family)
	spans := collectRunParamSpansMode(extra, specs, !perOccurrence)
	for _, spec := range specs {
		applyParsedParamSpec(&p, spec, spans[spec.key], perOccurrence, allow, consumed)
	}
	if isLlamaFamily(family) {
		applyLlamaParsedRunParams(&p, spans, perOccurrence, allow, consumed)
	}
	for i, tok := range extra {
		if !consumed[i] {
			p.ExtraArgs = append(p.ExtraArgs, tok)
		}
	}
	return p
}

func dropSpecFlags(args []string, specs []runParamSpec) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		tok := strings.TrimSpace(args[i])
		rawFlag, _, _ := strings.Cut(tok, "=")
		norm := canonicalParamFlag(rawFlag)
		matchedIdx := -1
		for idx, sp := range specs {
			if slices.Contains(sp.names, norm) {
				matchedIdx = idx
				break
			}
		}
		if matchedIdx < 0 {
			out = append(out, args[i])
			continue
		}
		if !specs[matchedIdx].flagOnly && tok == rawFlag && i+1 < len(args) && isExtraValueToken(strings.TrimSpace(args[i+1])) {
			i++
		}
	}
	return out
}

func StripTierManagedArgs(family, tier string, args []string) []string {
	var specs []runParamSpec
	switch {
	case isLlamaFamily(family):
		specs = []runParamSpec{flashAttnSpec, cacheKSpec, cacheVSpec, parallelSpec}
	case family == "vllm":
		for _, spec := range vllmSpecs {
			if spec.key != "--tensor-parallel-size" || tier == RunParamsTierBalanced {
				specs = append(specs, spec)
			}
		}
	case family == "mlx-lm":
		specs = mlxSpecs
	case family == "omlx":
		specs = omlxSpecs
	}
	return dropSpecFlags(args, specs)
}

type RunParamField string

const (
	RunParamGPULayers      RunParamField = "gpu_layers"
	RunParamThreads        RunParamField = "threads"
	RunParamFlashAttn      RunParamField = "flash_attn"
	RunParamKVCacheType    RunParamField = "kv_cache_type"
	RunParamParallelSlots  RunParamField = "parallel_slots"
	RunParamGPUMemoryUtil  RunParamField = "gpu_memory_utilization"
	RunParamTensorParallel RunParamField = "tensor_parallel_size"
	RunParamKVCacheDtype   RunParamField = "kv_cache_dtype"
	RunParamMaxNumSeqs     RunParamField = "max_num_seqs"
	RunParamMaxTokens      RunParamField = "max_tokens"
	RunParamOMLXMaxConc    RunParamField = "omlx_max_concurrent_requests"
	RunParamOMLXMemGuard   RunParamField = "omlx_memory_guard"
	RunParamOMLXHotCache   RunParamField = "omlx_hot_cache_max_size"
	RunParamOMLXSSDCache   RunParamField = "omlx_paged_ssd_cache_max_size"
	RunParamOMLXNoCache    RunParamField = "omlx_no_cache"
)

var llamaRunParamFieldSpecs = map[RunParamField][]runParamSpec{
	RunParamGPULayers:     {gpuLayerSpec},
	RunParamThreads:       {threadSpec},
	RunParamFlashAttn:     {flashAttnSpec},
	RunParamKVCacheType:   {cacheKSpec, cacheVSpec},
	RunParamParallelSlots: {parallelSpec},
}

func findSpecByKey(specs []runParamSpec, key string) []runParamSpec {
	for _, spec := range specs {
		if spec.key == key {
			return []runParamSpec{spec}
		}
	}
	return nil
}

func runParamFieldSpecs(family string, field RunParamField) []runParamSpec {
	switch {
	case isLlamaFamily(family):
		return llamaRunParamFieldSpecs[field]
	case family == "vllm":
		return findSpecByKey(vllmSpecs, "--"+strings.ReplaceAll(string(field), "_", "-"))
	case family == "mlx-lm" && field == RunParamMaxTokens:
		return mlxSpecs
	case family == "omlx":
		return findSpecByKey(omlxSpecs, "--"+strings.ReplaceAll(strings.TrimPrefix(string(field), "omlx_"), "_", "-"))
	}
	return nil
}

func (p RunParams) DropShadowedFlags(family string, changed ...RunParamField) RunParams {
	var specs []runParamSpec
	for _, field := range changed {
		specs = append(specs, runParamFieldSpecs(family, field)...)
	}
	p.ExtraArgs = dropSpecFlags(p.ExtraArgs, specs)
	return p
}

func (p RunParams) ComposeExtraArgs(family string) []string {
	var out []string
	set := func(spec runParamSpec) {
		if v := *spec.field(&p); v != "" {
			if spec.flagOnly {
				if v == "on" {
					out = append(out, spec.names[0])
				}
				return
			}
			out = append(out, spec.names[0], v)
		}
	}
	switch {
	case isLlamaFamily(family):
		set(flashAttnSpec)
		if p.KVCacheType != "" {
			out = append(out, "-ctk", p.KVCacheType, "-ctv", p.KVCacheType)
		}
		set(parallelSpec)
	case family == "vllm":
		for _, spec := range vllmSpecs {
			set(spec)
		}
	case family == "mlx-lm":
		set(mlxSpecs[0])
	case family == "omlx":
		for _, spec := range omlxSpecs {
			set(spec)
		}
	}
	return append(out, p.ExtraArgs...)
}

func (p RunParams) Apply(family string, base StandaloneStartRequest) StandaloneStartRequest {
	base.ContextSize, base.GPULayers, base.Threads, base.ExtraArgs = p.ContextSize, cloneValPtr(p.GPULayers), cloneValPtr(p.Threads), p.ComposeExtraArgs(family)
	return base
}

func applyMemoryTierParams(out *RunParams, family string) {
	switch {
	case isLlamaFamily(family):
		out.FlashAttn, out.KVCacheType = "on", "q8_0"
	case family == "vllm":
		out.GPUMemoryUtil, out.KVCacheDtype, out.MaxNumSeqs = "0.85", "fp8", "16"
	case family == "mlx-lm":
		out.MaxTokens = "4096"
	case family == "omlx":
		out.OMLXMemGuard, out.OMLXHotCache, out.OMLXMaxConc = "safe", "2GB", "1"
	}
}

func applyThroughputTierParams(out *RunParams, family string) {
	switch {
	case isLlamaFamily(family):
		out.FlashAttn, out.KVCacheType, out.ParallelSlots = "on", "q8_0", "4"
	case family == "vllm":
		out.GPUMemoryUtil, out.KVCacheDtype, out.MaxNumSeqs = "0.95", "fp8", "256"
	case family == "mlx-lm":
		out.MaxTokens = "8192"
	case family == "omlx":
		out.OMLXMemGuard, out.OMLXHotCache, out.OMLXMaxConc = "balanced", "8GB", "8"
	}
}

func (p RunParams) WithTier(family, tier string) RunParams {
	out := RunParams{ContextSize: p.ContextSize, GPULayers: p.GPULayers, Threads: p.Threads, ExtraArgs: StripTierManagedArgs(family, tier, p.ExtraArgs)}
	if family == "vllm" && (tier == RunParamsTierMemory || tier == RunParamsTierThroughput) {
		out.TensorParallel = p.TensorParallel
	}
	switch tier {
	case RunParamsTierMemory:
		applyMemoryTierParams(&out, family)
	case RunParamsTierThroughput:
		applyThroughputTierParams(&out, family)
	}
	return out
}

func RunParamsTierMinContext(tier string) int64 {
	switch tier {
	case RunParamsTierMemory:
		return 32768
	case RunParamsTierThroughput:
		return 16384
	}
	return 0
}

func InferRunParamsTier(family string, p RunParams) string {
	if len(p.ExtraArgs) > 0 || (family == "vllm" && p.TensorParallel != "") {
		return RunParamsTierCustom
	}
	tuning := func(r RunParams) [13]string {
		if isLlamaFamily(family) && r.KVCacheType == "f16" {
			r.KVCacheType = ""
		}
		return [13]string{
			r.FlashAttn, r.KVCacheType, r.ParallelSlots, r.GPUMemoryUtil, r.TensorParallel, r.KVCacheDtype, r.MaxNumSeqs, r.MaxTokens,
			r.OMLXMaxConc, r.OMLXMemGuard, r.OMLXHotCache, r.OMLXSSDCache, r.OMLXNoCache,
		}
	}
	got := tuning(p)
	for _, tier := range []string{RunParamsTierBalanced, RunParamsTierMemory, RunParamsTierThroughput} {
		if tuning(RunParams{}.WithTier(family, tier)) == got {
			return tier
		}
	}
	return RunParamsTierCustom
}
