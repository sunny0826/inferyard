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

type runParamFlag struct {
	names []string
	field func(*RunParams) *string
}

var (
	gpuLayerFlagNames = []string{"--n-gpu-layers", "-ngl", "--gpu-layers"}
	threadFlagNames   = []string{"--threads", "-t"}
	cacheKFlagNames   = []string{"-ctk", "--cache-type-k"}
	cacheVFlagNames   = []string{"-ctv", "--cache-type-v"}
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

func runParamFlagsForFamily(family string) []runParamFlag {
	switch family {
	case "vllm":
		return []runParamFlag{
			{[]string{"--gpu-memory-utilization"}, func(p *RunParams) *string { return &p.GPUMemoryUtil }},
			{[]string{"--tensor-parallel-size", "-tp"}, func(p *RunParams) *string { return &p.TensorParallel }},
			{[]string{"--kv-cache-dtype"}, func(p *RunParams) *string { return &p.KVCacheDtype }},
			{[]string{"--max-num-seqs"}, func(p *RunParams) *string { return &p.MaxNumSeqs }},
		}
	case "mlx-lm":
		return []runParamFlag{{[]string{"--max-tokens"}, func(p *RunParams) *string { return &p.MaxTokens }}}
	case "", "llama-cpp":
		return []runParamFlag{
			{[]string{"-fa", "--flash-attn"}, func(p *RunParams) *string { return &p.FlashAttn }},
			{[]string{"-np", "--parallel"}, func(p *RunParams) *string { return &p.ParallelSlots }},
		}
	}
	return nil
}

func isLlamaFamily(family string) bool { return family == "" || family == "llama-cpp" }

// ParseRunParams lifts every managed flag of the family regardless of value.
func ParseRunParams(family string, req StandaloneStartRequest) RunParams {
	return parseRunParams(family, req, func(string, string) bool { return true })
}

// ParseDrawerRunParams lifts only values the service drawer controls can show.
func ParseDrawerRunParams(family string, req StandaloneStartRequest) RunParams {
	return parseRunParams(family, req, func(flag, value string) bool {
		return slices.Contains(drawerRunParamValues[flag], value)
	})
}

func parseRunParams(family string, req StandaloneStartRequest, allow func(flag, value string) bool) RunParams {
	p := RunParams{ContextSize: req.ContextSize, GPULayers: cloneIntPtr(req.GPULayers), Threads: cloneIntPtr(req.Threads)}
	extra := req.ExtraArgs
	consumed := make([]bool, len(extra))
	valueAt := func(i int, names []string) (string, int, bool) {
		tok := extra[i]
		for _, n := range names {
			if tok == n && i+1 < len(extra) && isExtraValueToken(extra[i+1]) {
				return extra[i+1], i + 1, true
			}
			if v, ok := strings.CutPrefix(tok, n+"="); ok {
				return v, i, true
			}
		}
		return "", i, false
	}
	mark := func(from, to int) {
		for k := from; k <= to; k++ {
			consumed[k] = true
		}
	}
	liftInt := func(i int, names []string, minValue int, dst **int) (int, bool) {
		v, next, ok := valueAt(i, names)
		if !ok {
			return i, false
		}
		if n, err := strconv.Atoi(v); err == nil && n >= minValue && allow(names[0], v) {
			*dst = &n
			mark(i, next)
		}
		return next, true
	}
	type span struct {
		start, end int
		val        string
	}
	var ctk, ctv []span
	flags := runParamFlagsForFamily(family)
	for i := 0; i < len(extra); i++ {
		tok := extra[i]
		if isLlamaFamily(family) {
			if (tok == "-fa" || tok == "--flash-attn") && (i+1 >= len(extra) || !isExtraValueToken(extra[i+1])) {
				if allow("-fa", "on") {
					p.FlashAttn = "on"
					mark(i, i)
				}
				continue
			}
			if v, next, ok := valueAt(i, cacheKFlagNames); ok {
				ctk = append(ctk, span{i, next, v})
				i = next
				continue
			}
			if v, next, ok := valueAt(i, cacheVFlagNames); ok {
				ctv = append(ctv, span{i, next, v})
				i = next
				continue
			}
			if next, ok := liftInt(i, gpuLayerFlagNames, -1, &p.GPULayers); ok {
				i = next
				continue
			}
			if next, ok := liftInt(i, threadFlagNames, 1, &p.Threads); ok {
				i = next
				continue
			}
		}
		for _, f := range flags {
			if v, next, ok := valueAt(i, f.names); ok {
				if v != "" && allow(f.names[0], v) {
					*f.field(&p) = v
					mark(i, next)
				}
				i = next
				break
			}
		}
	}
	if len(ctk) == 1 && len(ctv) == 1 && ctk[0].val != "" && ctk[0].val == ctv[0].val && allow("-ctk", ctk[0].val) {
		p.KVCacheType = ctk[0].val
		mark(ctk[0].start, ctk[0].end)
		mark(ctv[0].start, ctv[0].end)
	}
	for i, tok := range extra {
		if !consumed[i] {
			p.ExtraArgs = append(p.ExtraArgs, tok)
		}
	}
	return p
}

func stripFlags(tokens, names []string) []string {
	var out []string
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		flagName, _, _ := strings.Cut(tok, "=")
		if !slices.Contains(names, flagName) {
			out = append(out, tok)
			continue
		}
		if tok == flagName && i+1 < len(tokens) && isExtraValueToken(tokens[i+1]) {
			i++
		}
	}
	return out
}

// ComposeExtraArgs renders set fields first, dropping same-name leftovers so the field wins.
func (p RunParams) ComposeExtraArgs(family string) []string {
	var out, managed []string
	set := func(f runParamFlag) {
		if v := *f.field(&p); v != "" {
			out = append(out, f.names[0], v)
			managed = append(managed, f.names...)
		}
	}
	flags := runParamFlagsForFamily(family)
	if isLlamaFamily(family) {
		if p.GPULayers != nil {
			managed = append(managed, gpuLayerFlagNames...)
		}
		if p.Threads != nil {
			managed = append(managed, threadFlagNames...)
		}
		set(flags[0])
		if p.KVCacheType != "" {
			out = append(out, "-ctk", p.KVCacheType, "-ctv", p.KVCacheType)
			managed = append(append(managed, cacheKFlagNames...), cacheVFlagNames...)
		}
		flags = flags[1:]
	}
	for _, f := range flags {
		set(f)
	}
	return append(out, stripFlags(p.ExtraArgs, managed)...)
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
	out := RunParams{ContextSize: p.ContextSize, GPULayers: p.GPULayers, Threads: p.Threads, ExtraArgs: p.ExtraArgs}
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
