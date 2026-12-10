package evidence

import (
	"strings"

	"inferyard/internal/contracts/canonicaljson"
)

func (d *GenerationDecoder) checkIDs(payload map[string]any) error {
	if d.openAI {
		return nil
	}
	if payload["lab_request_id"] != d.requestID || payload["lab_server_instance_id"] != d.instanceID {
		return &LabProtocolError{Reason: "lab_generation_id"}
	}
	return nil
}

func (d *GenerationDecoder) dispatchFrame(observedNS int64) error {
	lines := d.frameData
	d.frameData = nil
	d.frameBytes = 0
	if len(lines) == 0 {
		return nil
	}
	payload := strings.Join(lines, "\n")
	if d.seenDone {
		return &LabProtocolError{Reason: "lab_generation_done"}
	}
	if payload == "[DONE]" {
		d.seenDone = true
		t := observedNS
		d.tTerminal = &t
		return nil
	}
	parsed, err := canonicaljson.ParseStrict([]byte(payload))
	if err != nil {
		return &LabProtocolError{Reason: "lab_generation_json"}
	}
	chunk, ok := asMap(parsed)
	if !ok {
		return &LabProtocolError{Reason: "lab_generation_json"}
	}
	if chunk["error"] != nil {
		return &LabProtocolError{Reason: "lab_generation_error_frame"}
	}
	if err := d.checkIDs(chunk); err != nil {
		return err
	}
	choices, ok := asSlice(chunk["choices"])
	if !ok || len(choices) > 1 {
		return &LabProtocolError{Reason: "lab_generation_choices"}
	}
	if len(choices) == 1 {
		choice, ok := asMap(choices[0])
		if !ok {
			return &LabProtocolError{Reason: "lab_generation_choices"}
		}
		if err := d.acceptChunkChoice(choice, observedNS); err != nil {
			return err
		}
	}
	if chunk["usage"] != nil {
		u, ok := asMap(chunk["usage"])
		if !ok {
			return &LabProtocolError{Reason: "lab_generation_usage"}
		}
		if err := d.mergeUsage(u); err != nil {
			return err
		}
	}
	return nil
}

func (d *GenerationDecoder) acceptChunkChoice(choice map[string]any, observedNS int64) error {
	if idx, ok := asInt64(choice["index"]); !ok || idx != 0 {
		return &LabProtocolError{Reason: "lab_generation_choices"}
	}
	if rawDelta := choice["delta"]; rawDelta != nil {
		delta, ok := asMap(rawDelta)
		if !ok {
			return &LabProtocolError{Reason: "lab_generation_delta"}
		}
		reasoningVal := delta["reasoning"]
		if d.openAI && reasoningVal == nil {
			if rc, hasRC := delta["reasoning_content"]; hasRC {
				reasoningVal = rc
			}
		}
		if err := d.acceptText(delta["content"], observedNS, true); err != nil {
			return err
		}
		if err := d.acceptText(reasoningVal, observedNS, false); err != nil {
			return err
		}
	}
	if rawFinish := choice["finish_reason"]; rawFinish != nil {
		fr, _ := rawFinish.(string)
		if (fr != "stop" && fr != "length") || d.finishReason != "" {
			return &LabProtocolError{Reason: "lab_generation_finish_reason"}
		}
		d.finishReason = fr
	}
	return nil
}

func (d *GenerationDecoder) acceptText(val any, observedNS int64, isContent bool) error {
	if val == nil {
		return nil
	}
	s, ok := val.(string)
	if !ok {
		return &LabProtocolError{Reason: "lab_generation_delta"}
	}
	if s != "" && d.finishReason != "" {
		return &LabProtocolError{Reason: "lab_generation_finish_reason"}
	}
	if isContent {
		d.content.WriteString(s)
	} else {
		d.reasoning.WriteString(s)
	}
	if strings.TrimSpace(s) != "" {
		if d.tFirstContent == nil {
			t := observedNS
			d.tFirstContent = &t
		}
		if isContent && d.tFirstAnswer == nil {
			t := observedNS
			d.tFirstAnswer = &t
		}
	}
	return nil
}

func (d *GenerationDecoder) acceptMessage(msg map[string]any, observedNS int64) error {
	contentRaw := msg["content"]
	reasoningRaw := msg["reasoning"]
	if d.openAI && reasoningRaw == nil {
		if rc, hasRC := msg["reasoning_content"]; hasRC {
			reasoningRaw = rc
		}
	}
	var content, reasoning string
	if contentRaw != nil {
		s, ok := contentRaw.(string)
		if !ok {
			return &LabProtocolError{Reason: "lab_generation_delta"}
		}
		content = s
	}
	if reasoningRaw != nil {
		s, ok := reasoningRaw.(string)
		if !ok {
			return &LabProtocolError{Reason: "lab_generation_delta"}
		}
		reasoning = s
	}
	d.content.WriteString(content)
	d.reasoning.WriteString(reasoning)
	if strings.TrimSpace(content) != "" || strings.TrimSpace(reasoning) != "" {
		t := observedNS
		d.tFirstContent = &t
	}
	if strings.TrimSpace(content) != "" {
		t := observedNS
		d.tFirstAnswer = &t
	}
	return nil
}

func (d *GenerationDecoder) mergeCounter(src map[string]any, key string) error {
	raw, exists := src[key]
	if !exists || raw == nil {
		return nil
	}
	v, ok := asNonNegInt(raw)
	if !ok {
		return &LabProtocolError{Reason: "lab_generation_usage"}
	}
	if prev, seen := d.usage[key]; seen && prev != v {
		return &LabProtocolError{Reason: "lab_generation_usage"}
	}
	d.usage[key] = v
	return nil
}

func (d *GenerationDecoder) mergeUsage(u map[string]any) error {
	for _, k := range []string{"prompt_tokens", "completion_tokens", "total_tokens"} {
		if err := d.mergeCounter(u, k); err != nil {
			return err
		}
	}
	for _, pair := range [][2]string{{"prompt_tokens_details", "cached_tokens"}, {"completion_tokens_details", "reasoning_tokens"}} {
		if sub := u[pair[0]]; sub != nil {
			m, ok := asMap(sub)
			if !ok {
				return &LabProtocolError{Reason: "lab_generation_usage"}
			}
			if err := d.mergeCounter(m, pair[1]); err != nil {
				return err
			}
		}
	}
	p, hasP := d.usage["prompt_tokens"]
	c, hasC := d.usage["completion_tokens"]
	ca, hasCa := d.usage["cached_tokens"]
	r, hasR := d.usage["reasoning_tokens"]
	tot, hasTot := d.usage["total_tokens"]
	if (hasCa && hasP && ca > p) || (hasR && hasC && r > c) || (hasTot && hasP && hasC && tot != p+c) {
		return &LabProtocolError{Reason: "lab_generation_usage"}
	}
	return nil
}

func (d *GenerationDecoder) result() map[string]any {
	missing := map[string]any{}
	out := map[string]any{
		"request_id":         d.requestID,
		"server_instance_id": d.instanceID,
		"content":            d.content.String(),
		"reasoning":          d.reasoning.String(),
		"protocol_complete":  d.complete,
		"t_send_ns":          d.tSendNS,
	}
	if d.finishReason != "" {
		out["finish_reason"] = d.finishReason
	} else {
		out["finish_reason"] = nil
	}
	for _, k := range labUsageCounters {
		if v, ok := d.usage[k]; ok {
			out[k] = v
			missing[k] = nil
		} else {
			out[k] = nil
			missing[k] = "not_reported"
		}
	}
	out["usage_missing_reasons"] = missing
	if d.tFirstContent != nil {
		out["t_first_content_ns"] = *d.tFirstContent
	} else {
		out["t_first_content_ns"] = nil
	}
	if d.tFirstAnswer != nil {
		out["t_first_answer_ns"] = *d.tFirstAnswer
	} else {
		out["t_first_answer_ns"] = nil
	}
	if d.tTerminal != nil {
		out["t_terminal_ns"] = *d.tTerminal
	} else {
		out["t_terminal_ns"] = nil
	}
	return out
}
