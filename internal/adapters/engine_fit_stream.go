package adapters

import "strings"

type fitUsagePair struct {
	prompt     *int64
	completion *int64
}

type fitStreamState struct {
	clock        ClockFunc
	startedNS    int64
	firstNS      *int64
	finishReason string
	usage        *fitUsagePair
	text         strings.Builder
	done         bool
}

func newFitStreamState(clock ClockFunc) *fitStreamState {
	if clock == nil {
		clock = MonotonicNS
	}
	return &fitStreamState{clock: clock, startedNS: clock()}
}

func (s *fitStreamState) accept(data string) error {
	if s.done {
		return fitErr("event_after_done")
	}
	if data == "[DONE]" {
		if s.finishReason == "" {
			return fitErr("missing_finish_reason")
		}
		s.done = true
		return nil
	}
	event, err := ParseFitJSONBody(data)
	if err != nil {
		return err
	}
	if err := s.acceptUsage(event["usage"]); err != nil {
		return err
	}
	choices, ok := asSlice(event["choices"])
	if !ok || len(choices) > 1 {
		return fitErr("invalid_choices")
	}
	if len(choices) == 0 {
		if event["usage"] == nil {
			return fitErr("empty_stream_event")
		}
		return nil
	}
	choice, ok := asMap(choices[0])
	if !ok {
		return fitErr("invalid_choice_index")
	}
	idx, okIdx := asStrictInt64(choice["index"])
	if !okIdx || idx != 0 {
		return fitErr("invalid_choice_index")
	}
	if s.finishReason != "" {
		return fitErr("choice_after_finish")
	}
	delta, ok := asMap(choice["delta"])
	if !ok {
		return fitErr("invalid_delta")
	}
	for _, k := range []string{"content", "reasoning_content", "reasoning"} {
		if v := delta[k]; v != nil {
			if _, okStr := v.(string); !okStr {
				return fitErr("invalid_content")
			}
		}
	}
	if fitTruthy(delta["tool_calls"]) || fitTruthy(delta["function_call"]) {
		return fitErr("unsupported_tool_response")
	}
	if content, _ := delta["content"].(string); content != "" {
		if s.firstNS == nil {
			ts := s.clock()
			s.firstNS = &ts
		}
		s.text.WriteString(content)
	}
	if rawFinish := choice["finish_reason"]; rawFinish != nil {
		finish, okF := rawFinish.(string)
		if !okF || (finish != "stop" && finish != "length") {
			return fitErr("unsupported_finish_reason")
		}
		s.finishReason = finish
	}
	return nil
}

func (s *fitStreamState) acceptUsage(raw any) error {
	if raw == nil {
		return nil
	}
	u, ok := asMap(raw)
	if !ok {
		return fitErr("invalid_usage")
	}
	parseOpt := func(k string) (*int64, error) {
		v := u[k]
		if v == nil {
			return nil, nil
		}
		n, okN := asNonNegInt(v)
		if !okN {
			return nil, fitErr("invalid_usage")
		}
		return &n, nil
	}
	pt, err := parseOpt("prompt_tokens")
	if err != nil {
		return err
	}
	ct, err := parseOpt("completion_tokens")
	if err != nil {
		return err
	}
	tt, err := parseOpt("total_tokens")
	if err != nil {
		return err
	}
	if pt != nil && ct != nil && tt != nil && *tt != *pt+*ct {
		return fitErr("inconsistent_usage")
	}
	obs := fitUsagePair{prompt: pt, completion: ct}
	if s.usage != nil && (!sameOptInt64(s.usage.prompt, obs.prompt) || !sameOptInt64(s.usage.completion, obs.completion)) {
		return fitErr("inconsistent_usage")
	}
	s.usage = &obs
	return nil
}

func (s *fitStreamState) result() (map[string]any, error) {
	if !s.done {
		return nil, fitErr("missing_done")
	}
	endNS := s.clock()
	if s.firstNS != nil && endNS < *s.firstNS {
		endNS = *s.firstNS
	}
	if endNS < s.startedNS {
		endNS = s.startedNS
	}
	var firstMS any
	if s.firstNS != nil {
		firstMS = float64(*s.firstNS-s.startedNS) / 1e6
	}
	var pt, ct *int64
	if s.usage != nil {
		pt, ct = s.usage.prompt, s.usage.completion
	}
	var missing any
	if pt == nil || ct == nil {
		if s.usage == nil {
			missing = "endpoint_usage_missing"
		} else {
			missing = "endpoint_usage_incomplete"
		}
	}
	return map[string]any{
		"text":                 s.text.String(),
		"finish_reason":        s.finishReason,
		"elapsed_ms":           float64(endNS-s.startedNS) / 1e6,
		"first_content_ms":     firstMS,
		"prompt_tokens":        optInt64(pt),
		"completion_tokens":    optInt64(ct),
		"usage_missing_reason": missing,
	}, nil
}

func fitTruthy(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	default:
		return true
	}
}
