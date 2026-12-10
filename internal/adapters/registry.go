package adapters

import (
	"inferyard/internal/evidence"
)

// WindowsBatchAdapters lists adapters eligible for Windows Phase 2 batch live runs,
// matching cli/src/inferyard/registry.py:WINDOWS_BATCH_ADAPTERS.
var WindowsBatchAdapters = []string{
	KVMemAdapterID,
	NInferAdapterID,
	PrismAdapterID,
}

// SupportedAdapters returns all implemented Wave 4a adapter identifiers in canonical order.
func SupportedAdapters() []string {
	return []string{
		PrismAdapterID,
		LlamaCppAdapterID,
		KVMemAdapterID,
		NInferAdapterID,
		LocalOpenAIAdapterID,
	}
}

// BuildAdapter constructs the concrete Adapter declared by cfg["engine"]["adapter"],
// dispatching identically to cli/src/inferyard/registry.py:adapter_factory.
// When opts.Origin is empty, cfg["endpoint"]["url"] is used.
func BuildAdapter(cfg map[string]any, opts Options) (Adapter, error) {
	eng, _ := asMap(cfg["engine"])
	identifier := stringVal(eng["adapter"])
	origin := opts.Origin
	if origin == "" {
		ep, _ := asMap(cfg["endpoint"])
		origin = stringVal(ep["url"])
	}
	return BuildAdapterByID(identifier, origin, opts)
}

// BuildAdapterByID constructs the concrete Adapter for identifier bound to origin.
func BuildAdapterByID(identifier, origin string, opts Options) (Adapter, error) {
	switch identifier {
	case PrismAdapterID:
		return NewPrismAdapter(origin, opts)
	case LlamaCppAdapterID:
		return NewLlamaCppAdapter(origin, opts)
	case KVMemAdapterID:
		return NewKVMemAdapter(origin, opts)
	case NInferAdapterID:
		return NewNInferAdapter(origin, opts)
	case LocalOpenAIAdapterID:
		return NewLocalEngineAdapter(origin, opts)
	default:
		return nil, &evidence.ContractError{
			Field:  "config.engine.adapter",
			Reason: "adapter is not implemented",
		}
	}
}

// RequestBody dispatches frozen chat-completion request body construction by adapter ID,
// matching cli/src/inferyard/adapters/requests.py:request_body.
func RequestBody(cfg map[string]any, prompt string, stream bool) (map[string]any, error) {
	eng, _ := asMap(cfg["engine"])
	switch stringVal(eng["adapter"]) {
	case PrismAdapterID, LlamaCppAdapterID:
		return PrismRequestBody(cfg, prompt, stream), nil
	case KVMemAdapterID, NInferAdapterID:
		return LabRequestBody(cfg, prompt, stream), nil
	case LocalOpenAIAdapterID:
		return LocalRequestBody(cfg, prompt, stream), nil
	default:
		return nil, &evidence.ContractError{
			Field:  "config.engine.adapter",
			Reason: "adapter is not implemented",
		}
	}
}

// IdleEvidence constructs an idle_observed event payload matching adapters/requests.py:idle_evidence.
func IdleEvidence(adapter Adapter, state string, observation any) map[string]any {
	source := "/slots:is_processing"
	if adapter != nil && adapter.IdleSource() != "" {
		source = adapter.IdleSource()
	}
	result := map[string]any{
		"state":  state,
		"source": source,
	}
	if source == "/lab/v1/lifecycle" {
		result["lab_snapshot"] = observation
	}
	return result
}

// IsNative reports whether adapter runs in native observation mode.
func IsNative(adapter Adapter) bool {
	return adapter != nil && adapter.ObservationMode() == "native"
}

// ObservesBeforeIdle reports whether identifier observes service_properties in pre_idle stage.
func ObservesBeforeIdle(identifier string) bool {
	return evidence.ObservesBeforeIdle(identifier)
}
