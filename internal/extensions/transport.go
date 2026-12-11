package extensions

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"inferyard/internal/adapters"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/redaction"
	"inferyard/internal/scoring"
)

const maxExtensionCompletionBytes = 1024 * 1024

var disallowedServerToolFlags = map[string]bool{
	"--agent":         true,
	"--tools":         true,
	"--tools-runtime": true,
	"--mcp-server":    true,
}

// TransportOptions configures ExtensionTransport.
type TransportOptions struct {
	AnswerPolicy map[string]any
	Secret       string
	Concurrency  int
	Emit         EmitFunc
	Transport    http.RoundTripper
}

// ExtensionTransport is the pinned multi-slot upstream llama.cpp (b11146) transport used by
// closed_concurrency.v1, native_tools.v1, and total_observer_control.v1.
type ExtensionTransport struct {
	client       *adapters.LoopbackClient
	redactor     *redaction.Redactor
	config       map[string]any
	cases        map[string]map[string]any
	firstPrompt  string
	concurrency  int
	answerPolicy map[string]any
	scorer       *scoring.Context

	recordMu sync.RWMutex
	record   EmitFunc
}

func verifyExtensionConfig(cfg map[string]any) error {
	eng := asMap(cfg["engine"])
	cond := asMap(cfg["conditions"])
	if asString(eng["adapter"]) != adapters.LlamaCppAdapterID ||
		asString(eng["release"]) != adapters.LlamaCppBuild ||
		!asBool(eng["slots_debug"]) {
		return &evidence.PreflightError{Code: "extension_requires_pinned_upstream_debug_slots"}
	}
	if asString(cond["cache_policy"]) != "disabled" {
		return &evidence.PreflightError{Code: "extension_cache_protocol_not_qualified"}
	}
	startupArgs, _ := toStringSlice(eng["startup_args"])
	for _, a := range startupArgs {
		flagName, _, _ := strings.Cut(a, "=")
		if disallowedServerToolFlags[flagName] {
			return &evidence.PreflightError{Code: "extension_server_side_tools_not_allowed"}
		}
	}
	return nil
}

// NewExtensionTransport constructs a loopback-pinned multi-slot ExtensionTransport.
func NewExtensionTransport(cfg map[string]any, cases []map[string]any, opts TransportOptions) (*ExtensionTransport, error) {
	urlStr := asString(asMap(cfg["endpoint"])["url"])
	client, err := adapters.NewLoopbackClient(urlStr, adapters.LoopbackClientOptions{
		Secret:    opts.Secret,
		Transport: opts.Transport,
	})
	if err != nil {
		return nil, err
	}
	conc := opts.Concurrency
	if conc <= 0 {
		conc = 1
	}
	caseMap := make(map[string]map[string]any, len(cases))
	firstPrompt := ""
	for i, c := range cases {
		if i == 0 {
			firstPrompt = asString(c["prompt"])
		}
		caseMap[asString(c["case_id"])] = c
	}
	policy := opts.AnswerPolicy
	if policy == nil {
		policy = map[string]any{"strip_line_edges": true, "ignore_empty_lines": true}
	}
	sctx := scoring.NewContext()
	if len(cases) > 0 {
		if err := sctx.Prepare(cases); err != nil {
			_ = client.Close()
			return nil, err
		}
	}
	return &ExtensionTransport{
		client:       client,
		redactor:     redaction.NewRedactor(opts.Secret),
		config:       deepCopyMap(cfg),
		cases:        caseMap,
		firstPrompt:  firstPrompt,
		concurrency:  conc,
		answerPolicy: policy,
		scorer:       sctx,
		record:       opts.Emit,
	}, nil
}

// Concurrency returns the verified slot concurrency of this transport.
func (t *ExtensionTransport) Concurrency() int { return t.concurrency }

// Close releases idle HTTP connections.
func (t *ExtensionTransport) Close() error { return t.client.Close() }

// SetRecord replaces the event recording callback safely.
func (t *ExtensionTransport) SetRecord(emit EmitFunc) {
	t.recordMu.Lock()
	t.record = emit
	t.recordMu.Unlock()
}

func (t *ExtensionTransport) emit(kind string, data map[string]any) {
	t.recordMu.RLock()
	fn := t.record
	t.recordMu.RUnlock()
	if fn != nil {
		_ = fn(kind, data)
	}
}

func (t *ExtensionTransport) management(ctx context.Context, path string, body map[string]any) (any, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	method := http.MethodGet
	var encoded []byte
	if body != nil {
		method = http.MethodPost
		var err error
		encoded, err = canonicaljson.Marshal(body, canonicaljson.Options{})
		if err != nil {
			return nil, &evidence.PreflightError{Code: "management_unavailable"}
		}
	}
	req, err := t.client.NewRequest(reqCtx, method, path, encoded, nil)
	if err != nil {
		return nil, &evidence.PreflightError{Code: "management_unavailable"}
	}
	resp, err := t.client.Do(req)
	if err != nil {
		if ctx != nil && errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		return nil, &evidence.PreflightError{Code: "management_unavailable"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, &evidence.PreflightError{Code: "management_http_error"}
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil || !utf8.Valid(raw) {
		return nil, &evidence.PreflightError{Code: "management_unavailable"}
	}
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, &evidence.PreflightError{Code: "management_unavailable"}
	}
	return parsed, nil
}

// Slots queries /slots and verifies exact contiguous slot IDs [0..concurrency-1].
func (t *ExtensionTransport) Slots(ctx context.Context) ([]map[string]any, error) {
	raw, err := t.management(ctx, "/slots", nil)
	if err != nil {
		return nil, err
	}
	items, ok := anySlice(raw)
	if !ok || len(items) != t.concurrency {
		return nil, &evidence.PreflightError{Code: "extension_slot_identity_unverified"}
	}
	verified := make([]map[string]any, 0, len(items))
	for _, item := range items {
		row, okRow := item.(map[string]any)
		if !okRow || row == nil {
			return nil, &evidence.PreflightError{Code: "extension_slot_identity_unverified"}
		}
		if _, okID := strictInt64(row["id"]); !okID {
			return nil, &evidence.PreflightError{Code: "extension_slot_identity_unverified"}
		}
		if _, okProc := row["is_processing"].(bool); !okProc {
			return nil, &evidence.PreflightError{Code: "extension_slot_identity_unverified"}
		}
		verified = append(verified, row)
	}
	sort.Slice(verified, func(i, j int) bool {
		a, _ := strictInt64(verified[i]["id"])
		b, _ := strictInt64(verified[j]["id"])
		return a < b
	})
	for i, row := range verified {
		id, _ := strictInt64(row["id"])
		if id != int64(i) {
			return nil, &evidence.PreflightError{Code: "extension_slot_identity_unverified"}
		}
	}
	return verified, nil
}
