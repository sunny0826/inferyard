package extensions

import (
	"sort"
	"strings"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const maxToolStreamBytes = 1024 * 1024

// ToolStream assembles OpenAI-compatible SSE tool-call deltas into a validated chat completion reply,
// matching cli/src/inferyard/extensions/native_tool_stream.py:ToolStream.
type ToolStream struct {
	calls     map[int]map[string]any
	content   []string
	reason    string
	hasReason bool
	usage     any
	hasUsage  bool
	done      bool
	bytes     int
}

// NewToolStream constructs an empty ToolStream accumulator.
func NewToolStream() *ToolStream {
	return &ToolStream{
		calls: map[int]map[string]any{},
	}
}

// Feed ingests one decoded SSE data payload (JSON chunk or "[DONE]").
func (t *ToolStream) Feed(data string) error {
	if t.done {
		return evidence.NewEvidenceError("tool_stream_after_done")
	}
	t.bytes += len(data)
	if t.bytes > maxToolStreamBytes {
		return evidence.NewEvidenceError("tool_stream_budget_exceeded")
	}
	if data == "[DONE]" {
		if !t.hasReason {
			return evidence.NewEvidenceError("tool_stream_done_without_finish")
		}
		t.done = true
		return nil
	}
	parsed, err := canonicaljson.ParseStrict([]byte(data))
	if err != nil {
		return &evidence.ContractError{Field: "tool_stream", Reason: "invalid JSON"}
	}
	event, ok := parsed.(map[string]any)
	if !ok || event == nil {
		return evidence.NewEvidenceError("tool_stream_event_invalid")
	}
	if rawUsage, exists := event["usage"]; exists && rawUsage != nil {
		if t.hasUsage {
			return evidence.NewEvidenceError("tool_stream_duplicate_usage")
		}
		t.usage = rawUsage
		t.hasUsage = true
	}
	choices, okChoices := anySlice(event["choices"])
	if !okChoices || len(choices) > 1 {
		return evidence.NewEvidenceError("tool_stream_choices_invalid")
	}
	if len(choices) == 0 {
		return nil
	}
	choice, okChoice := choices[0].(map[string]any)
	if !okChoice || choice == nil {
		return evidence.NewEvidenceError("tool_stream_choice_invalid")
	}
	if idx, okIdx := strictInt64(choice["index"]); !okIdx || idx != 0 {
		return evidence.NewEvidenceError("tool_stream_choice_invalid")
	}
	delta, okDelta := choice["delta"].(map[string]any)
	if !okDelta || delta == nil {
		return evidence.NewEvidenceError("tool_stream_delta_invalid")
	}
	if t.hasReason && (isNonEmptyDeltaField(delta["content"]) || isNonEmptyDeltaField(delta["tool_calls"])) {
		return evidence.NewEvidenceError("tool_stream_content_after_finish")
	}
	if rawContent, exists := delta["content"]; exists && rawContent != nil {
		s, okStr := rawContent.(string)
		if !okStr {
			return evidence.NewEvidenceError("tool_stream_content_invalid")
		}
		t.content = append(t.content, s)
	}
	if err := t.feedToolCallChunks(delta); err != nil {
		return err
	}
	if rawFin, exists := choice["finish_reason"]; exists && rawFin != nil {
		fin, okFin := rawFin.(string)
		if t.hasReason || !okFin || (fin != "stop" && fin != "tool_calls") {
			return evidence.NewEvidenceError("tool_stream_finish_invalid")
		}
		t.reason = fin
		t.hasReason = true
	}
	return nil
}

func (t *ToolStream) feedToolCallChunks(delta map[string]any) error {
	rawChunks, exists := delta["tool_calls"]
	if !exists {
		return nil
	}
	chunks, ok := anySlice(rawChunks)
	if !ok {
		return evidence.NewEvidenceError("tool_stream_calls_invalid")
	}
	for _, rawChunk := range chunks {
		chunk, okC := rawChunk.(map[string]any)
		if !okC || chunk == nil {
			return evidence.NewEvidenceError("tool_stream_index_invalid")
		}
		idx64, okIdx := strictNonNegInt(chunk["index"])
		if !okIdx || idx64 > 7 {
			return evidence.NewEvidenceError("tool_stream_index_invalid")
		}
		idx := int(idx64)
		row, found := t.calls[idx]
		if !found {
			row = map[string]any{
				"id":       "",
				"type":     "function",
				"function": map[string]any{"name": "", "arguments": ""},
			}
			t.calls[idx] = row
		}
		if rawType, hasType := chunk["type"]; hasType && rawType != "function" {
			return evidence.NewEvidenceError("tool_stream_call_type_invalid")
		}
		fn := map[string]any{}
		if rawFn, hasFn := chunk["function"]; hasFn {
			var okFn bool
			fn, okFn = rawFn.(map[string]any)
			if !okFn || fn == nil {
				return evidence.NewEvidenceError("tool_stream_function_invalid")
			}
		}
		rowFn := row["function"].(map[string]any)
		for _, item := range []struct {
			target map[string]any
			key    string
			val    any
		}{
			{row, "id", chunk["id"]},
			{rowFn, "name", fn["name"]},
			{rowFn, "arguments", fn["arguments"]},
		} {
			if item.val != nil {
				s, okS := item.val.(string)
				if !okS {
					return evidence.NewEvidenceError("tool_stream_fragment_invalid")
				}
				item.target[item.key] = item.target[item.key].(string) + s
			}
		}
	}
	return nil
}

// Finish validates stream completeness and returns the reconstructed chat completion response.
func (t *ToolStream) Finish() (map[string]any, error) {
	if !t.done {
		return nil, evidence.NewEvidenceError("tool_stream_incomplete")
	}
	indices := make([]int, 0, len(t.calls))
	for idx := range t.calls {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	for i, idx := range indices {
		if idx != i {
			return nil, evidence.NewEvidenceError("tool_stream_incomplete")
		}
	}
	var contentVal any
	if len(t.content) > 0 {
		contentVal = strings.Join(t.content, "")
	}
	msg := map[string]any{
		"role":    "assistant",
		"content": contentVal,
	}
	if len(indices) > 0 {
		calls := make([]any, len(indices))
		for i, idx := range indices {
			calls[i] = t.calls[idx]
		}
		msg["tool_calls"] = calls
	}
	res := map[string]any{
		"choices": []any{
			map[string]any{
				"index":         int64(0),
				"finish_reason": t.reason,
				"message":       msg,
			},
		},
	}
	if t.hasUsage {
		res["usage"] = t.usage
	}
	if _, _, err := ParseToolReply(res); err != nil {
		return nil, err
	}
	return res, nil
}

func isNonEmptyDeltaField(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return len(x) > 0
	case []any:
		return len(x) > 0
	case []map[string]any:
		return len(x) > 0
	default:
		return true
	}
}
