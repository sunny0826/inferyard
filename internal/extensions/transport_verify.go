package extensions

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"inferyard/internal/adapters"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

// Verify runs pinned upstream build, multi-slot /props, template, startup arg, and idle verification.
func (t *ExtensionTransport) Verify(ctx context.Context, tools bool) (map[string]any, error) {
	if err := verifyExtensionConfig(t.config); err != nil {
		return nil, err
	}
	props, err := t.verifyProps(ctx)
	if err != nil {
		return nil, err
	}
	totalSlots, okTS := strictInt64(props["total_slots"])
	if props["build_info"] != adapters.LlamaCppBuild || !okTS || totalSlots != int64(t.concurrency) || props["endpoint_slots"] != true {
		return nil, &evidence.PreflightError{Code: "extension_properties_unverified"}
	}
	if tools && asMap(props["chat_template_caps"])["supports_tool_calls"] != true {
		return nil, &evidence.PreflightError{Code: "extension_native_tools_capability_unverified"}
	}
	tmplRaw, err := t.management(ctx, "/apply-template", map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "模板核验"}},
	})
	if err != nil {
		return nil, err
	}
	if tmpl := asMap(tmplRaw); tmpl == nil || !isStringValue(tmpl["prompt"]) {
		return nil, &evidence.PreflightError{Code: "extension_template_unavailable"}
	}
	slots, err := t.Slots(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range slots {
		if asBool(s["is_processing"]) {
			return nil, &evidence.PreflightError{Code: "extension_slots_busy"}
		}
	}
	t.emit("capability", map[string]any{"props": props, "slots": slots})
	return props, nil
}

func (t *ExtensionTransport) verifyProps(ctx context.Context) (map[string]any, error) {
	raw, err := t.management(ctx, "/props", nil)
	if err != nil {
		return nil, err
	}
	props := asMap(raw)
	if props == nil || props["build_info"] != adapters.LlamaCppBuild {
		return nil, &evidence.PreflightError{Code: "unsupported_engine_build"}
	}
	cond := asMap(t.config["conditions"])
	model := asMap(t.config["model"])
	eng := asMap(t.config["engine"])
	gen := asMap(t.config["generation"])
	defGen := asMap(props["default_generation_settings"])
	totalSlots, okTS := strictInt64(props["total_slots"])
	nCtx, okCtx := strictInt64(defGen["n_ctx"])
	expCtx, _ := strictInt64(cond["context_size"])
	if !okTS || totalSlots != int64(t.concurrency) || !okCtx || nCtx != expCtx || props["model_path"] != model["local_path"] {
		return nil, &evidence.PreflightError{Code: "service_properties_mismatch"}
	}
	if !adapters.MatchesTemplate(model, props, nil) {
		return nil, &evidence.PreflightError{Code: "service_template_mismatch"}
	}
	startupArgs, _ := toStringSlice(eng["startup_args"])
	if err := adapters.CheckGPUOffload(asString(eng["backend"]), cliOptionValue(startupArgs, "-ngl", "--gpu-layers", "--n-gpu-layers")); err != nil {
		return nil, err
	}
	threads, _ := strictInt64(cond["threads"])
	threadsBatch, _ := strictInt64(cond["threads_batch"])
	for _, chk := range []struct {
		actual   *string
		expected string
	}{
		{cliOptionValue(startupArgs, "-t", "--threads"), strconv.FormatInt(threads, 10)},
		{cliOptionValue(startupArgs, "-tb", "--threads-batch"), strconv.FormatInt(threadsBatch, 10)},
		{cliOptionValue(startupArgs, "--reasoning"), asString(gen["reasoning_mode"])},
	} {
		if chk.actual == nil || *chk.actual != chk.expected {
			return nil, &evidence.PreflightError{Code: "required_startup_option_unverified"}
		}
	}
	if !evidence.DisabledStartup(startupArgs) {
		return nil, &evidence.PreflightError{Code: "cache_policy_unverified"}
	}
	return props, nil
}

// WaitIdle polls /slots every 50ms until slot reports is_processing == false or timeout elapses.
func (t *ExtensionTransport) WaitIdle(ctx context.Context, slot int, timeout time.Duration) (bool, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		slots, err := t.Slots(ctx)
		if err != nil {
			return false, err
		}
		if slot >= 0 && slot < len(slots) && !asBool(slots[slot]["is_processing"]) {
			return true, nil
		}
		if err := sleepWithContext(ctx, 50*time.Millisecond); err != nil {
			return false, err
		}
	}
	return false, nil
}

// ProbeCancellation verifies slot 0 observes busy on an active stream and drains idle after cancel.
func (t *ExtensionTransport) ProbeCancellation(ctx context.Context) error {
	body := adapters.PrismRequestBody(t.config, t.firstPrompt, true)
	body["id_slot"] = int64(0)
	encoded, err := canonicaljson.Marshal(body, canonicaljson.Options{})
	if err != nil {
		return evidence.NewEvidenceError("extension_cancel_probe_http_error")
	}

	holdCtx, cancelHold := context.WithCancel(ctx)
	holdErrCh := make(chan error, 1)
	go func() {
		req, rErr := t.client.NewRequest(holdCtx, http.MethodPost, "/v1/chat/completions", encoded, nil)
		if rErr != nil {
			holdErrCh <- rErr
			return
		}
		resp, dErr := t.client.Do(req)
		if dErr != nil {
			holdErrCh <- dErr
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			holdErrCh <- evidence.NewEvidenceError("extension_cancel_probe_http_error")
			return
		}
		_ = sleepWithContext(holdCtx, 3*time.Second)
		holdErrCh <- nil
	}()

	busy := false
	probeDeadline := time.Now().Add(3 * time.Second)
	var holdErr error
	holdDone := false
	for time.Now().Before(probeDeadline) {
		select {
		case holdErr = <-holdErrCh:
			holdDone = true
		default:
		}
		if holdDone {
			break
		}
		slots, sErr := t.Slots(ctx)
		if sErr != nil {
			cancelHold()
			<-holdErrCh
			return sErr
		}
		if len(slots) > 0 && asBool(slots[0]["is_processing"]) {
			busy = true
			break
		}
		if err := sleepWithContext(ctx, 10*time.Millisecond); err != nil {
			cancelHold()
			<-holdErrCh
			return err
		}
	}
	cancelHold()
	if !holdDone {
		holdErr = <-holdErrCh
	}
	if holdErr != nil && evidence.IsEvidenceCode(holdErr, "extension_cancel_probe_http_error") {
		return holdErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	idle, err := t.WaitIdle(ctx, 0, 5*time.Second)
	if err != nil {
		return err
	}
	t.emit("cancellation_probe", map[string]any{
		"slot_id":           int64(0),
		"busy_observed":     busy,
		"idle_after_cancel": idle,
	})
	if !busy || !idle {
		return &evidence.PreflightError{Code: "extension_cancellation_capability_unverified"}
	}
	return nil
}

func cliOptionValue(args []string, names ...string) *string {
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

func isStringValue(v any) bool {
	_, ok := v.(string)
	return ok
}
