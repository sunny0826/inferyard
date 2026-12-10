package adapters

import (
	"context"

	"inferyard/internal/evidence"
)

// LlamaCppAdapter implements the pinned upstream llama.cpp b11146-7fe450e19 adapter.
type LlamaCppAdapter struct {
	*PrismAdapter
}

// NewLlamaCppAdapter creates a LlamaCppAdapter matching prism.py:LlamaCppAdapter.
func NewLlamaCppAdapter(origin string, opts Options) (*LlamaCppAdapter, error) {
	base, err := NewPrismAdapter(origin, opts)
	if err != nil {
		return nil, err
	}
	base.buildInfo = LlamaCppBuild
	return &LlamaCppAdapter{PrismAdapter: base}, nil
}

func (a *LlamaCppAdapter) AdapterID() string { return LlamaCppAdapterID }

// VerifyProperties enforces upstream b11146 release, CPU backend, slots_debug, and /props.endpoint_slots.
func (a *LlamaCppAdapter) VerifyProperties(ctx context.Context, cfg map[string]any) (map[string]any, error) {
	eng, _ := asMap(cfg["engine"])
	if eng["adapter"] != LlamaCppAdapterID || eng["release"] != LlamaCppBuild {
		return nil, &evidence.PreflightError{Code: "unsupported_engine_release"}
	}
	if eng["backend"] != "cpu" {
		return nil, &evidence.PreflightError{Code: "unsupported_engine_backend"}
	}
	if eng["slots_debug"] != true {
		return nil, &evidence.PreflightError{Code: "upstream_slots_debug_not_frozen"}
	}
	if a.cacheProtocol != "" {
		return nil, &evidence.PreflightError{Code: "upstream_cache_protocol_not_implemented"}
	}
	props, err := a.PrismAdapter.VerifyProperties(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if props["endpoint_slots"] != true {
		return nil, &evidence.PreflightError{Code: "upstream_slots_endpoint_unverified"}
	}
	return props, nil
}

// VerifyEffective additionally checks n_predict and stop in slots[0].params.
func (a *LlamaCppAdapter) VerifyEffective(
	ctx context.Context,
	cfg map[string]any,
	expectedInputTokens *int64,
	state *ResponseState,
) (map[string]any, error) {
	result, err := a.PrismAdapter.VerifyEffective(ctx, cfg, expectedInputTokens, state)
	if err != nil {
		return nil, err
	}
	slots, _ := result["slots"].([]map[string]any)
	params, _ := asMap(slots[0]["params"])
	gen, _ := asMap(cfg["generation"])
	nPredict, npOK := asStrictInt64(params["n_predict"])
	maxTok, mtOK := asStrictInt64(gen["max_tokens"])
	if !npOK || !mtOK || nPredict != maxTok {
		return nil, &evidence.PreflightError{Code: "generation_parameter_unverified"}
	}
	if !evidence.ValuesEqual(params["stop"], gen["stop"]) {
		return nil, &evidence.PreflightError{Code: "stop_parameter_unverified"}
	}
	result["stop"] = map[string]any{
		"value":  gen["stop"],
		"source": "slots.params.stop",
	}
	return result, nil
}
