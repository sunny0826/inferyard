package adapters

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"inferyard/internal/evidence"
)

// CheckGPUOffload validates GPU offload flags for CUDA/Metal or CPU pinning (-ngl 0).
func CheckGPUOffload(backend string, gpuLayers *string) error {
	if backend == "cuda" || backend == "metal" {
		if gpuLayers == nil {
			return &evidence.PreflightError{Code: backend + "_offload_not_requested"}
		}
		if *gpuLayers == "auto" || *gpuLayers == "all" {
			return nil
		}
		n, err := strconv.Atoi(*gpuLayers)
		if err != nil || n <= 0 {
			return &evidence.PreflightError{Code: backend + "_offload_not_requested"}
		}
		return nil
	}
	if gpuLayers == nil || *gpuLayers != "0" {
		return &evidence.PreflightError{Code: "required_startup_option_unverified"}
	}
	return nil
}

func cliOption(args []string, names ...string) *string {
	var val *string
	for i := 0; i < len(args); {
		arg := args[i]
		matched := false
		for _, name := range names {
			if arg == name {
				if i+1 < len(args) {
					v := args[i+1]
					val = &v
				} else {
					val = nil
				}
				i += 2
				matched = true
				break
			}
			if strings.HasPrefix(arg, name+"=") {
				v := arg[len(name)+1:]
				val = &v
				matched = true
				i++
				break
			}
		}
		if !matched {
			i++
		}
	}
	return val
}

func prismTemplateSource(source string) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\r", "\n")
	if strings.HasSuffix(source, "\n") && len(norm) > 0 {
		return norm[:len(norm)-1]
	}
	return norm
}

// MatchesTemplate verifies chat_template against model.template_sha256 and optional Prism binding.
func MatchesTemplate(model, props, binding map[string]any) bool {
	serviceTpl, ok := props["chat_template"].(string)
	if !ok {
		return false
	}
	expectedSHA := stringVal(model["template_sha256"])
	if binding == nil {
		return evidence.SHA256Bytes([]byte(serviceTpl)) == expectedSHA
	}
	buildInfo, bOK := props["build_info"].(string)
	src, sOK := binding["source"].(string)
	if !hasExactKeys(binding, []string{"profile", "source"}) ||
		binding["profile"] != PrismTemplateProfile ||
		!bOK || buildInfo == "" || !sOK {
		return false
	}
	if evidence.SHA256Bytes([]byte(src)) != expectedSHA {
		return false
	}
	return prismTemplateSource(src) == serviceTpl || (buildInfo != PrismBuild && src == serviceTpl)
}

func templateBinding(model map[string]any) (map[string]any, error) {
	raw, err := os.ReadFile(stringVal(model["template_path"]))
	if err != nil || !utf8.Valid(raw) {
		return nil, &evidence.PreflightError{Code: "service_template_mismatch"}
	}
	return map[string]any{
		"profile": PrismTemplateProfile,
		"source":  string(raw),
	}, nil
}

func verifyPrismStartupOptions(cfg map[string]any, args []string, cacheProtocol string) error {
	eng, _ := asMap(cfg["engine"])
	cond, _ := asMap(cfg["conditions"])
	gen, _ := asMap(cfg["generation"])
	if err := CheckGPUOffload(stringVal(eng["backend"]), cliOption(args, "-ngl", "--gpu-layers", "--n-gpu-layers")); err != nil {
		return err
	}
	threads, _ := asStrictInt64(cond["threads"])
	threadsBatch, _ := asStrictInt64(cond["threads_batch"])
	checks := []struct {
		actual   *string
		expected string
	}{
		{cliOption(args, "-t", "--threads"), strconv.FormatInt(threads, 10)},
		{cliOption(args, "-tb", "--threads-batch"), strconv.FormatInt(threadsBatch, 10)},
		{cliOption(args, "--reasoning"), stringVal(gen["reasoning_mode"])},
	}
	for _, c := range checks {
		if c.actual == nil || *c.actual != c.expected {
			return &evidence.PreflightError{Code: "required_startup_option_unverified"}
		}
	}
	policy := stringVal(cond["cache_policy"])
	cacheOK := policy == "disabled" || (policy == "enabled" && cacheProtocol == CacheProtocolPrismPrefixReuse)
	if !cacheOK || !evidence.DisabledStartup(args) {
		return &evidence.PreflightError{Code: "cache_policy_unverified"}
	}
	return nil
}

// CountTemplate renders and tokenizes prompt via /apply-template and /tokenize.
func (a *PrismAdapter) CountTemplate(ctx context.Context, cfg map[string]any, prompt string) (map[string]any, error) {
	body := a.RequestBody(cfg, prompt, false)
	tplVal, err := a.Management(ctx, "/apply-template", map[string]any{
		"messages":              body["messages"],
		"add_generation_prompt": true,
		"chat_template_kwargs":  body["chat_template_kwargs"],
	}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	tplMap, ok := asMap(tplVal)
	rendered, rOK := tplMap["prompt"].(string)
	if !ok || !rOK {
		return nil, &evidence.PreflightError{Code: "template_render_unverified"}
	}
	tokVal, err := a.Management(ctx, "/tokenize", map[string]any{
		"content":       rendered,
		"add_special":   true,
		"parse_special": true,
	}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	tokMap, ok := asMap(tokVal)
	ids, idsOK := asSlice(tokMap["tokens"])
	if !ok || !idsOK {
		return nil, &evidence.PreflightError{Code: "token_count_unverified"}
	}
	for _, id := range ids {
		if _, nOK := asNonNegInt(id); !nOK {
			return nil, &evidence.PreflightError{Code: "token_count_unverified"}
		}
	}
	gen, _ := asMap(cfg["generation"])
	return map[string]any{
		"input_tokens":           int64(len(ids)),
		"output_budget":          normalizeScalar(gen["max_tokens"]),
		"template_prompt_sha256": evidence.SHA256Bytes([]byte(rendered)),
		"source":                 "apply-template+tokenize:add_special,parse_special",
		"verification":           "verified",
	}, nil
}

// TokenBudget computes prompt token budget and verifies it fits within context_size.
func (a *PrismAdapter) TokenBudget(ctx context.Context, cfg map[string]any, prompt string) (map[string]any, error) {
	record, err := a.CountTemplate(ctx, cfg, prompt)
	if err != nil {
		return nil, err
	}
	gen, _ := asMap(cfg["generation"])
	cond, _ := asMap(cfg["conditions"])
	inTok, _ := asStrictInt64(record["input_tokens"])
	maxTok, _ := asStrictInt64(gen["max_tokens"])
	ctxSize, _ := asStrictInt64(cond["context_size"])
	if inTok+maxTok > ctxSize {
		return nil, &evidence.PreflightError{Code: "context_budget_exceeded"}
	}
	return record, nil
}

// VerifyProperties validates /props build, slots, n_ctx, model_path, chat_template, and startup args.
func (a *PrismAdapter) VerifyProperties(ctx context.Context, cfg map[string]any) (map[string]any, error) {
	raw, err := a.Management(ctx, "/props", nil, 5*time.Second)
	if err != nil {
		return nil, err
	}
	props, ok := asMap(raw)
	eng, _ := asMap(cfg["engine"])
	validBuild := false
	if ok {
		if a.buildInfo != PrismBuild {
			validBuild = props["build_info"] == a.buildInfo
		} else {
			validBuild = evidence.MatchesPrismBuild(stringVal(eng["release"]), props["build_info"])
		}
	}
	if !validBuild {
		return nil, &evidence.PreflightError{Code: "unsupported_engine_build"}
	}
	a.verifiedBuildInfo = stringVal(props["build_info"])
	cond, _ := asMap(cfg["conditions"])
	model, _ := asMap(cfg["model"])
	defGen, _ := asMap(props["default_generation_settings"])
	totalSlots, tsOK := asStrictInt64(props["total_slots"])
	nCtx, nCtxOK := asStrictInt64(defGen["n_ctx"])
	expCtx, _ := asStrictInt64(cond["context_size"])
	if !tsOK || totalSlots != a.expectedSlots || !nCtxOK || nCtx != expCtx || props["model_path"] != model["local_path"] {
		return nil, &evidence.PreflightError{Code: "service_properties_mismatch"}
	}
	var binding map[string]any
	if a.buildInfo == PrismBuild {
		binding, err = templateBinding(model)
		if err != nil {
			return nil, err
		}
	}
	if !MatchesTemplate(model, props, binding) {
		return nil, &evidence.PreflightError{Code: "service_template_mismatch"}
	}
	startupArgs, _ := stringSliceField(eng, "startup_args")
	if err := verifyPrismStartupOptions(cfg, startupArgs, a.cacheProtocol); err != nil {
		return nil, err
	}
	a.templateIdentity = binding
	return props, nil
}

// VerifyEffective checks observed slots[0].params and prompt token usage against frozen config.
func (a *PrismAdapter) VerifyEffective(
	ctx context.Context,
	cfg map[string]any,
	expectedInputTokens *int64,
	state *ResponseState,
) (map[string]any, error) {
	slots, err := a.Slots(ctx)
	if err != nil {
		return nil, err
	}
	gen, _ := asMap(cfg["generation"])
	cond, _ := asMap(cfg["conditions"])
	params, _ := asMap(slots[0]["params"])
	keys := append(append([]string(nil), GenerationNumericKeys...), "max_tokens")
	observed, err := VerifyNumericParams(params, gen, keys, "generation_parameter_unverified")
	if err != nil {
		return nil, err
	}
	if state == nil || !sameOptInt64(state.PromptTokens, expectedInputTokens) {
		return nil, &evidence.PreflightError{Code: "template_token_count_mismatch"}
	}
	if gen["seed_support"] != "supported" {
		return nil, &evidence.PreflightError{Code: "seed_support_not_frozen"}
	}
	paramMap := make(map[string]any, len(observed))
	for k, v := range observed {
		paramMap[k] = map[string]any{
			"requested":    gen[k],
			"effective":    v,
			"verification": "verified",
			"source":       "slots.params",
		}
	}
	buildTag := a.verifiedBuildInfo
	if buildTag == "" {
		buildTag = a.buildInfo
	}
	cacheInfo := map[string]any{"value": "disabled", "source": "startup+cache_prompt=false"}
	if a.cacheProtocol == CacheProtocolPrismPrefixReuse {
		cacheInfo = map[string]any{
			"value":  cond["cache_policy"],
			"source": "frozen_prefix_reuse_request_policy_not_hit_evidence",
		}
	}
	return map[string]any{
		"parameters":                   paramMap,
		"slots":                        slots,
		"template_count_matches_usage": true,
		"stop":                         map[string]any{"value": gen["stop"], "source": buildTag + ":request_mapping"},
		"reasoning":                    map[string]any{"value": gen["reasoning_mode"], "source": "startup+template"},
		"cache":                        cacheInfo,
	}, nil
}
