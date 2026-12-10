package analysis

import (
	"strings"
	"unicode"
)

const (
	firstBodyThinkOpen  = "<think>"
	firstBodyThinkClose = "</think>"
)

func pyIsSpace(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case 0x1c, 0x1d, 0x1e, 0x1f, 0x2028, 0x2029:
		return true
	}
	return false
}

func pyLStrip(s string) string {
	return strings.TrimLeftFunc(s, pyIsSpace)
}

func pyStrip(s string) string {
	return strings.TrimFunc(s, pyIsSpace)
}

func afterEmptyThink(text string) (string, bool) {
	stripped := pyLStrip(text)
	if stripped == "" || strings.HasPrefix(firstBodyThinkOpen, stripped) {
		return "", false
	}
	if !strings.HasPrefix(stripped, firstBodyThinkOpen) {
		return stripped, true
	}
	afterOpen := pyLStrip(stripped[len(firstBodyThinkOpen):])
	if afterOpen == "" || strings.HasPrefix(firstBodyThinkClose, afterOpen) {
		return "", false
	}
	if strings.HasPrefix(afterOpen, firstBodyThinkClose) {
		rem := pyLStrip(afterOpen[len(firstBodyThinkClose):])
		if rem == "" {
			return "", false
		}
		return rem, true
	}
	return afterOpen, true
}

func isThinkTagOnly(text string) bool {
	stripped := pyLStrip(text)
	if stripped == "" || stripped == firstBodyThinkOpen {
		return true
	}
	if strings.HasPrefix(stripped, firstBodyThinkOpen) {
		rem := pyStrip(stripped[len(firstBodyThinkOpen):])
		return rem == "" || rem == firstBodyThinkClose
	}
	return false
}

// FirstBodyTimes maps each request_id to the monotonic_ns of the event that completes
// the first body text (stripping leading whitespace and an empty <think>...</think> wrapper),
// matching cli/src/inferyard/analysis/first_body.py:first_body_times.
func FirstBodyTimes(events []map[string]any) map[string]int64 {
	texts := map[string]string{}
	found := map[string]int64{}
	pending := map[string]int64{}
	for _, ev := range events {
		et := asString(ev["event_type"])
		if et != "content" && et != "reasoning" {
			continue
		}
		key, okKey := ev["request_id"].(string)
		if !okKey {
			continue
		}
		if _, already := found[key]; already {
			continue
		}
		ns, _ := strictInt(ev["monotonic_ns"])
		texts[key] += asString(asMap(ev["data"])["text"])
		if _, ok := afterEmptyThink(texts[key]); ok {
			found[key] = ns
			delete(pending, key)
		} else if _, hasPending := pending[key]; !hasPending && !isThinkTagOnly(texts[key]) {
			pending[key] = ns
		}
	}
	for key, ns := range pending {
		if _, already := found[key]; !already && !isThinkTagOnly(texts[key]) {
			found[key] = ns
		}
	}
	return found
}

// AttachFirstBody computes t_first_body_ns from events and attaches it to each request row
// on trial, matching cli/src/inferyard/analysis/first_body.py:attach_first_body.
func AttachFirstBody(trial *TrialData, events []map[string]any) {
	if trial == nil {
		return
	}
	found := FirstBodyTimes(events)
	updated := make([]map[string]any, len(trial.Requests))
	for i, row := range trial.Requests {
		cp := shallowCopyMap(row)
		if rid, ok := row["request_id"].(string); ok {
			if ns, exists := found[rid]; exists {
				cp["t_first_body_ns"] = ns
			} else {
				cp["t_first_body_ns"] = nil
			}
		} else {
			cp["t_first_body_ns"] = nil
		}
		updated[i] = cp
	}
	trial.Requests = updated
}
