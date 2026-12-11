package extensions

import (
	"context"
	"io"
	"net/http"
	"time"
	"unicode/utf8"

	"inferyard/internal/adapters"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

// Completion executes a streaming or non-streaming /v1/chat/completions call pinned to slot.
func (t *ExtensionTransport) Completion(
	ctx context.Context,
	messages []any,
	slot int,
	tools []map[string]any,
	stream bool,
) (map[string]any, error) {
	body := adapters.PrismRequestBody(t.config, "", stream)
	body["messages"] = messages
	body["id_slot"] = int64(slot)
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = "auto"
		body["parallel_tool_calls"] = false
		body["parse_tool_calls"] = true
	}
	timeoutSec, _ := strictFiniteFloat(asMap(t.config["execution"])["timeout_seconds"])
	if timeoutSec <= 0 {
		timeoutSec = 180
	}
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec*float64(time.Second)))
	defer cancel()

	var expectedTokens int64
	if len(tools) > 0 {
		var err error
		expectedTokens, err = t.toolInputTokens(reqCtx, body)
		if err != nil {
			return nil, err
		}
	}
	var reply map[string]any
	var err error
	if stream {
		reply, err = t.streamCompletion(reqCtx, body)
	} else {
		reply, err = t.ordinaryCompletion(reqCtx, body)
	}
	if err != nil {
		return nil, err
	}
	if len(tools) > 0 {
		if err := t.verifyToolParameters(reqCtx, expectedTokens, reply, slot); err != nil {
			return nil, err
		}
	}
	return reply, nil
}

func (t *ExtensionTransport) streamCompletion(ctx context.Context, body map[string]any) (map[string]any, error) {
	encoded, err := canonicaljson.Marshal(body, canonicaljson.Options{})
	if err != nil {
		return nil, evidence.NewEvidenceError("extension_transport_failure")
	}
	req, err := t.client.NewRequest(ctx, http.MethodPost, "/v1/chat/completions", encoded, nil)
	if err != nil {
		return nil, evidence.NewEvidenceError("extension_transport_failure")
	}
	resp, err := t.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, evidence.NewEvidenceError("extension_transport_failure")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, evidence.NewEvidenceError("extension_completion_http_error")
	}
	decoder := adapters.NewSSEDecoder(adapters.SSEDecoderOptions{})
	protocol := NewToolStream()
	buf := make([]byte, 32*1024)
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			events, fErr := decoder.Feed(buf[:n])
			if fErr != nil {
				return nil, fErr
			}
			for _, data := range events {
				if pErr := protocol.Feed(data); pErr != nil {
					return nil, pErr
				}
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, evidence.NewEvidenceError("extension_transport_failure")
		}
	}
	if err := decoder.Finish(); err != nil {
		return nil, err
	}
	return protocol.Finish()
}

func (t *ExtensionTransport) ordinaryCompletion(ctx context.Context, body map[string]any) (map[string]any, error) {
	encoded, err := canonicaljson.Marshal(body, canonicaljson.Options{})
	if err != nil {
		return nil, evidence.NewEvidenceError("extension_transport_failure")
	}
	req, err := t.client.NewRequest(ctx, http.MethodPost, "/v1/chat/completions", encoded, nil)
	if err != nil {
		return nil, evidence.NewEvidenceError("extension_transport_failure")
	}
	resp, err := t.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, evidence.NewEvidenceError("extension_transport_failure")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, evidence.NewEvidenceError("extension_completion_http_or_size_error")
	}
	raw, err := adapters.ReadBoundedBytes(
		ctx,
		resp.Body,
		maxExtensionCompletionBytes,
		evidence.NewEvidenceError("extension_completion_http_or_size_error"),
	)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(raw) {
		return nil, evidence.NewEvidenceError("extension_transport_failure")
	}
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, &evidence.ContractError{Field: "completion", Reason: "invalid JSON"}
	}
	obj := asMap(parsed)
	if obj == nil {
		return nil, evidence.NewEvidenceError("tool_invalid_choices")
	}
	return obj, nil
}

// Infer executes one case on slot, verifying prompt token budget, effective slot parameters, and scoring.
func (t *ExtensionTransport) Infer(ctx context.Context, caseID string, slot int) (map[string]any, error) {
	caseDoc, ok := t.cases[caseID]
	if !ok {
		return nil, evidence.NewEvidenceError("extension_case_absent_from_reviewed_bundle")
	}
	prompt := asString(caseDoc["prompt"])
	inTokens, err := t.tokenBudget(ctx, prompt)
	if err != nil {
		return nil, err
	}
	reply, err := t.Completion(ctx, []any{map[string]any{"role": "user", "content": prompt}}, slot, nil, false)
	if err != nil {
		return nil, err
	}
	msg, reason, err := ParseToolReply(reply)
	if err != nil {
		return nil, err
	}
	if reason != "stop" {
		return nil, evidence.NewEvidenceError("extension_answer_finish_invalid")
	}
	usage := asMap(reply["usage"])
	if pTok, okP := strictInt64(usage["prompt_tokens"]); !okP || pTok != inTokens {
		return nil, &evidence.PreflightError{Code: "extension_template_count_mismatch"}
	}
	params, err := t.verifySlotParameters(ctx, slot)
	if err != nil {
		return nil, err
	}
	answer := asString(msg["content"])
	redacted := t.redactor.Text(answer)
	var quality any
	if answer == redacted {
		scored, sErr := t.scorer.Score(caseID, answer, t.answerPolicy, scoring.ScorerVersion, "stop")
		if sErr != nil {
			return nil, sErr
		}
		quality = asString(scored["quality_state"]) == "pass"
	}
	t.emit("effective_parameters", map[string]any{
		"case_id": caseID,
		"slot_id": int64(slot),
		"params":  params,
		"usage":   usage,
	})
	return map[string]any{
		"state":             "completed",
		"protocol_complete": true,
		"quality_pass":      quality,
		"answer":            redacted,
		"usage":             usage,
	}, nil
}

func (t *ExtensionTransport) tokenBudget(ctx context.Context, prompt string) (int64, error) {
	body := adapters.PrismRequestBody(t.config, prompt, false)
	tmplRaw, err := t.management(ctx, "/apply-template", map[string]any{
		"messages":              body["messages"],
		"add_generation_prompt": true,
		"chat_template_kwargs":  body["chat_template_kwargs"],
	})
	if err != nil {
		return 0, err
	}
	rendered, ok := asMap(tmplRaw)["prompt"].(string)
	if !ok {
		return 0, &evidence.PreflightError{Code: "template_render_unverified"}
	}
	tokRaw, err := t.management(ctx, "/tokenize", map[string]any{
		"content":       rendered,
		"add_special":   true,
		"parse_special": true,
	})
	if err != nil {
		return 0, err
	}
	ids, okIDs := anySlice(asMap(tokRaw)["tokens"])
	if !okIDs {
		return 0, &evidence.PreflightError{Code: "token_count_unverified"}
	}
	for _, id := range ids {
		if _, okN := strictNonNegInt(id); !okN {
			return 0, &evidence.PreflightError{Code: "token_count_unverified"}
		}
	}
	maxTok, _ := strictInt64(asMap(t.config["generation"])["max_tokens"])
	ctxSize, _ := strictInt64(asMap(t.config["conditions"])["context_size"])
	if int64(len(ids))+maxTok > ctxSize {
		return 0, &evidence.PreflightError{Code: "context_budget_exceeded"}
	}
	return int64(len(ids)), nil
}

func (t *ExtensionTransport) toolInputTokens(ctx context.Context, body map[string]any) (int64, error) {
	tmplRaw, err := t.management(ctx, "/apply-template", map[string]any{
		"messages":              body["messages"],
		"tools":                 body["tools"],
		"add_generation_prompt": true,
		"chat_template_kwargs":  body["chat_template_kwargs"],
	})
	if err != nil {
		return 0, err
	}
	rendered, ok := asMap(tmplRaw)["prompt"].(string)
	if !ok {
		return 0, &evidence.PreflightError{Code: "extension_tool_template_unverified"}
	}
	tokRaw, err := t.management(ctx, "/tokenize", map[string]any{
		"content":       rendered,
		"add_special":   true,
		"parse_special": true,
	})
	if err != nil {
		return 0, err
	}
	ids, okIDs := anySlice(asMap(tokRaw)["tokens"])
	if !okIDs {
		return 0, &evidence.PreflightError{Code: "extension_tool_tokens_unverified"}
	}
	for _, id := range ids {
		if _, okN := strictNonNegInt(id); !okN {
			return 0, &evidence.PreflightError{Code: "extension_tool_tokens_unverified"}
		}
	}
	maxTok, _ := strictInt64(asMap(t.config["generation"])["max_tokens"])
	ctxSize, _ := strictInt64(asMap(t.config["conditions"])["context_size"])
	if int64(len(ids))+maxTok > ctxSize {
		return 0, &evidence.PreflightError{Code: "extension_tool_context_budget_exceeded"}
	}
	return int64(len(ids)), nil
}

func (t *ExtensionTransport) verifyToolParameters(ctx context.Context, expectedTokens int64, reply map[string]any, slot int) error {
	usage := asMap(reply["usage"])
	if pTok, ok := strictInt64(usage["prompt_tokens"]); !ok || pTok != expectedTokens {
		return &evidence.PreflightError{Code: "extension_tool_template_count_mismatch"}
	}
	params, err := t.verifySlotParameters(ctx, slot)
	if err != nil {
		return err
	}
	t.emit("tool_effective_parameters", map[string]any{
		"slot_id":      int64(slot),
		"params":       params,
		"usage":        reply["usage"],
		"input_tokens": expectedTokens,
	})
	return nil
}

func (t *ExtensionTransport) verifySlotParameters(ctx context.Context, slot int) (map[string]any, error) {
	slots, err := t.Slots(ctx)
	if err != nil {
		return nil, err
	}
	params := asMap(slots[slot]["params"])
	if params == nil {
		params = map[string]any{}
	}
	gen := asMap(t.config["generation"])
	if _, err := adapters.VerifyNumericParams(params, gen, adapters.GenerationNumericKeys, "extension_effective_parameter_unverified"); err != nil {
		return nil, err
	}
	nPred, okNP := strictInt64(params["n_predict"])
	maxTok, okMT := strictInt64(gen["max_tokens"])
	if !okNP || !okMT || nPred != maxTok || !evidence.ValuesEqual(params["stop"], gen["stop"]) {
		return nil, &evidence.PreflightError{Code: "extension_output_parameters_unverified"}
	}
	return params, nil
}
