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

// RunParams is the structured form of a service launch; ExtraArgs keeps every unmanaged token.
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
	ExtraArgs      []string `json:"extra_args,omitempty"`
}

type runParamSpec struct {
	key     string
	names   []string
	boolean bool
	field   func(*RunParams) *string
}

var (
	gpuLayerFlagNames = []string{"--n-gpu-layers", "-ngl", "--gpu-layers"}
	threadFlagNames   = []string{"--threads", "-t"}
	flashAttnSpec     = runParamSpec{"-fa", []string{"-fa", "--flash-attn"}, true, func(p *RunParams) *string { return &p.FlashAttn }}
	parallelSpec      = runParamSpec{"-np", []string{"-np", "--parallel"}, false, func(p *RunParams) *string { return &p.ParallelSlots }}
	cacheKSpec        = runParamSpec{"-ctk", []string{"-ctk", "--cache-type-k"}, false, nil}
	cacheVSpec        = runParamSpec{"-ctv", []string{"-ctv", "--cache-type-v"}, false, nil}
	gpuLayerSpec      = runParamSpec{"-ngl", gpuLayerFlagNames, false, nil}
	threadSpec        = runParamSpec{"-t", threadFlagNames, false, nil}
	vllmSpecs         = []runParamSpec{
		{"--gpu-memory-utilization", []string{"--gpu-memory-utilization", "--device-memory-utilization"}, false, func(p *RunParams) *string { return &p.GPUMemoryUtil }},
		{"--tensor-parallel-size", []string{"--tensor-parallel-size", "-tp"}, false, func(p *RunParams) *string { return &p.TensorParallel }},
		{"--kv-cache-dtype", []string{"--kv-cache-dtype"}, false, func(p *RunParams) *string { return &p.KVCacheDtype }},
		{"--max-num-seqs", []string{"--max-num-seqs"}, false, func(p *RunParams) *string { return &p.MaxNumSeqs }},
	}
	mlxSpecs = []runParamSpec{{"--max-tokens", []string{"--max-tokens"}, false, func(p *RunParams) *string { return &p.MaxTokens }}}
)

var drawerRunParamValues = map[string][]string{
	"-np":                      {"2", "4"},
	"--gpu-memory-utilization": {"0.85", "0.90", "0.95"},
	"--tensor-parallel-size":   {"2", "4"},
	"--kv-cache-dtype":         {"fp8"},
	"--max-num-seqs":           {"16", "64", "256"},
	"--max-tokens":             {"4096", "8192", "16384"},
	"-ctk":                     {"f16", "q8_0", "q4_0"},
	"-fa":                      {"on"},
}

func isLlamaFamily(family string) bool { return family == "" || family == "llama-cpp" }

func runParamSpecsForFamily(family string) []runParamSpec {
	switch {
	case isLlamaFamily(family):
		return []runParamSpec{flashAttnSpec, cacheKSpec, cacheVSpec, parallelSpec, gpuLayerSpec, threadSpec}
	case family == "vllm":
		return vllmSpecs
	case family == "mlx-lm":
		return mlxSpecs
	}
	return nil
}

// ParseRunParams lifts every managed flag of the family regardless of value.
func ParseRunParams(family string, req StandaloneStartRequest) RunParams {
	return parseRunParams(family, req, false, func(string, string) bool { return true })
}

// ParseDrawerRunParams keeps the drawer's per-occurrence lifting of values its controls can show.
func ParseDrawerRunParams(family string, req StandaloneStartRequest) RunParams {
	return parseRunParams(family, req, true, func(flag, value string) bool {
		return slices.Contains(drawerRunParamValues[flag], value)
	})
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
		tok := strings.TrimSpace(extra[i])
		rawFlag, val, hasEq := strings.Cut(tok, "=")
		flagName := rawFlag
		if normalizeLong {
			flagName = canonicalParamFlag(rawFlag)
		}
		for _, spec := range specs {
			if !slices.Contains(spec.names, flagName) {
				continue
			}
			switch {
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

// effectiveRunParamValue returns the group's last value; bare flags mixed with valued ones stay put.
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

func parseRunParams(family string, req StandaloneStartRequest, perOccurrence bool, allow func(flag, value string) bool) RunParams {
	p := RunParams{ContextSize: req.ContextSize, GPULayers: cloneIntPtr(req.GPULayers), Threads: cloneIntPtr(req.Threads)}
	extra := req.ExtraArgs
	consumed := make([]bool, len(extra))
	consume := func(spans []runParamSpan) {
		for _, sp := range spans {
			for k := sp.start; k <= sp.end; k++ {
				consumed[k] = true
			}
		}
	}
	specs := runParamSpecsForFamily(family)
	spans := collectRunParamSpansMode(extra, specs, !perOccurrence)
	liftInt := func(spec runParamSpec, minValue int, dst **int) {
		v, ok := effectiveRunParamValue(spans[spec.key])
		if n, err := strconv.Atoi(v); ok && err == nil && n >= minValue && allow(spec.key, v) {
			*dst = &n
			consume(spans[spec.key])
		}
	}
	for _, spec := range specs {
		if spec.field == nil {
			continue
		}
		group := spans[spec.key]
		if perOccurrence {
			for _, sp := range group {
				if sp.valid && allow(spec.key, sp.val) {
					*spec.field(&p) = sp.val
					consume([]runParamSpan{sp})
				}
			}
			continue
		}
		if len(group) > 0 && group[0].bare {
			continue
		}
		if v, ok := effectiveRunParamValue(group); ok && allow(spec.key, v) {
			*spec.field(&p) = v
			consume(group)
		}
	}
	if isLlamaFamily(family) {
		ks, vs := spans[cacheKSpec.key], spans[cacheVSpec.key]
		k, kok := effectiveRunParamValue(ks)
		v, vok := effectiveRunParamValue(vs)
		if perOccurrence {
			kok, vok = kok && len(ks) == 1, vok && len(vs) == 1
		}
		if kok && vok && k == v && allow(cacheKSpec.key, k) {
			p.KVCacheType = k
			consume(ks)
			consume(vs)
		}
		liftInt(gpuLayerSpec, -1, &p.GPULayers)
		liftInt(threadSpec, 1, &p.Threads)
	}
	for i, tok := range extra {
		if !consumed[i] {
			p.ExtraArgs = append(p.ExtraArgs, tok)
		}
	}
	return p
}

func dropFlags(args, names []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		tok := strings.TrimSpace(args[i])
		rawFlag, _, _ := strings.Cut(tok, "=")
		flagName := canonicalParamFlag(rawFlag)
		if !slices.Contains(names, flagName) {
			out = append(out, args[i])
			continue
		}
		if tok == rawFlag && i+1 < len(args) && isExtraValueToken(strings.TrimSpace(args[i+1])) {
			i++
		}
	}
	return out
}

// StripTierManagedArgs drops the flags a tier owns; balanced also owns vLLM tensor parallelism.
func StripTierManagedArgs(family, tier string, args []string) []string {
	var names []string
	switch {
	case isLlamaFamily(family):
		for _, spec := range []runParamSpec{flashAttnSpec, cacheKSpec, cacheVSpec, parallelSpec} {
			names = append(names, spec.names...)
		}
	case family == "vllm":
		for _, spec := range vllmSpecs {
			if spec.key != "--tensor-parallel-size" || tier == RunParamsTierBalanced {
				names = append(names, spec.names...)
			}
		}
	case family == "mlx-lm":
		names = mlxSpecs[0].names
	}
	return dropFlags(args, names)
}

// RunParamField names one tunable launch field.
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
)

func runParamFieldSpecs(family string, field RunParamField) []runParamSpec {
	switch {
	case isLlamaFamily(family):
		switch field {
		case RunParamGPULayers:
			return []runParamSpec{gpuLayerSpec}
		case RunParamThreads:
			return []runParamSpec{threadSpec}
		case RunParamFlashAttn:
			return []runParamSpec{flashAttnSpec}
		case RunParamKVCacheType:
			return []runParamSpec{cacheKSpec, cacheVSpec}
		case RunParamParallelSlots:
			return []runParamSpec{parallelSpec}
		}
	case family == "vllm":
		for _, spec := range vllmSpecs {
			if spec.key == "--"+strings.ReplaceAll(string(field), "_", "-") {
				return []runParamSpec{spec}
			}
		}
	case family == "mlx-lm" && field == RunParamMaxTokens:
		return mlxSpecs
	}
	return nil
}

// DropShadowedFlags removes ExtraArgs that would override the fields the caller just changed.
func (p RunParams) DropShadowedFlags(family string, changed ...RunParamField) RunParams {
	var names []string
	for _, field := range changed {
		for _, spec := range runParamFieldSpecs(family, field) {
			names = append(names, spec.names...)
		}
	}
	p.ExtraArgs = dropFlags(p.ExtraArgs, names)
	return p
}

// ComposeExtraArgs renders set fields first; unmanaged tokens follow and keep engine last-wins priority.
func (p RunParams) ComposeExtraArgs(family string) []string {
	var out []string
	set := func(spec runParamSpec) {
		if v := *spec.field(&p); v != "" {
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
	}
	return append(out, p.ExtraArgs...)
}

// Apply writes the params onto base, keeping its identity, port and LAN fields.
func (p RunParams) Apply(family string, base StandaloneStartRequest) StandaloneStartRequest {
	base.ContextSize = p.ContextSize
	base.GPULayers = cloneIntPtr(p.GPULayers)
	base.Threads = cloneIntPtr(p.Threads)
	base.ExtraArgs = p.ComposeExtraArgs(family)
	return base
}

// WithTier resets tuning fields to the tier; context, unmanaged args and non-balanced vLLM TP stay.
func (p RunParams) WithTier(family, tier string) RunParams {
	out := RunParams{ContextSize: p.ContextSize, GPULayers: p.GPULayers, Threads: p.Threads, ExtraArgs: StripTierManagedArgs(family, tier, p.ExtraArgs)}
	if family == "vllm" && (tier == RunParamsTierMemory || tier == RunParamsTierThroughput) {
		out.TensorParallel = p.TensorParallel
	}
	switch tier {
	case RunParamsTierMemory:
		switch {
		case isLlamaFamily(family):
			out.FlashAttn, out.KVCacheType = "on", "q8_0"
		case family == "vllm":
			out.GPUMemoryUtil, out.KVCacheDtype, out.MaxNumSeqs = "0.85", "fp8", "16"
		case family == "mlx-lm":
			out.MaxTokens = "4096"
		}
	case RunParamsTierThroughput:
		switch {
		case isLlamaFamily(family):
			out.FlashAttn, out.KVCacheType, out.ParallelSlots = "on", "q8_0", "4"
		case family == "vllm":
			out.GPUMemoryUtil, out.KVCacheDtype, out.MaxNumSeqs = "0.95", "fp8", "256"
		case family == "mlx-lm":
			out.MaxTokens = "8192"
		}
	}
	return out
}

// RunParamsTierMinContext is the context floor a tier applies before clamping to the model limit.
func RunParamsTierMinContext(tier string) int64 {
	switch tier {
	case RunParamsTierMemory:
		return 32768
	case RunParamsTierThroughput:
		return 16384
	}
	return 0
}

// InferRunParamsTier reports which tier matches the tuning fields exactly, else custom.
func InferRunParamsTier(family string, p RunParams) string {
	if len(p.ExtraArgs) > 0 {
		return RunParamsTierCustom
	}
	if family == "vllm" && p.TensorParallel != "" {
		return RunParamsTierCustom
	}
	tuning := func(r RunParams) [8]string {
		if isLlamaFamily(family) && r.KVCacheType == "f16" {
			r.KVCacheType = ""
		}
		return [8]string{r.FlashAttn, r.KVCacheType, r.ParallelSlots, r.GPUMemoryUtil, r.TensorParallel, r.KVCacheDtype, r.MaxNumSeqs, r.MaxTokens}
	}
	got := tuning(p)
	for _, tier := range []string{RunParamsTierBalanced, RunParamsTierMemory, RunParamsTierThroughput} {
		if tuning(RunParams{}.WithTier(family, tier)) == got {
			return tier
		}
	}
	return RunParamsTierCustom
}
