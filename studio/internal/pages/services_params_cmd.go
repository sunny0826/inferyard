package pages

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func estimateModelWeightsAndKVGB(sizeBytes, contextSize int64, kvFactor float64) (weightsGB, kvGB, totalGB float64, ok bool) {
	return core.EstimateModelWeightsAndKVGB(sizeBytes, contextSize, kvFactor)
}

func formatModelCompactMeta(m core.ModelAsset) string {
	var parts []string
	if memBytes := m.EffectiveMemoryBytes(); memBytes != nil && *memBytes > 0 {
		parts = append(parts, fmt.Sprintf("%.1f GiB", float64(*memBytes)/uiBytesPerGiB))
	}
	if m.ContextLength != nil && *m.ContextLength > 0 {
		parts = append(parts, l10n.TRf("models.serve.drawer.context_limit", "limit", formatContextTokens(*m.ContextLength)))
	}
	return strings.Join(parts, " · ")
}

func hasForbiddenExtraNetworkFlags(rawExtra string) bool {
	tokens, ok := splitExtraArgs(rawExtra)
	if !ok || len(tokens) == 0 {
		return false
	}
	for _, tok := range tokens {
		flagName, _, _ := strings.Cut(tok, "=")
		switch strings.ToLower(flagName) {
		case "--port", "-p", "--host", "-h":
			if flagName == "-h" {
				continue
			}
			return true
		}
		if flagName == "-H" || strings.HasPrefix(tok, "-H=") {
			return true
		}
	}
	return false
}

func (s *viewState) resolvePreviewPortToken(req core.StandaloneStartRequest) string {
	if req.Port > 0 {
		return strconv.Itoa(req.Port)
	}
	st := &s.serviceParams
	if rawP := strings.TrimSpace(st.portText); rawP != "" && rawP != "0" {
		return rawP
	}
	if st.mode == serviceParamsModeRunning {
		if svc, ok := s.findManagedServiceByID(st.serviceID); ok && svc.Port > 0 {
			return strconv.Itoa(svc.Port)
		}
	}
	return "<auto-port>"
}

func (s *viewState) buildServiceParamsCommandPreview(model core.ModelAsset, hasModel bool, req core.StandaloneStartRequest) string {
	st := &s.serviceParams
	family := s.serviceParamsEngineFamily(st.engine)
	engAsset, hasEng := s.findEngineAsset(st.engine)
	modelArg := st.model
	if hasModel && strings.TrimSpace(model.Path) != "" {
		modelArg = model.Path
	}
	if modelArg == "" {
		modelArg = "<model>"
	}
	servedName := strings.TrimSuffix(filepath.Base(modelArg), filepath.Ext(modelArg))
	if servedName == "" {
		servedName = "model"
	}
	host := "127.0.0.1"
	if st.lanAccess {
		host = "0.0.0.0"
	}
	portStr := s.resolvePreviewPortToken(req)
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
		tokens = append(tokens, "--served-model-name", servedName, "--host", host, "--port", portStr)
	case "mlx-lm":
		tokens = []string{"python", "-m", "mlx_lm.server", "--model", modelArg, "--host", host, "--port", portStr}
		if st.mlxMaxTokens != "" {
			tokens = append(tokens, "--max-tokens", st.mlxMaxTokens)
		}
	case "polystrata":
		tokens = []string{"python", "serve/server.py", "--engine", "strata", "--config", "<strata-serve-config.json>", "--host", host, "--port", portStr}
	default:
		exe := "llama-server"
		localInst := false
		if hasEng {
			localInst = engAsset.Kind == "local_installation"
			if !localInst && strings.TrimSpace(engAsset.Path) != "" {
				exe = engAsset.Path
			}
		}
		ngl := "99"
		if req.GPULayers != nil {
			ngl = strconv.Itoa(*req.GPULayers)
		}
		tokens = []string{exe, "-m", modelArg, "-ngl", ngl, "-c", strconv.FormatInt(ctxVal, 10), "--metrics"}
		if !localInst {
			tokens = append(tokens, "--jinja")
		}
		tokens = append(tokens, "--alias", servedName)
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

func splitExtraArgs(raw string) ([]string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, true
	}
	var out []string
	var cur strings.Builder
	var quote rune
	inToken := false
	escaped := false
	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			inToken = true
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			inToken = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		switch r {
		case '\'', '"':
			quote = r
			inToken = true
		case ' ', '\t', '\n', '\r':
			if inToken {
				out = append(out, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if quote != 0 || escaped {
		return nil, false
	}
	if inToken {
		out = append(out, cur.String())
	}
	return out, true
}

func joinExtraArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	parts := make([]string, 0, len(args))
	for _, arg := range args {
		if strings.ContainsAny(arg, " \t\"'") {
			parts = append(parts, strconv.Quote(arg))
		} else {
			parts = append(parts, arg)
		}
	}
	return strings.Join(parts, " ")
}
