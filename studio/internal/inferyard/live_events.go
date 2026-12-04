package inferyard

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
)

const (
	StderrEventsEnv   = "INFERYARD_STDERR_EVENTS"
	StderrEventPrefix = "\x1eINFERYARD_EVENT:"

	LiveEventRunCreated       = "run_created"
	LiveEventTrialEvent       = "trial_event"
	LiveEventMemorySample     = "memory_sample"
	LiveEventBatchTrialSealed = "batch_trial_sealed"
)

type LiveEvent struct {
	Kind      string          `json:"kind"`
	RunID     string          `json:"run_id,omitempty"`
	RunPath   string          `json:"run_path,omitempty"`
	TrialID   string          `json:"trial_id,omitempty"`
	Completed int             `json:"completed,omitempty"`
	Row       json.RawMessage `json:"row,omitempty"`
}

type EventHandler func(LiveEvent)

type eventHandlerKey struct{}

func WithEventHandler(ctx context.Context, fn EventHandler) context.Context {
	if fn == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, eventHandlerKey{}, fn)
}

func EventHandlerFrom(ctx context.Context) EventHandler {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(eventHandlerKey{}).(EventHandler)
	return fn
}

func parseStderrControlLine(rawLine []byte) (isControl bool, ev LiveEvent, valid bool) {
	trimmed := strings.TrimRight(string(rawLine), "\r\n")
	if !strings.HasPrefix(trimmed, StderrEventPrefix) {
		return false, LiveEvent{}, false
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, StderrEventPrefix))
	if payload == "" {
		return true, LiveEvent{}, false
	}
	if err := json.Unmarshal([]byte(payload), &ev); err != nil || ev.Kind == "" {
		return true, LiveEvent{}, false
	}
	return true, ev, true
}

func stripStderrControlBytes(data []byte) []byte {
	if len(data) == 0 || !bytes.Contains(data, []byte(StderrEventPrefix)) {
		return data
	}
	var out bytes.Buffer
	out.Grow(len(data))
	rem := data
	for len(rem) > 0 {
		var line []byte
		if idx := bytes.IndexByte(rem, '\n'); idx >= 0 {
			line = rem[:idx+1]
			rem = rem[idx+1:]
		} else {
			line = rem
			rem = nil
		}
		if isControl, _, _ := parseStderrControlLine(line); !isControl {
			_, _ = out.Write(line)
		}
	}
	return out.Bytes()
}

func setEnvKey(environ []string, key, value string) []string {
	out := make([]string, 0, len(environ)+1)
	replaced := false
	for _, entry := range environ {
		k, _, ok := strings.Cut(entry, "=")
		if ok && k == key {
			if !replaced {
				out = append(out, key+"="+value)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, key+"="+value)
	}
	return out
}

func environToMap(environ []string) map[string]string {
	out := make(map[string]string, len(environ))
	for _, entry := range environ {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			continue
		}
		out[k] = v
	}
	return out
}
