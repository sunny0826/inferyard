package extensions

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

var nativeToolCatalogue = map[string]string{
	"alpha": "北京",
	"beta":  "上海",
}

// ToolChatFunc dispatches one chat-completion turn during native tool execution.
type ToolChatFunc func(ctx context.Context, messages []any, tools []map[string]any) (map[string]any, error)

// NativeToolDefinitions returns a fresh copy of the frozen deterministic mock tool schemas,
// matching cli/src/inferyard/extensions/native_tools.py:TOOLS.
func NativeToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "add",
				"description": "Add two bounded integers",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"a": map[string]any{"type": "integer", "minimum": int64(-1_000_000), "maximum": int64(1_000_000)},
						"b": map[string]any{"type": "integer", "minimum": int64(-1_000_000), "maximum": int64(1_000_000)},
					},
					"required":             []string{"a", "b"},
					"additionalProperties": false,
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "lookup",
				"description": "Read a fixed fixture catalogue",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"key": map[string]any{"type": "string", "enum": []string{"alpha", "beta"}},
					},
					"required":             []string{"key"},
					"additionalProperties": false,
				},
			},
		},
	}
}

// CallMock executes an allowlisted deterministic mock function (`add` or `lookup`).
func CallMock(name string, args any) (any, error) {
	if name != "add" && name != "lookup" {
		return nil, evidence.NewEvidenceError("tool_not_allowlisted")
	}
	if err := validateNativeToolArgs(name, args, "tool.arguments"); err != nil {
		return nil, err
	}
	m := args.(map[string]any)
	if name == "add" {
		a, _ := strictInt64(m["a"])
		b, _ := strictInt64(m["b"])
		return a + b, nil
	}
	return nativeToolCatalogue[m["key"].(string)], nil
}

// ParseToolReply validates a chat completion reply and extracts (assistantMessage, finishReason).
func ParseToolReply(reply any) (map[string]any, string, error) {
	r, ok := reply.(map[string]any)
	if !ok || r == nil {
		return nil, "", evidence.NewEvidenceError("tool_invalid_choices")
	}
	choices, okChoices := anySlice(r["choices"])
	if !okChoices || len(choices) != 1 {
		return nil, "", evidence.NewEvidenceError("tool_invalid_choices")
	}
	choice, okChoice := choices[0].(map[string]any)
	if !okChoice || choice == nil {
		return nil, "", evidence.NewEvidenceError("tool_invalid_choices")
	}
	if idx, okIdx := strictInt64(choice["index"]); !okIdx || idx != 0 {
		return nil, "", evidence.NewEvidenceError("tool_invalid_choice_index")
	}
	msg, okMsg := choice["message"].(map[string]any)
	if !okMsg || msg == nil || msg["role"] != "assistant" {
		return nil, "", evidence.NewEvidenceError("tool_assistant_message_missing")
	}
	content := msg["content"]
	_, contentIsStr := content.(string)
	if content != nil && !contentIsStr {
		return nil, "", evidence.NewEvidenceError("tool_content_invalid")
	}
	calls := []any{}
	if rawCalls, hasCalls := msg["tool_calls"]; hasCalls {
		var okCalls bool
		calls, okCalls = anySlice(rawCalls)
		if !okCalls {
			return nil, "", evidence.NewEvidenceError("tool_calls_invalid")
		}
	}
	for _, rawCall := range calls {
		c, okC := rawCall.(map[string]any)
		if !okC || c == nil || asMap(c["function"]) == nil {
			return nil, "", evidence.NewEvidenceError("tool_call_shape_invalid")
		}
	}
	reason, _ := choice["finish_reason"].(string)
	if !((reason == "tool_calls" && len(calls) > 0) || (reason == "stop" && len(calls) == 0 && contentIsStr)) {
		return nil, "", evidence.NewEvidenceError("tool_finish_semantics_invalid")
	}
	if rawUsage := r["usage"]; rawUsage != nil {
		usage, okU := rawUsage.(map[string]any)
		if !okU {
			return nil, "", evidence.NewEvidenceError("tool_usage_invalid")
		}
		if _, okP := strictNonNegInt(usage["prompt_tokens"]); !okP {
			return nil, "", evidence.NewEvidenceError("tool_usage_invalid")
		}
		if _, okC := strictNonNegInt(usage["completion_tokens"]); !okC {
			return nil, "", evidence.NewEvidenceError("tool_usage_invalid")
		}
	}
	return msg, reason, nil
}

// ScoreToolCase deterministically scores one native_tools.v1 case row.
func ScoreToolCase(caseDoc, row map[string]any) (map[string]any, error) {
	expected := caseDoc["expected_arguments"]
	expectedTool := asString(caseDoc["expected_tool"])
	replies, okRep := anySlice(row["replies"])
	if !okRep {
		return nil, evidence.NewEvidenceError("tool_invalid_choices")
	}
	var calls []map[string]any
	var lastMsg map[string]any
	for _, rep := range replies {
		msg, _, err := ParseToolReply(rep)
		if err != nil {
			return nil, err
		}
		lastMsg = msg
		if rawCalls, exists := msg["tool_calls"]; exists {
			if sl, sOk := strictMapSlice(rawCalls); sOk {
				calls = append(calls, sl...)
			}
		}
	}
	selection := len(calls) == 1 && asString(asMap(calls[0]["function"])["name"]) == expectedTool
	arguments, execution := false, false
	if selection {
		fn := asMap(calls[0]["function"])
		if argStr, okStr := fn["arguments"].(string); okStr {
			if parsed, pErr := canonicaljson.ParseStrict([]byte(argStr)); pErr == nil {
				if _, mErr := CallMock(expectedTool, parsed); mErr == nil {
					arguments = canonicalEqual(parsed, expected)
					if callID, hasID := calls[0]["id"]; hasID {
						if expRes, rErr := CallMock(expectedTool, expected); rErr == nil {
							wantExec := []map[string]any{{
								"tool_call_id": callID,
								"name":         expectedTool,
								"arguments":    expected,
								"result":       expRes,
							}}
							execution = evidence.ValuesEqual(row["executions"], wantExec)
						}
					}
				}
			}
		}
	}
	final := row["state"] == "completed" && lastMsg != nil && lastMsg["content"] == caseDoc["expected_final"]
	return map[string]any{
		"selection":    selection,
		"arguments":    arguments,
		"execution":    execution,
		"final_answer": final,
		"all_pass":     selection && arguments && execution && final,
	}, nil
}

// RunToolCase executes one bounded multi-round native tool case using only allowlisted mock functions.
func RunToolCase(
	ctx context.Context,
	spec, caseDoc map[string]any,
	chat ToolChatFunc,
	emit EmitFunc,
) (map[string]any, error) {
	if err := validateNativeToolsSpec(spec); err != nil {
		return nil, err
	}
	cid := asString(caseDoc["case_id"])
	maxRounds, _ := strictPosInt(spec["max_rounds"])
	maxCalls, _ := strictPosInt(spec["max_calls"])
	timeoutSec, _ := strictFiniteFloat(spec["timeout_seconds"])

	messages := []any{map[string]any{"role": "user", "content": caseDoc["prompt"]}}
	replies := []any{}
	executions := []map[string]any{}
	ids := map[string]bool{}
	state := "failed"
	var errVal any
	tools := NativeToolDefinitions()

	caseCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec*float64(time.Second)))
	defer cancel()

	runErr := func() error {
		completed := false
		for round := int64(0); round < maxRounds; round++ {
			reply, err := chat(caseCtx, messages, tools)
			if err != nil {
				return err
			}
			if emit != nil {
				if eErr := emit("tool_response_received", map[string]any{"case_id": cid, "reply": reply}); eErr != nil {
					return eErr
				}
			}
			msg, reason, err := ParseToolReply(reply)
			if err != nil {
				return err
			}
			replies = append(replies, reply)
			if emit != nil {
				if eErr := emit("tool_reply", map[string]any{"case_id": cid, "reply": reply}); eErr != nil {
					return eErr
				}
			}
			messages = append(messages, msg)
			if reason == "stop" {
				completed = true
				break
			}
			calls, _ := strictMapSlice(msg["tool_calls"])
			for _, call := range calls {
				if int64(len(ids)) >= maxCalls {
					return evidence.NewEvidenceError("tool_call_budget_exceeded")
				}
				if call["type"] != "function" {
					return evidence.NewEvidenceError("tool_call_type_invalid")
				}
				key, okKey := call["id"].(string)
				fn := asMap(call["function"])
				if !okKey || key == "" || ids[key] || fn == nil {
					return evidence.NewEvidenceError("tool_call_identity_ambiguous")
				}
				ids[key] = true
				rawArgs, okArgs := fn["arguments"].(string)
				if !okArgs || len(rawArgs) > 4096 {
					return evidence.NewEvidenceError("tool_arguments_unbounded")
				}
				parsed, pErr := canonicaljson.ParseStrict([]byte(rawArgs))
				if pErr != nil {
					return evidence.NewEvidenceError("tool_arguments_invalid_json")
				}
				fnName := asString(fn["name"])
				val, mErr := CallMock(fnName, parsed)
				if mErr != nil {
					return mErr
				}
				rec := map[string]any{
					"tool_call_id": key,
					"name":         fnName,
					"arguments":    parsed,
					"result":       val,
				}
				executions = append(executions, rec)
				if emit != nil {
					evRec := deepCopyMap(rec)
					evRec["case_id"] = cid
					if eErr := emit("tool_execution", evRec); eErr != nil {
						return eErr
					}
				}
				valBytes, vErr := canonicaljson.MarshalCompact(val)
				if vErr != nil {
					return vErr
				}
				messages = append(messages, map[string]any{
					"role":         "tool",
					"tool_call_id": key,
					"content":      strings.TrimSpace(string(valBytes)),
				})
			}
		}
		if !completed {
			return evidence.NewEvidenceError("tool_round_budget_exceeded")
		}
		state = "completed"
		return nil
	}()

	if runErr != nil {
		switch {
		case errors.Is(ctx.Err(), context.Canceled) || (errors.Is(runErr, context.Canceled) && !errors.Is(caseCtx.Err(), context.DeadlineExceeded)):
			state = "cancelled"
			errVal = "tool_chain_cancelled"
		case errors.Is(runErr, context.DeadlineExceeded) || errors.Is(caseCtx.Err(), context.DeadlineExceeded):
			errVal = "tool_chain_timeout"
		default:
			var ev *evidence.EvidenceError
			var ce *evidence.ContractError
			if errors.As(runErr, &ev) || errors.As(runErr, &ce) {
				errVal = runErr.Error()
			} else {
				errVal = "tool_adapter_failure"
			}
		}
	}

	result := map[string]any{
		"case_id":    cid,
		"state":      state,
		"error":      errVal,
		"replies":    replies,
		"executions": executions,
	}
	checks, err := ScoreToolCase(caseDoc, result)
	if err != nil {
		return nil, err
	}
	result["checks"] = checks
	if emit != nil {
		if eErr := emit("tool_terminal", result); eErr != nil {
			return nil, eErr
		}
	}
	return result, nil
}

func canonicalEqual(a, b any) bool {
	ab, errA := canonicaljson.MarshalCompact(a)
	bb, errB := canonicaljson.MarshalCompact(b)
	return errA == nil && errB == nil && bytes.Equal(ab, bb)
}
