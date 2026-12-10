package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"inferyard/internal/evidence"
	"inferyard/internal/redaction"
)

func TestParityPrismProtocolErrorCodes(t *testing.T) {
	cases := []struct {
		Name   string   `json:"name"`
		Events []string `json:"events"`
	}{
		{"invalid_sse_json", []string{"{not-json"}},
		{"service_error_event", []string{`{"error":"boom","choices":[]}`}},
		{"invalid_usage", []string{`{"usage":{"prompt_tokens":true},"choices":[]}`}},
		{"invalid_choices", []string{`{"choices":[{"index":0,"delta":{}},{"index":1,"delta":{}}]}`}},
		{"invalid_choice", []string{`{"choices":[{"index":1,"delta":{}}]}`}},
		{"invalid_delta", []string{`{"choices":[{"index":0,"delta":"bad"}]}`}},
		{"invalid_content_type", []string{`{"choices":[{"index":0,"delta":{"content":123}}]}`}},
		{"unexpected_finish_reason", []string{`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`}},
		{"invalid_finish_reason_dup", []string{
			`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		}},
		{"content_after_finish", []string{
			`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`{"choices":[{"index":0,"delta":{"content":"late"}}]}`,
		}},
		{"missing_finish_on_done", []string{"[DONE]"}},
		{"event_after_done", []string{
			`{"choices":[{"index":0,"delta":{"content":"a"},"finish_reason":"stop"}]}`,
			"[DONE]",
			`{"choices":[]}`,
		}},
	}
	want := runPythonAdapterParity[[]string](t, `
import json, sys
from inferyard.adapters.prism import ProtocolError, ResponseState, StreamProtocol
from inferyard.contracts.redaction import Redactor
out = []
for c in json.load(sys.stdin):
    p = StreamProtocol(ResponseState(1), Redactor([]), lambda *a: None)
    reason = ""
    try:
        for i, ev in enumerate(c["events"]):
            p.accept(ev, 10 + i)
    except ProtocolError as exc:
        reason = str(exc)
    out.append(reason)
json.dump(out, sys.stdout)
`, cases)

	for i, c := range cases {
		p, _ := NewPrismStreamProtocol(&ResponseState{TSendNS: 1}, redaction.NewRedactor(), nil, false, true)
		var got string
		for j, ev := range c.Events {
			if err := p.Accept(ev, int64(10+j)); err != nil {
				var pe *ProtocolError
				if errors.As(err, &pe) {
					got = pe.Reason
				} else {
					got = err.Error()
				}
				break
			}
		}
		if got != want[i] || got == "" {
			t.Errorf("%s: got %q, want %q", c.Name, got, want[i])
		}
	}
}

func TestParityGenerationDecoderErrorCodes(t *testing.T) {
	rid := strings.Repeat("a", 32)
	iid := strings.Repeat("b", 32)
	cases := []struct {
		Name      string `json:"name"`
		Streaming bool   `json:"streaming"`
		Wire      string `json:"wire"`
	}{
		{"bad_frame_field", true, "event: ping\n\n"},
		{"bad_json", true, "data: {bad\n\n"},
		{"error_frame", true, `data: {"error":"x","lab_request_id":"` + rid + `","lab_server_instance_id":"` + iid + `","choices":[]}` + "\n\n"},
		{"wrong_id", true, `data: {"lab_request_id":"` + iid + `","lab_server_instance_id":"` + iid + `","choices":[]}` + "\n\n"},
		{"truncated", true, `data: {"lab_request_id":"` + rid + `","lab_server_instance_id":"` + iid + `","choices":[]}`},
		{"missing_done", true, `data: {"lab_request_id":"` + rid + `","lab_server_instance_id":"` + iid + `","choices":[{"index":0,"delta":{"content":"x"},"finish_reason":"stop"}]}` + "\n\n"},
		{"missing_finish", true, "data: [DONE]\n\n"},
		{"usage_mismatch", true, `data: {"lab_request_id":"` + rid + `","lab_server_instance_id":"` + iid + `","choices":[{"index":0,"delta":{"content":"x"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":99}}` + "\n\ndata: [DONE]\n\n"},
		{"ordinary_bad_choices", false, `{"lab_request_id":"` + rid + `","lab_server_instance_id":"` + iid + `","choices":[]}`},
		{"ordinary_bad_delta", false, `{"lab_request_id":"` + rid + `","lab_server_instance_id":"` + iid + `","choices":[{"index":0,"message":{"content":123},"finish_reason":"stop"}]}`},
	}

	want := runPythonAdapterParity[[]string](t, `
import json, sys
from inferyard.adapters.lab_generation import GenerationDecoder, LabProtocolError
rid, iid = "a"*32, "b"*32
out = []
for c in json.load(sys.stdin):
    d = GenerationDecoder(rid, iid, streaming=c["streaming"], t_send_ns=1)
    reason = ""
    try:
        d.feed(c["wire"].encode("utf-8"), observed_ns=10)
        d.finish(observed_ns=20)
    except LabProtocolError as exc:
        reason = exc.reason
    out.append(reason)
json.dump(out, sys.stdout)
`, cases)

	for i, c := range cases {
		d, err := NewGenerationDecoder(rid, iid, c.Streaming, 1)
		if err != nil {
			t.Fatal(err)
		}
		err = d.Feed([]byte(c.Wire), 10)
		if err == nil {
			_, err = d.Finish(20)
		}
		var lpe *evidence.LabProtocolError
		if !errors.As(err, &lpe) || lpe.Reason != want[i] {
			t.Errorf("%s: got %v, want %q", c.Name, err, want[i])
		}
	}
}

func TestParityLocalProtocolNegativeReasonCodes(t *testing.T) {
	cfg := map[string]any{"engine": map[string]any{"served_model": "demo"}, "conditions": map[string]any{"context_size": int64(8192)}}

	type checkCase struct {
		Name   string `json:"name"`
		Kind   string `json:"kind"`
		Family string `json:"family"`
		Raw    string `json:"raw"`
	}
	cases := []checkCase{
		{"models_empty", "models", "llama-cpp", `{"data":[]}`},
		{"models_wrong_id", "models", "vllm", `{"data":[{"id":"other"}]}`},
		{"models_strata_bad_alias", "models", "strata", `{"data":[{"id":"demo"},{"id":"a1","alias_of":"other"}]}`},
		{"mlx_synthetic_true", "service", "mlx-lm", `{"local_engine_protocol":"mlx-lm-formal.v1","synthetic":true,"max_model_len":8192,"version":"0.24.0"}`},
		{"mlx_ctx_mismatch", "service", "mlx-lm", `{"local_engine_protocol":"mlx-lm-formal.v1","synthetic":false,"max_model_len":4096,"version":"0.24.0"}`},
		{"llama_bad_build", "service", "llama-cpp", `{"build_info":"bad-ver"}`},
		{"vllm_bad_ver", "service", "vllm", `{"version":"v-not-semver"}`},
		{"omlx_bad_status", "omlx_status", "omlx", `{"status":"err","active_requests":0,"waiting_requests":0,"models_loading":0}`},
		{"strata_bad_status", "strata_status", "polystrata", `{"busy":"no","queued":0}`},
		{"prom_missing", "queue", "llama-cpp", "llamacpp:requests_processing 0\n"},
		{"prom_incomplete", "queue", "llama-cpp", "llamacpp:requests_processing{a=\"1\"} 0\nllamacpp:requests_deferred{a=\"2\"} 0\n"},
		{"prom_duplicate", "queue", "vllm", "vllm:num_requests_running 0\nvllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"},
		{"prom_float_val", "queue", "vllm", "vllm:num_requests_running 0.5\nvllm:num_requests_waiting 0\n"},
		{"prom_bad_labels", "queue", "vllm", "vllm:num_requests_running{bad} 0\nvllm:num_requests_waiting 0\n"},
		{"strata_unloaded", "queue", "strata", "strata:model_loaded 0\nllamacpp:requests_processing 0\nllamacpp:requests_deferred 0\n"},
	}

	want := runPythonAdapterParity[[]string](t, `
import json, sys
from inferyard.adapters.engine_fit import FitTransportError, parse_json_body
from inferyard.adapters.local_engines.protocol import (
    models, queue, sanitize_omlx_status, sanitize_polystrata_status, service,
)
cfg = {"engine": {"served_model": "demo"}, "conditions": {"context_size": 8192}}
out = []
for c in json.load(sys.stdin):
    reason = ""
    try:
        if c["kind"] == "models":
            models(c["raw"], "demo", family=c["family"])
        elif c["kind"] == "service":
            service(c["family"], parse_json_body(c["raw"]), cfg)
        elif c["kind"] == "omlx_status":
            sanitize_omlx_status(c["raw"])
        elif c["kind"] == "strata_status":
            sanitize_polystrata_status(c["raw"])
        elif c["kind"] == "queue":
            queue(c["family"], "demo", c["raw"])
    except FitTransportError as exc:
        reason = exc.reason
    out.append(reason)
json.dump(out, sys.stdout)
`, cases)

	for i, c := range cases {
		var err error
		switch c.Kind {
		case "models":
			err = ValidateLocalModels(c.Raw, "demo", c.Family)
		case "service":
			var p map[string]any
			p, err = ParseLocalJSONBody(c.Raw)
			if err == nil {
				_, err = ValidateLocalService(c.Family, p, cfg, nil, nil)
			}
		case "omlx_status":
			_, err = SanitizeOMLXStatus(c.Raw)
		case "strata_status":
			_, err = SanitizePolystrataStatus(c.Raw)
		case "queue":
			raw := c.Raw
			_, err = ValidateLocalQueue(c.Family, "demo", &raw, nil)
		}
		var fe *FitTransportError
		if !errors.As(err, &fe) || fe.Reason != want[i] {
			t.Errorf("%s: got %v, want %q", c.Name, err, want[i])
		}
	}
}

func TestLabCancelUnconfirmedAndEvidenceSinkPropagation(t *testing.T) {
	cfg := sampleLabConfig(KVMemAdapterID)
	instanceID := strings.Repeat("2", 32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/lab/v1/identity":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"protocol": evidence.LabProtocolVersion, "server_instance_id": instanceID,
				"engine": KVMemAdapterID, "build_id": "lab-v1.2.3",
				"model":           map[string]any{"kind": "gguf", "sha256": strings.Repeat("a", 64), "bytes": 1024},
				"template_sha256": strings.Repeat("b", 64),
				"capabilities": map[string]any{
					"lifecycle": true, "request_cancel": true, "request_id": true,
					"token_budget": true, "effective_parameters": true,
				},
			})
		case r.URL.Path == "/lab/v1/lifecycle":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"protocol": evidence.LabProtocolVersion, "server_instance_id": instanceID,
				"snapshot_seq": 1, "poisoned": false, "active_total": 0,
				"stages": map[string]any{
					"accepted_waiting": 0, "preparing": 0, "prefilling": 0,
					"decoding": 0, "output_draining": 0, "releasing": 0,
				},
				"requests": []any{},
			})
		case r.URL.Path == "/v1/chat/completions":
			w.WriteHeader(http.StatusInternalServerError)
		case strings.HasSuffix(r.URL.Path, "/cancel"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"protocol": evidence.LabProtocolVersion,
				"error":    "request_not_found",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter, err := NewKVMemAdapter(srv.URL, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer adapter.Close()
	if _, err := adapter.VerifyProperties(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	res, err := adapter.Generate(context.Background(), adapter.RequestBody(cfg, "hi", true), time.Second, nil, nil)
	if err != nil || res["error_category"] != "http_error_cancel_unconfirmed" {
		t.Fatalf("expected http_error_cancel_unconfirmed, got (%#v, %v)", res, err)
	}

	// EvidenceError from emit sink MUST propagate as fatal error (not converted to terminal failed).
	sinkErr := evidence.NewEvidenceError("disk_full")
	_, err = adapter.Generate(context.Background(), adapter.RequestBody(cfg, "hi", true), time.Second, func(string, map[string]any, int64) error {
		return sinkErr
	}, nil)
	if !errors.Is(err, sinkErr) {
		t.Fatalf("expected sink EvidenceError propagation, got %v", err)
	}

	// Same EvidenceError propagation on PrismAdapter.
	prism, _ := NewPrismAdapter(srv.URL, Options{})
	defer prism.Close()
	prism.SetCaptureArrivals(true)
	_, err = prism.Generate(context.Background(), map[string]any{"stream": true}, time.Second, func(string, map[string]any, int64) error {
		return sinkErr
	}, nil)
	if !errors.Is(err, sinkErr) {
		t.Fatalf("expected Prism sink EvidenceError propagation, got %v", err)
	}
}
