package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// FitInspectionTimeout is the bounded timeout for /v1/models, /props, /version, and /metrics.
	FitInspectionTimeout = 10 * time.Second
)

// FitClientOptions configures optional authentication, transport, clock, and DNS lookup hooks.
type FitClientOptions struct {
	APIKey     *string
	Transport  http.RoundTripper
	Clock      ClockFunc
	LookupHost func(ctx context.Context, host string) ([]string, error)
}

// FitClient is a bounded, local-only diagnostic transport for externally managed llama-cpp,
// mlx-lm, and vllm services, matching cli/src/inferyard/adapters/engine_fit.py:FitClient.
type FitClient struct {
	engine      string
	servedModel string
	client      *LoopbackClient
	clock       ClockFunc
}

// NewFitClient validates engine, servedModel, API key, and loopback origin before creating FitClient.
func NewFitClient(engine, origin, servedModel string, opts FitClientOptions) (*FitClient, error) {
	if engine == "ollama" {
		return nil, fitErr("ollama_service_idle_observation_unavailable")
	}
	if _, ok := fitRequiredMetrics[engine]; !ok {
		return nil, fitErr("unsupported_engine")
	}
	if strings.TrimSpace(servedModel) == "" {
		return nil, fitErr("invalid_served_model")
	}
	var secret string
	if opts.APIKey != nil {
		secret = *opts.APIKey
		if secret == "" || !fitValidASCIIPrintable(secret) {
			return nil, fitErr("invalid_api_key")
		}
	}
	resolved, _, _, err := ResolveLoopbackOrigin(origin, opts.LookupHost)
	if err != nil {
		return nil, fitErr("invalid_loopback_origin")
	}
	lc, err := NewLoopbackClient(resolved, LoopbackClientOptions{
		Secret:       secret,
		Transport:    opts.Transport,
		ExtraHeaders: map[string]string{"Accept-Encoding": "identity"},
		SkipResolve:  true,
	})
	if err != nil {
		return nil, fitErr("invalid_loopback_origin")
	}
	clock := opts.Clock
	if clock == nil {
		clock = MonotonicNS
	}
	return &FitClient{
		engine:      engine,
		servedModel: servedModel,
		client:      lc,
		clock:       clock,
	}, nil
}

func fitValidASCIIPrintable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 33 || s[i] > 126 {
			return false
		}
	}
	return true
}

// Origin returns the resolved numeric loopback origin URL pinned by this FitClient.
func (c *FitClient) Origin() string {
	if c == nil || c.client == nil {
		return ""
	}
	return c.client.Origin
}

// Close releases idle connections held by the underlying loopback HTTP transport.
func (c *FitClient) Close() error {
	if c == nil || c.client == nil {
		return nil
	}
	return c.client.Close()
}

func (c *FitClient) doBounded(
	ctx context.Context,
	method string,
	path string,
	timeout time.Duration,
	body []byte,
	headers map[string]string,
	handle func(reqCtx context.Context, resp *http.Response) error,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline := time.Now().Add(timeout)

	req, err := c.client.NewRequest(reqCtx, method, path, body, headers)
	if err != nil {
		return fitErr("http_transport_error")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return mapFitRequestError(ctx, reqCtx, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fitErr("http_status_error")
	}
	ce := resp.Header.Get("Content-Encoding")
	if resp.Uncompressed || (ce != "" && strings.ToLower(ce) != "identity") {
		return fitErr("unsupported_content_encoding")
	}
	if err := handle(reqCtx, resp); err != nil {
		return mapFitRequestError(ctx, reqCtx, err)
	}
	if time.Now().After(deadline) {
		return fitErr("request_timeout")
	}
	return nil
}

func mapFitRequestError(parentCtx, reqCtx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var fte *FitTransportError
	if errors.As(err, &fte) {
		return fte
	}
	if parentCtx != nil && parentCtx.Err() != nil {
		return parentCtx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) || (reqCtx != nil && errors.Is(reqCtx.Err(), context.DeadlineExceeded)) {
		return fitErr("request_timeout")
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fitErr("request_timeout")
	}
	return fitErr("http_transport_error")
}

func (c *FitClient) readText(ctx context.Context, path string, asJSON bool) (string, error) {
	accept := "text/plain; version=0.0.4"
	if asJSON {
		accept = "application/json"
	}
	var text string
	err := c.doBounded(ctx, http.MethodGet, path, FitInspectionTimeout, nil, map[string]string{"Accept": accept},
		func(reqCtx context.Context, resp *http.Response) error {
			raw, rErr := ReadBoundedBytes(reqCtx, resp.Body, MaxResponseBytes, fitErr("response_too_large"))
			if rErr != nil {
				return rErr
			}
			if !utf8.Valid(raw) {
				return fitErr("invalid_utf8")
			}
			text = string(raw)
			return nil
		},
	)
	if err != nil {
		return "", err
	}
	return text, nil
}

func (c *FitClient) readJSON(ctx context.Context, path string) (map[string]any, error) {
	text, err := c.readText(ctx, path, true)
	if err != nil {
		return nil, err
	}
	return ParseFitJSONBody(text)
}

// Inspect verifies /v1/models and the engine-specific version endpoint (/props or /version).
func (c *FitClient) Inspect(ctx context.Context) (map[string]any, error) {
	modelsDoc, err := c.readJSON(ctx, "/v1/models")
	if err != nil {
		return nil, err
	}
	models, ok := asSlice(modelsDoc["data"])
	if !ok {
		return nil, fitErr("invalid_models_response")
	}
	ids := make([]string, len(models))
	for i, item := range models {
		m, okM := asMap(item)
		if !okM {
			return nil, fitErr("invalid_models_response")
		}
		id, okID := m["id"].(string)
		if !okID {
			return nil, fitErr("invalid_models_response")
		}
		ids[i] = id
	}
	if len(ids) != 1 || ids[0] != c.servedModel {
		return nil, fitErr("served_model_unverified")
	}
	if _, isCommon := fitCommonMetrics[c.engine]; isCommon {
		path := "/version"
		if c.engine == "llama-cpp" {
			path = "/props"
		}
		payload, err := c.readJSON(ctx, path)
		if err != nil {
			return nil, err
		}
		return fitCommonService(c.engine, payload, c.servedModel)
	}
	verDoc, err := c.readJSON(ctx, "/version")
	if err != nil {
		return nil, err
	}
	ver, okV := verDoc["version"].(string)
	if !okV || !semverRe.MatchString(ver) {
		return nil, fitErr("engine_version_unverified")
	}
	return map[string]any{
		"engine":         c.engine,
		"version":        ver,
		"served_model":   c.servedModel,
		"version_source": "/version",
	}, nil
}

// Idle reads /metrics and parses engine-specific Prometheus idle gauges.
func (c *FitClient) Idle(ctx context.Context) (map[string]any, error) {
	text, err := c.readText(ctx, "/metrics", false)
	if err != nil {
		return nil, err
	}
	return ParseFitIdleMetrics(c.engine, text)
}

// Complete sends a streaming SSE chat completion request and returns client timing, text,
// finish_reason, and endpoint-reported usage fields.
func (c *FitClient) Complete(
	ctx context.Context,
	prompt string,
	maxTokens int,
	timeoutSeconds float64,
) (map[string]any, error) {
	if strings.TrimSpace(prompt) == "" {
		return nil, fitErr("invalid_prompt")
	}
	if maxTokens < 1 {
		return nil, fitErr("invalid_max_tokens")
	}
	if math.IsNaN(timeoutSeconds) || math.IsInf(timeoutSeconds, 0) || timeoutSeconds <= 0 {
		return nil, fitErr("invalid_timeout")
	}
	payload := map[string]any{
		"model":          c.servedModel,
		"messages":       []map[string]any{{"role": "user", "content": prompt}},
		"max_tokens":     maxTokens,
		"temperature":    0,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fitErr("http_transport_error")
	}
	state := newFitStreamState(c.clock)
	timeout := durationFromSeconds(timeoutSeconds)
	err = c.doBounded(ctx, http.MethodPost, "/v1/chat/completions", timeout, body,
		map[string]string{"Accept": "text/event-stream"},
		func(reqCtx context.Context, resp *http.Response) error {
			ct := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
			if ct != "text/event-stream" {
				return fitErr("invalid_sse_content_type")
			}
			decoder := NewSSEDecoder(SSEDecoderOptions{
				MaxBufferBytes:     MaxResponseBytes,
				ErrorFactory:       fitErr,
				TooLargeReason:     "response_too_large",
				IncompleteReason:   "incomplete_sse_event",
				InvalidFieldReason: "invalid_sse_field",
				AllowedPrefixes:    []string{":", "event:", "id:", "retry:"},
				UTF8Reason:         "invalid_utf8",
			})
			received := 0
			buf := make([]byte, 32*1024)
			for {
				if err := reqCtx.Err(); err != nil {
					return err
				}
				n, rErr := resp.Body.Read(buf)
				if n > 0 {
					received += n
					if received > MaxResponseBytes {
						return fitErr("response_too_large")
					}
					events, fErr := decoder.Feed(buf[:n])
					if fErr != nil {
						return fErr
					}
					for _, ev := range events {
						if aErr := state.accept(ev); aErr != nil {
							return aErr
						}
					}
				}
				if rErr == io.EOF {
					break
				}
				if rErr != nil {
					return rErr
				}
			}
			return decoder.Finish()
		},
	)
	if err != nil {
		return nil, err
	}
	return state.result()
}
