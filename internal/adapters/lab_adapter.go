package adapters

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/redaction"
)

var labUsageEmitKeys = []string{
	"prompt_tokens",
	"completion_tokens",
	"cached_tokens",
	"reasoning_tokens",
	"usage_missing_reasons",
}

// LabAdapter implements the formal serial text adapter with discovered lab_observation.v1
// or native observation capabilities, matching adapters/lab_adapter.py:LabAdapter.
type LabAdapter struct {
	engineID           string
	client             *LoopbackClient
	redactor           *redaction.Redactor
	observationMode    string
	timingDefinition   string
	binding            map[string]any
	tracker            *evidence.LabObservationTracker
	lastState          *ResponseState
	pendingRequest     string
	captureArrivals    bool
	nativeUncertain    bool
	nativeCancellation map[string]any
	drainSeconds       float64
	observations       []map[string]any
	capabilityEvidence map[string]any
	nextRequestID      string
	cacheProtocol      string
	clock              ClockFunc
}

// KVMemAdapter is the LabAdapter specialization for kvmem (GGUF).
type KVMemAdapter struct{ *LabAdapter }

// NInferAdapter is the LabAdapter specialization for ninfer (native container).
type NInferAdapter struct{ *LabAdapter }

// NewLabAdapter creates a LabAdapter for engineID pinned to a validated loopback origin.
func NewLabAdapter(engineID, origin string, opts Options) (*LabAdapter, error) {
	client, err := NewLoopbackClient(origin, LoopbackClientOptions{
		Secret:     opts.Secret,
		Transport:  opts.Transport,
		LookupHost: opts.LookupHost,
	})
	if err != nil {
		return nil, err
	}
	return &LabAdapter{
		engineID:     engineID,
		client:       client,
		redactor:     redaction.NewRedactor(opts.Secret),
		drainSeconds: 5,
		clock:        resolveClock(opts.Clock),
	}, nil
}

// NewKVMemAdapter constructs a KVMemAdapter (engine_id = "kvmem").
func NewKVMemAdapter(origin string, opts Options) (*KVMemAdapter, error) {
	base, err := NewLabAdapter(KVMemAdapterID, origin, opts)
	if err != nil {
		return nil, err
	}
	return &KVMemAdapter{LabAdapter: base}, nil
}

// NewNInferAdapter constructs a NInferAdapter (engine_id = "ninfer").
func NewNInferAdapter(origin string, opts Options) (*NInferAdapter, error) {
	base, err := NewLabAdapter(NInferAdapterID, origin, opts)
	if err != nil {
		return nil, err
	}
	return &NInferAdapter{LabAdapter: base}, nil
}

func (a *LabAdapter) AdapterID() string                  { return a.engineID }
func (a *LabAdapter) Origin() string                     { return a.client.Origin }
func (a *LabAdapter) IdleSource() string                 { return "/lab/v1/lifecycle" }
func (a *LabAdapter) ObservationMode() string            { return a.observationMode }
func (a *LabAdapter) LocalProfile() bool                 { return false }
func (a *LabAdapter) HaltOnFailed() bool                 { return true }
func (a *LabAdapter) Redactor() *redaction.Redactor      { return a.redactor }
func (a *LabAdapter) LastState() *ResponseState          { return a.lastState }
func (a *LabAdapter) CapabilityEvidence() map[string]any { return a.capabilityEvidence }
func (a *LabAdapter) TemplateIdentity() map[string]any   { return nil }
func (a *LabAdapter) NativeUncertain() bool              { return a.nativeUncertain }
func (a *LabAdapter) TimingDefinition() string           { return a.timingDefinition }
func (a *LabAdapter) SetTimingDefinition(def string)     { a.timingDefinition = def }
func (a *LabAdapter) SetCaptureArrivals(enabled bool)    { a.captureArrivals = enabled }
func (a *LabAdapter) SetCacheProtocol(protocol string)   { a.cacheProtocol = protocol }
func (a *LabAdapter) Close() error                       { return a.client.Close() }

// LabRequestBody constructs the frozen lab chat-completion request body.
func LabRequestBody(cfg map[string]any, prompt string, stream bool) map[string]any {
	model, _ := asMap(cfg["model"])
	gen, _ := asMap(cfg["generation"])
	body := map[string]any{
		"model":    model["display_name"],
		"messages": []any{map[string]any{"role": "user", "content": prompt}},
		"n":        int64(1),
		"stream":   stream,
	}
	for k, v := range gen {
		if k != "seed_support" && k != "reasoning_mode" {
			body[k] = deepCopyValue(v)
		}
	}
	if stream {
		body["stream_options"] = map[string]any{"include_usage": true}
	}
	return body
}

// RequestBody builds a lab request body matching lab_adapter.py:LabAdapter.request_body.
func (a *LabAdapter) RequestBody(cfg map[string]any, prompt string, stream bool) map[string]any {
	return LabRequestBody(cfg, prompt, stream)
}

// Headers builds lab identity/request correlation headers (empty in native mode).
func (a *LabAdapter) Headers(requestID string) map[string]string {
	if a.observationMode == "native" || a.binding == nil {
		return nil
	}
	hdrs := map[string]string{"X-Lab-Instance-ID": stringVal(a.binding["server_instance_id"])}
	if requestID != "" {
		hdrs["X-Lab-Request-ID"] = requestID
	}
	return hdrs
}

// Read executes a bounded GET/POST request against a lab contract endpoint.
func (a *LabAdapter) Read(
	ctx context.Context,
	path string,
	body map[string]any,
	deadline time.Time,
	headers map[string]string,
) ([]byte, error) {
	reqCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	method := http.MethodGet
	var encoded []byte
	if body != nil {
		method = http.MethodPost
		var err error
		encoded, err = canonicaljson.Marshal(body, canonicaljson.Options{})
		if err != nil {
			return nil, &evidence.PreflightError{Code: "lab_contract_unavailable"}
		}
	}
	req, err := a.client.NewRequest(reqCtx, method, path, encoded, headers)
	if err != nil {
		return nil, &evidence.PreflightError{Code: "lab_contract_unavailable"}
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, &evidence.PreflightError{Code: "lab_contract_unavailable"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, &evidence.PreflightError{Code: "lab_contract_http_error"}
	}
	raw, err := ReadBoundedBytes(reqCtx, resp.Body, MaxLabResponseBytes, &evidence.PreflightError{Code: "lab_contract_response_too_large"})
	if err != nil {
		var pf *evidence.PreflightError
		if errors.As(err, &pf) {
			return nil, err
		}
		return nil, &evidence.PreflightError{Code: "lab_contract_unavailable"}
	}
	return raw, nil
}

// Identity fetches and validates /lab/v1/identity, ensuring server_instance_id never changes.
func (a *LabAdapter) Identity(ctx context.Context, deadline time.Time) (map[string]any, error) {
	raw, err := a.Read(ctx, "/lab/v1/identity", nil, deadline, nil)
	if err != nil {
		return nil, err
	}
	value, err := evidence.ParseLabIdentity(raw, a.engineID)
	if err != nil {
		return nil, &evidence.PreflightError{Code: err.Error()}
	}
	if a.binding != nil && !evidence.ValuesEqual(value, a.binding) {
		return nil, &evidence.PreflightError{Code: "lab_identity_changed"}
	}
	if a.binding == nil {
		if !allCapabilitiesTrue(value) {
			return nil, &evidence.PreflightError{Code: "lab_required_capability_missing"}
		}
		tracker, err := evidence.NewLabObservationTracker(stringVal(value["server_instance_id"]))
		if err != nil {
			return nil, &evidence.PreflightError{Code: err.Error()}
		}
		a.binding = value
		a.tracker = tracker
	}
	if !time.Now().Before(deadline) {
		return nil, &evidence.PreflightError{Code: "lab_contract_deadline_exceeded"}
	}
	return value, nil
}

// Lifecycle fetches, validates, and monotonically tracks /lab/v1/lifecycle.
func (a *LabAdapter) Lifecycle(ctx context.Context, deadline time.Time) (map[string]any, error) {
	raw, err := a.Read(ctx, "/lab/v1/lifecycle", nil, deadline, a.Headers(""))
	if err != nil {
		return nil, err
	}
	obj, err := parseStrictLabObject(raw, "lab_invalid_lifecycle")
	if err != nil {
		return nil, &evidence.PreflightError{Code: err.Error()}
	}
	if err := a.tracker.AcceptLifecycle(obj); err != nil {
		return nil, &evidence.PreflightError{Code: err.Error()}
	}
	return obj, nil
}

// RequestStatus fetches, validates, and monotonically tracks /lab/v1/requests/{requestID}.
func (a *LabAdapter) RequestStatus(ctx context.Context, requestID string, deadline time.Time) (map[string]any, error) {
	raw, err := a.Read(ctx, "/lab/v1/requests/"+requestID, nil, deadline, a.Headers(""))
	if err != nil {
		return nil, err
	}
	obj, err := parseStrictLabObject(raw, "lab_invalid_request")
	if err != nil {
		return nil, &evidence.PreflightError{Code: err.Error()}
	}
	probe, err := evidence.NewLabObservationTracker(stringVal(a.binding["server_instance_id"]))
	if err != nil {
		return nil, &evidence.PreflightError{Code: err.Error()}
	}
	if err := probe.AcceptRequest(obj); err != nil {
		return nil, &evidence.PreflightError{Code: err.Error()}
	}
	if obj["request_id"] != requestID {
		return nil, &evidence.PreflightError{Code: "lab_request_mismatch"}
	}
	if err := a.tracker.AcceptRequest(obj); err != nil {
		return nil, &evidence.PreflightError{Code: err.Error()}
	}
	return obj, nil
}

// Management reads and strictly decodes a lab management endpoint.
func (a *LabAdapter) Management(ctx context.Context, path string, body map[string]any, timeout time.Duration) (any, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	raw, err := a.Read(ctx, path, body, time.Now().Add(timeout), a.Headers(""))
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(raw) {
		return nil, &evidence.LabProtocolError{Reason: "lab_invalid_management"}
	}
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, &evidence.LabProtocolError{Reason: "lab_invalid_management"}
	}
	return val, nil
}

// PrepareRequest attaches lab_request_id / lab_server_instance_id (or sets nextRequestID in native mode).
func (a *LabAdapter) PrepareRequest(body map[string]any) (map[string]any, error) {
	out := deepCopyMap(body)
	if a.observationMode == "native" {
		a.nextRequestID = newUUID4Hex()
		return out, nil
	}
	if a.binding == nil {
		return nil, &evidence.PreflightError{Code: "lab_identity_not_bound"}
	}
	out["lab_request_id"] = newUUID4Hex()
	out["lab_server_instance_id"] = a.binding["server_instance_id"]
	return out, nil
}

// WaitIdle polls identity, pending request release, and lifecycle until engine drain is proven.
func (a *LabAdapter) WaitIdle(ctx context.Context, timeout time.Duration, observe ObserveFunc) (bool, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ctx != nil && ctx.Err() != nil {
			return false, ctx.Err()
		}
		if _, err := a.Identity(ctx, deadline); err != nil {
			return false, err
		}
		var req map[string]any
		if a.pendingRequest != "" {
			var err error
			req, err = a.RequestStatus(ctx, a.pendingRequest, deadline)
			if err != nil {
				return false, err
			}
		}
		snapshot, err := a.Lifecycle(ctx, deadline)
		if err != nil {
			return false, err
		}
		if _, err := a.Identity(ctx, deadline); err != nil {
			return false, err
		}
		at, _ := asNonNegInt(snapshot["active_total"])
		idle := at == 0 && snapshot["poisoned"] == false && (req == nil || req["phase"] == "released")
		if observe != nil {
			var cancelObs any
			if len(a.observations) > 0 {
				cancelObs = a.observations[len(a.observations)-1]
			}
			st := "busy"
			if idle {
				st = "idle"
			}
			var reqVal any
			if req != nil {
				reqVal = req
			}
			observe(st, map[string]any{"lifecycle": snapshot, "request": reqVal, "cancellation": cancelObs})
		}
		if idle {
			a.pendingRequest = ""
			a.observations = nil
			return true, nil
		}
		wait := 20 * time.Millisecond
		if rem := time.Until(deadline); wait > rem {
			wait = rem
		}
		if err := sleepContext(ctx, wait); err != nil {
			return false, err
		}
	}
	return false, nil
}

// Cancel notifies the lab cancel endpoint (or marks nativeUncertain in native mode).
func (a *LabAdapter) Cancel(ctx context.Context, requestID string) (map[string]any, error) {
	if a.observationMode == "native" {
		a.nativeUncertain = true
		a.nativeCancellation = map[string]any{
			"client_action":  "close_http_response_context",
			"native_cancel":  nil,
			"missing_reason": "request_cancel_endpoint_not_discovered",
		}
		return a.nativeCancellation, nil
	}
	deadline := time.Now().Add(durationFromSeconds(a.drainSeconds))
	raw, err := a.Read(ctx, "/lab/v1/requests/"+requestID+"/cancel", map[string]any{}, deadline, a.Headers(""))
	if err != nil {
		return nil, err
	}
	val, err := parseLabCancel(raw, stringVal(a.binding["server_instance_id"]), requestID)
	if err != nil {
		return nil, &evidence.PreflightError{Code: err.Error()}
	}
	if _, hasErr := val["error"]; hasErr {
		return nil, &evidence.PreflightError{Code: "lab_cancel_unconfirmed"}
	}
	a.observations = append(a.observations, val)
	return val, nil
}
