package pages

import (
	"fmt"
	"path/filepath"
	"slices"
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

func intPtrEqualUI(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func presetMatchesServiceState(p core.ServicePreset, st core.EngineState, requestedPort int) bool {
	ctx := st.ContextSize
	if ctx <= 0 {
		ctx = 8192
	}
	pCtx := p.ContextSize
	if pCtx <= 0 {
		pCtx = 8192
	}
	return pCtx == ctx &&
		p.Port == requestedPort &&
		p.LANAccess == st.LANAccess &&
		intPtrEqualUI(p.GPULayers, st.GPULayers) &&
		intPtrEqualUI(p.Threads, st.Threads) &&
		slices.Equal(p.ExtraArgs, st.ExtraArgs)
}

func hasForbiddenExtraPrimaryFlags(rawExtra string) bool {
	return hasForbiddenExtraPrimaryFlagsForTarget(rawExtra, false)
}

func hasForbiddenExtraPrimaryFlagsForTarget(rawExtra string, remote bool) bool {
	tokens, ok := splitExtraArgs(rawExtra)
	if !ok || len(tokens) == 0 {
		return false
	}
	cleaned, ok := core.SanitizeExtraArgs(tokens)
	if !ok {
		return true
	}
	if remote {
		return core.HasForbiddenRemoteExtraArgs(cleaned)
	}
	return core.HasForbiddenStandaloneExtraArgs(cleaned)
}

func stripTierManagedExtraArgs(family, tier, rawExtra string) string {
	tokens, ok := splitExtraArgs(rawExtra)
	if !ok || len(tokens) == 0 {
		return rawExtra
	}
	cleaned, cleanOK := core.SanitizeExtraArgs(tokens)
	if !cleanOK {
		return rawExtra
	}
	kept := core.StripTierManagedArgs(family, tier, cleaned)
	if slices.Equal(kept, cleaned) {
		return rawExtra
	}
	return joinExtraArgs(kept)
}

const (
	previewAutoPortSentinel     = "\x00placeholder:auto-port\x00"
	previewModelSentinel        = "\x00placeholder:model\x00"
	previewStrataConfigSentinel = "\x00placeholder:strata-serve-config.json\x00"
)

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
	return previewAutoPortSentinel
}

func (s *viewState) resolvePreviewServedModelName(modelArg, family string) string {
	st := &s.serviceParams
	if st.mode == serviceParamsModeRunning {
		if svc, ok := s.findManagedServiceByID(st.serviceID); ok && svc.ModelName == st.model && strings.TrimSpace(svc.ServedModel) != "" {
			return strings.TrimSpace(svc.ServedModel)
		}
	}
	if modelArg == previewModelSentinel {
		return "model"
	}
	base := remotePathBase(modelArg)
	if family == "" || family == "llama-cpp" || strings.EqualFold(filepath.Ext(base), ".gguf") {
		if strings.EqualFold(filepath.Ext(base), ".gguf") {
			base = base[:len(base)-len(".gguf")]
		}
	}
	if base == "" || base == "." || base == "/" || base == string(filepath.Separator) {
		return "model"
	}
	return base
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
		modelArg = previewModelSentinel
	}
	servedName := s.resolvePreviewServedModelName(modelArg, family)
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
		tokens = []string{"python", "-m", "vllm.entrypoints.openai.api_server", "--model", modelArg, "--max-model-len", strconv.FormatInt(ctxVal, 10), "--gpu-memory-utilization", "0.40", "--served-model-name", servedName, "--host", host, "--port", portStr}
	case "mlx-lm":
		tokens = []string{"python", "-m", "mlx_lm.server", "--model", modelArg, "--host", host, "--port", portStr}
	case "polystrata":
		tokens = []string{"python", "serve/server.py", "--engine", "strata", "--config", previewStrataConfigSentinel, "--host", host, "--port", portStr}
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
		tokens = []string{exe, "-m", modelArg, "--n-gpu-layers", ngl, "-c", strconv.FormatInt(ctxVal, 10), "--metrics"}
		if !localInst {
			tokens = append(tokens, "--jinja")
		}
		tokens = append(tokens, "--alias", servedName)
		if req.Threads != nil {
			tokens = append(tokens, "--threads", strconv.Itoa(*req.Threads))
		}
		tokens = append(tokens, "--host", host, "--port", portStr)
	}
	userExtra, _ := splitExtraArgs(st.extraArgsText)
	effectiveExtra := composeStructuredExtraArgs(st, family, userExtra)
	if len(effectiveExtra) > 0 && len(tokens) > 0 {
		tokens = append([]string{tokens[0]}, core.MergeExtraFlags(family, tokens[1:], effectiveExtra)...)
	}
	return formatPreviewCommand(tokens, strings.HasPrefix(strings.ToLower(nodeTargetPlatform(s.activeNode())), "windows"))
}

func decodePreviewPlaceholder(arg string) (string, bool) {
	switch arg {
	case previewAutoPortSentinel:
		return "<auto-port>", true
	case previewModelSentinel:
		return "<model>", true
	case previewStrataConfigSentinel:
		return "<strata-serve-config.json>", true
	}
	return "", false
}

func isPOSIXShellSafeToken(arg string) bool {
	if arg == "" {
		return false
	}
	for i := 0; i < len(arg); i++ {
		ch := arg[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			continue
		}
		switch ch {
		case '_', '@', '%', '+', '=', ':', ',', '.', '/', '-':
			continue
		default:
			return false
		}
	}
	return true
}

func quoteWindowsArgvToken(arg string) string {
	var b strings.Builder
	b.WriteByte('"')
	runes := []rune(arg)
	for i := 0; i < len(runes); {
		if runes[i] == '\\' {
			n := 0
			for i+n < len(runes) && runes[i+n] == '\\' {
				n++
			}
			if i+n == len(runes) || runes[i+n] == '"' {
				for range 2 * n {
					b.WriteByte('\\')
				}
			} else {
				for range n {
					b.WriteByte('\\')
				}
			}
			i += n
			continue
		}
		if runes[i] == '"' {
			b.WriteString(`\"`)
		} else {
			b.WriteRune(runes[i])
		}
		i++
	}
	b.WriteByte('"')
	return b.String()
}

func escapeCmdMeta(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '"', '&', '|', '<', '>', '(', ')', '^', '%', '!':
			b.WriteByte('^')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func quoteWindowsShellArg(arg string) string {
	if arg != "" && !strings.ContainsAny(arg, " \t\n\r\"'&|<>()^%!;,") && !strings.HasSuffix(arg, `\`) {
		return arg
	}
	if arg == "" {
		return `""`
	}
	argv := quoteWindowsArgvToken(arg)
	// Quotes inside cmd.exe toggle quoting state even after '\', and '%' expands inside double quotes.
	// Caret-escaping every cmd.exe metacharacter (including the outer quotes) keeps cmd.exe unquoted
	// while forwarding the exact CommandLineToArgvW-encoded token to CreateProcess.
	if strings.ContainsAny(arg, `"%`) {
		return escapeCmdMeta(argv)
	}
	return argv
}

func formatCommand(args []string, isWindows, allowPlaceholders bool) string {
	if len(args) == 0 {
		return ""
	}
	parts := make([]string, 0, len(args))
	for _, arg := range args {
		if allowPlaceholders {
			if label, ok := decodePreviewPlaceholder(arg); ok {
				parts = append(parts, label)
				continue
			}
		}
		if isWindows {
			parts = append(parts, quoteWindowsShellArg(arg))
		} else if !isPOSIXShellSafeToken(arg) {
			parts = append(parts, "'"+strings.ReplaceAll(arg, "'", `'\''`)+"'")
		} else {
			parts = append(parts, arg)
		}
	}
	return strings.Join(parts, " ")
}

func formatPreviewCommand(args []string, isWindows bool) string {
	return formatCommand(args, isWindows, true)
}

func formatShellCommand(args []string, isWindows bool) string {
	return formatCommand(args, isWindows, false)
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
	runes := []rune(raw)
	var out []string
	var cur strings.Builder
	var quote rune
	inToken := false
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if quote == '\'' {
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if quote == '"' {
			if r == '\\' {
				n := 0
				for i+n < len(runes) && runes[i+n] == '\\' {
					n++
				}
				if i+n < len(runes) && runes[i+n] == '"' {
					for range n / 2 {
						cur.WriteRune('\\')
					}
					if n%2 == 1 {
						cur.WriteRune('"')
					} else {
						quote = 0
					}
					i += n
				} else {
					for range n {
						cur.WriteRune('\\')
					}
					i += n - 1
				}
				continue
			}
			if r == '"' {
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
	if quote != 0 {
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
		if arg == "" || strings.ContainsAny(arg, " \t\n\r\"'") || strings.HasSuffix(arg, `\`) {
			var b strings.Builder
			b.WriteByte('"')
			runes := []rune(arg)
			for i := 0; i < len(runes); {
				if runes[i] == '\\' {
					n := 0
					for i+n < len(runes) && runes[i+n] == '\\' {
						n++
					}
					if i+n == len(runes) || runes[i+n] == '"' {
						for range 2 * n {
							b.WriteByte('\\')
						}
					} else {
						for range n {
							b.WriteByte('\\')
						}
					}
					i += n
					continue
				}
				if runes[i] == '"' {
					b.WriteString(`\"`)
				} else {
					b.WriteRune(runes[i])
				}
				i++
			}
			b.WriteByte('"')
			parts = append(parts, b.String())
		} else {
			parts = append(parts, arg)
		}
	}
	return strings.Join(parts, " ")
}
