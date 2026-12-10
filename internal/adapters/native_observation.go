package adapters

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

// NativeObservationPaths lists endpoints probed during bounded native capability discovery.
var NativeObservationPaths = []string{
	"/lab/v1/identity",
	"/lab/v1/lifecycle",
	"/health",
	"/v1/models",
	"/slots",
	"/metrics",
	"/props",
}

// OpenAIGenerationDecoder decodes standard OpenAI-compatible streams/responses in native mode,
// mapping reasoning_content -> reasoning and extracting server or oMLX timings.
type OpenAIGenerationDecoder struct {
	*GenerationDecoder
	Timings map[string]any
}

// NewOpenAIGenerationDecoder constructs an OpenAIGenerationDecoder matching native_observation.py.
func NewOpenAIGenerationDecoder(
	requestID, instanceID string,
	streaming bool,
	tSendNS int64,
) (*OpenAIGenerationDecoder, error) {
	base, err := NewGenerationDecoder(requestID, instanceID, streaming, tSendNS)
	if err != nil {
		return nil, err
	}
	dec := &OpenAIGenerationDecoder{GenerationDecoder: base}
	base.checkIDsFn = dec.captureTimingsFromPayload
	base.normalizeDeltaFn = copyReasoningContent
	base.normalizeMessageFn = copyReasoningContent
	return dec, nil
}

func (d *OpenAIGenerationDecoder) captureTimingsFromPayload(payload map[string]any) error {
	if rawTimings, ok := asMap(payload["timings"]); ok {
		d.Timings = rawTimings
	} else if usage, ok := asMap(payload["usage"]); ok {
		if extracted := ExtractOMLXTimings(usage); extracted != nil {
			d.Timings = extracted
		}
	}
	return nil
}

func copyReasoningContent(obj map[string]any) map[string]any {
	rc, hasRC := obj["reasoning_content"]
	if !hasRC || obj["reasoning"] != nil {
		return obj
	}
	copied := make(map[string]any, len(obj)+1)
	for k, v := range obj {
		copied[k] = v
	}
	copied["reasoning"] = rc
	return copied
}

func omlxCachedTokens(details any) (int64, bool) {
	if details == nil {
		return 0, true
	}
	m, ok := asMap(details)
	if !ok {
		return 0, false
	}
	raw := m["cached_tokens"]
	if raw == nil {
		return 0, true
	}
	return asNonNegInt(raw)
}

func nonNegFloatDefault(val any, def float64) (float64, bool) {
	if val == nil {
		return def, true
	}
	f, ok := asStrictFloat64(val)
	if !ok || f < 0 {
		return 0, false
	}
	return f, true
}

func optionalNonNegFloat(usage map[string]any, key string) (any, bool) {
	raw := usage[key]
	if raw == nil {
		return nil, true
	}
	f, ok := asStrictFloat64(raw)
	if !ok || f < 0 {
		return nil, false
	}
	return f, true
}

// ExtractOMLXTimings synthesizes a canonical timings dict from oMLX usage fields,
// matching native_observation.py:_extract_omlx_timings.
func ExtractOMLXTimings(usage map[string]any) map[string]any {
	if usage == nil {
		return nil
	}
	_, hasGenDur := usage["generation_duration"]
	_, hasGenTPS := usage["generation_tokens_per_second"]
	_, hasPromptTPS := usage["prompt_tokens_per_second"]
	if !hasGenDur && !hasGenTPS && !hasPromptTPS {
		return nil
	}
	promptTokens, pOK := asNonNegInt(usage["prompt_tokens"])
	completionTokens, cOK := asNonNegInt(usage["completion_tokens"])
	if !pOK || !cOK {
		return nil
	}
	cached, caOK := omlxCachedTokens(usage["prompt_tokens_details"])
	promptDur, pdOK := nonNegFloatDefault(usage["prompt_eval_duration"], 0.0)
	genDur, gdOK := nonNegFloatDefault(usage["generation_duration"], 0.0)
	if !caOK || !pdOK || !gdOK {
		return nil
	}
	promptTPS, ptOK := optionalNonNegFloat(usage, "prompt_tokens_per_second")
	genTPS, gtOK := optionalNonNegFloat(usage, "generation_tokens_per_second")
	if !ptOK || !gtOK {
		return nil
	}
	promptN := promptTokens - cached
	if promptN < 0 {
		promptN = 0
	}
	return map[string]any{
		"cache_n":              cached,
		"prompt_n":             promptN,
		"predicted_n":          completionTokens,
		"prompt_ms":            promptDur * 1000.0,
		"predicted_ms":         genDur * 1000.0,
		"prompt_per_second":    promptTPS,
		"predicted_per_second": genTPS,
	}
}

// InspectEndpoint performs a bounded read-only GET on path until deadline, matching native_observation.py.
func (a *LabAdapter) InspectEndpoint(ctx context.Context, path string, deadline time.Time) map[string]any {
	var statusAny any
	var bodyAny any
	var reasonAny any
	reqCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var hdrs map[string]string
	if a.binding != nil {
		hdrs = a.Headers("")
	}
	req, err := a.client.NewRequest(reqCtx, http.MethodGet, path, nil, hdrs)
	if err != nil {
		reasonAny = "native_observation_unavailable"
		return map[string]any{"available": nil, "missing_reason": reasonAny, "status_code": statusAny, "body": bodyAny}
	}
	resp, err := a.client.Do(req)
	if err != nil {
		reasonAny = "native_observation_unavailable"
		return map[string]any{"available": nil, "missing_reason": reasonAny, "status_code": statusAny, "body": bodyAny}
	}
	defer resp.Body.Close()
	statusAny = int64(resp.StatusCode)
	raw, err := ReadBoundedBytes(reqCtx, resp.Body, MaxLabResponseBytes, &evidence.PreflightError{Code: "native_observation_size"})
	if err != nil {
		reasonAny = "native_observation_unavailable"
		return map[string]any{"available": nil, "missing_reason": reasonAny, "status_code": statusAny, "body": bodyAny}
	}
	if resp.StatusCode == http.StatusOK {
		if !utf8.Valid(raw) {
			reasonAny = "native_observation_unavailable"
		} else {
			bodyAny = a.redactor.Text(string(raw))
		}
	} else {
		reasonAny = fmt.Sprintf("http_%d", resp.StatusCode)
	}
	var availAny any
	if bodyAny != nil {
		availAny = true
	}
	return map[string]any{
		"available":      availAny,
		"missing_reason": reasonAny,
		"status_code":    statusAny,
		"body":           bodyAny,
	}
}

// Discover probes lab and native endpoints to determine observation_mode ("lab" or "native").
func (a *LabAdapter) Discover(ctx context.Context, cfg map[string]any) (map[string]any, error) {
	matrix := make(map[string]any, len(NativeObservationPaths))
	var rawIdentity *string
	eng, _ := asMap(cfg["engine"])
	obsModeCfg := stringVal(eng["observation_mode"])
	if obsModeCfg == "" {
		obsModeCfg = "auto"
	}
	required := obsModeCfg == "lab_required"
	for _, p := range NativeObservationPaths {
		if p == "/lab/v1/lifecycle" && a.binding == nil && required {
			return nil, &evidence.PreflightError{Code: "lab_contract_http_error: required_lab_observation_unavailable"}
		}
		record := a.InspectEndpoint(ctx, p, time.Now().Add(5*time.Second))
		if p == "/lab/v1/identity" && record["available"] == true {
			bodyStr := stringVal(record["body"])
			rawIdentity = &bodyStr
			if err := a.tryBindDiscoveredIdentity([]byte(bodyStr)); err != nil {
				var pf *evidence.PreflightError
				if errors.As(err, &pf) {
					return nil, err
				}
			}
		}
		matrix[p] = record
	}
	if rawIdentity != nil {
		value, err := evidence.ParseLabIdentity([]byte(*rawIdentity), a.engineID)
		if err != nil {
			if required {
				return nil, &evidence.PreflightError{Code: err.Error()}
			}
			idRec, _ := asMap(matrix["/lab/v1/identity"])
			idRec["available"] = nil
			idRec["missing_reason"] = err.Error()
		} else {
			tracker, tErr := evidence.NewLabObservationTracker(stringVal(value["server_instance_id"]))
			if tErr != nil {
				return nil, &evidence.PreflightError{Code: tErr.Error()}
			}
			a.binding = value
			a.tracker = tracker
			lifeRec, _ := asMap(matrix["/lab/v1/lifecycle"])
			if allCapabilitiesTrue(value) && lifeRec["available"] == true {
				a.observationMode = "lab"
			} else {
				a.observationMode = "native"
			}
		}
	}
	if a.observationMode == "" {
		a.observationMode = "native"
	}
	if required && (a.observationMode != "lab" || a.binding == nil || !allCapabilitiesTrue(a.binding)) {
		return nil, &evidence.PreflightError{Code: "lab_required_capability_missing"}
	}
	reqIDScope := "client_only"
	if a.observationMode == "lab" {
		reqIDScope = "engine"
	}
	a.capabilityEvidence = map[string]any{
		"mode":             a.observationMode,
		"engine":           a.engineID,
		"generation":       "/v1/chat/completions",
		"endpoints":        matrix,
		"request_id_scope": reqIDScope,
		"native_cancel": map[string]any{
			"value":          nil,
			"missing_reason": "request_cancel_endpoint_not_discovered",
		},
		"process_evidence": "Windows PID/FILETIME/exe/argv/cwd/assets; not engine drain proof",
	}
	return a.capabilityEvidence, nil
}

func (a *LabAdapter) tryBindDiscoveredIdentity(raw []byte) error {
	if len(raw) <= MaxLabResponseBytes && utf8.Valid(raw) {
		if parsed, err := canonicaljson.ParseStrict(raw); err == nil {
			if claimed, ok := asMap(parsed); ok {
				if claimed["protocol"] == evidence.LabProtocolVersion && claimed["engine"] != a.engineID {
					return &evidence.PreflightError{Code: "lab_engine_mismatch"}
				}
			}
		}
	}
	value, err := evidence.ParseLabIdentity(raw, a.engineID)
	if err != nil {
		return err
	}
	tracker, err := evidence.NewLabObservationTracker(stringVal(value["server_instance_id"]))
	if err != nil {
		return err
	}
	a.binding = value
	a.tracker = tracker
	return nil
}

func allCapabilitiesTrue(identity map[string]any) bool {
	caps, ok := asMap(identity["capabilities"])
	if !ok || len(caps) == 0 {
		return false
	}
	for _, v := range caps {
		if v != true {
			return false
		}
	}
	return true
}

// WaitReady snapshots available native endpoints and reports !nativeUncertain.
func (a *LabAdapter) WaitReady(ctx context.Context, timeout time.Duration, observe ObserveFunc) (bool, error) {
	deadline := time.Now().Add(timeout)
	eps, _ := asMap(a.capabilityEvidence["endpoints"])
	snapshots := make(map[string]any)
	for _, p := range []string{"/health", "/v1/models", "/slots", "/metrics"} {
		if ep, ok := asMap(eps[p]); ok && ep["available"] == true {
			snapshots[p] = a.InspectEndpoint(ctx, p, deadline)
		}
	}
	if observe != nil {
		var cancelVal any
		if a.nativeCancellation != nil {
			cancelVal = a.nativeCancellation
		}
		observe("unknown", map[string]any{
			"signals":        snapshots,
			"scope":          "native_endpoints",
			"missing_reason": "native_lifecycle_unavailable",
			"cancellation":   cancelVal,
		})
	}
	return !a.nativeUncertain, nil
}

// NativeBudget returns the unverified native token budget record.
func (a *LabAdapter) NativeBudget(cfg map[string]any) map[string]any {
	gen, _ := asMap(cfg["generation"])
	return map[string]any{
		"input_tokens":           nil,
		"output_budget":          normalizeScalar(gen["max_tokens"]),
		"template_prompt_sha256": nil,
		"source":                 nil,
		"verification":           "not_observed",
		"missing_reason":         "exact_template_budget_unavailable",
	}
}

// NativeParameters returns the unverified native effective-parameters record.
func (a *LabAdapter) NativeParameters(cfg map[string]any) map[string]any {
	gen, _ := asMap(cfg["generation"])
	params := make(map[string]any, len(gen))
	for k, v := range gen {
		params[k] = map[string]any{
			"requested":      v,
			"effective":      nil,
			"source":         nil,
			"verification":   "not_observed",
			"missing_reason": "effective_parameter_unavailable",
		}
	}
	return map[string]any{
		"parameters":                   params,
		"template_count_matches_usage": nil,
		"missing_reason":               "exact_template_budget_unavailable",
	}
}
