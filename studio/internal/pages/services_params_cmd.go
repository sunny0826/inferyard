package pages

import (
	"strconv"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) buildServiceParamsCommandPreview(model core.ModelAsset, hasModel bool, req core.StandaloneStartRequest) string {
	st := &s.serviceParams
	family := s.serviceParamsEngineFamily(st.engine)
	modelArg := st.model
	if hasModel && strings.TrimSpace(model.Path) != "" {
		modelArg = model.Path
	}
	if modelArg == "" {
		modelArg = "<model>"
	}
	host := "127.0.0.1"
	if st.lanAccess {
		host = "0.0.0.0"
	}
	portStr := "48857"
	if req.Port > 0 {
		portStr = strconv.Itoa(req.Port)
	} else if rawP := strings.TrimSpace(st.portText); rawP != "" && rawP != "0" {
		portStr = rawP
	}
	ctxVal := req.ContextSize
	if ctxVal <= 0 {
		ctxVal = 8192
	}

	var tokens []string
	switch family {
	case "vllm":
		memUtil := st.vllmMemUtil
		if memUtil == "" {
			memUtil = "0.20"
		}
		tokens = []string{"python", "-m", "vllm.entrypoints.openai.api_server", "--model", modelArg, "--max-model-len", strconv.FormatInt(ctxVal, 10), "--gpu-memory-utilization", memUtil}
		if st.vllmTP != "" && st.vllmTP != "1" {
			tokens = append(tokens, "--tensor-parallel-size", st.vllmTP)
		}
		if st.vllmKVDtype == "fp8" {
			tokens = append(tokens, "--kv-cache-dtype", "fp8")
		}
		if st.vllmMaxSeqs != "" {
			tokens = append(tokens, "--max-num-seqs", st.vllmMaxSeqs)
		}
		tokens = append(tokens, "--host", host, "--port", portStr)
	case "mlx-lm":
		tokens = []string{"python", "-m", "mlx_lm.server", "--model", modelArg, "--host", host, "--port", portStr}
		if st.mlxMaxTokens != "" {
			tokens = append(tokens, "--max-tokens", st.mlxMaxTokens)
		}
	case "polystrata":
		tokens = []string{"python", "server.py", "--engine", "strata", "--model", modelArg, "--context-size", strconv.FormatInt(ctxVal, 10), "--host", host, "--port", portStr}
	default:
		ngl := "99"
		if req.GPULayers != nil {
			ngl = strconv.Itoa(*req.GPULayers)
		}
		tokens = []string{"llama-server", "-m", modelArg, "-ngl", ngl, "-c", strconv.FormatInt(ctxVal, 10)}
		if req.Threads != nil {
			tokens = append(tokens, "--threads", strconv.Itoa(*req.Threads))
		}
		if st.flashAttn {
			tokens = append(tokens, "-fa", "on")
		}
		if st.kvCacheType != "" {
			tokens = append(tokens, "-ctk", st.kvCacheType, "-ctv", st.kvCacheType)
		}
		if st.parallelSlots != "" && st.parallelSlots != "1" {
			tokens = append(tokens, "-np", st.parallelSlots)
		}
		tokens = append(tokens, "--host", host, "--port", portStr)
	}
	if userExtra, ok := splitExtraArgs(st.extraArgsText); ok && len(userExtra) > 0 {
		tokens = append(tokens, userExtra...)
	}
	return joinExtraArgs(tokens)
}

func (s *viewState) detectServiceExtraArgsConflicts(rawExtra string) []string {
	tokens, ok := splitExtraArgs(rawExtra)
	if !ok || len(tokens) == 0 {
		return nil
	}
	type rule struct {
		flags    []string
		labelKey string
	}
	rules := []rule{
		{flags: []string{"-c", "--ctx-size", "--max-model-len"}, labelKey: "services.params.context_label"},
		{flags: []string{"--port"}, labelKey: "services.params.port_label"},
		{flags: []string{"--host"}, labelKey: "services.params.lan_short"},
		{flags: []string{"-ngl", "--gpu-layers", "--n-gpu-layers"}, labelKey: "services.params.gpu_layers_label"},
		{flags: []string{"-t", "--threads"}, labelKey: "services.params.threads_label"},
		{flags: []string{"-fa", "--flash-attn"}, labelKey: "services.params.flash_attn_label"},
		{flags: []string{"-ctk", "-ctv", "--cache-type-k", "--cache-type-v", "--kv-cache-dtype"}, labelKey: "services.params.kv_cache_label"},
		{flags: []string{"-np", "--parallel", "--max-num-seqs"}, labelKey: "services.params.parallel_label"},
		{flags: []string{"--gpu-memory-utilization"}, labelKey: "services.params.vllm_mem_label"},
		{flags: []string{"-tp", "--tensor-parallel-size"}, labelKey: "services.params.vllm_tp_label"},
		{flags: []string{"--max-tokens"}, labelKey: "services.params.mlx_max_tokens_label"},
	}
	seen := map[string]bool{}
	var hits []string
	for _, tok := range tokens {
		flagName, _, _ := strings.Cut(tok, "=")
		for _, r := range rules {
			for _, f := range r.flags {
				if flagName == f && !seen[r.labelKey] {
					seen[r.labelKey] = true
					hits = append(hits, l10n.TR(r.labelKey))
				}
			}
		}
	}
	return hits
}
