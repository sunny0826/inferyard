package evidence

import (
	"io"
	"os"
	"sync"

	"inferyard/internal/contracts/canonicaljson"
)

const (
	// StderrEventsEnv enables compact stderr live-event streaming when set to "1".
	StderrEventsEnv = "INFERYARD_STDERR_EVENTS"
	// EventStderrPrefix prefixes every single-line live event written to stderr.
	EventStderrPrefix = "\x1eINFERYARD_EVENT:"
)

// LiveEventHandler receives in-process live lifecycle events emitted by a TrialJournal.
type LiveEventHandler func(eventType string, payload map[string]any)

// LiveEventEmitter dispatches live lifecycle events either to an in-process Go callback
// or as compact stderr control lines (\x1eINFERYARD_EVENT:<compact-json>\n) when
// INFERYARD_STDERR_EVENTS=1, mirroring cli/src/inferyard/runtime/live_events.py.
type LiveEventEmitter struct {
	mu            sync.Mutex
	handler       LiveEventHandler
	stderr        io.Writer
	workerMode    bool
	stderrEnabled *bool
}

// NewLiveEventEmitter constructs a LiveEventEmitter with an optional in-process handler.
// Passing nil falls back to stderr emission when INFERYARD_STDERR_EVENTS=1.
func NewLiveEventEmitter(handler LiveEventHandler) *LiveEventEmitter {
	return &LiveEventEmitter{handler: handler}
}

// SetHandler replaces the in-process callback handler (nil clears it).
func (e *LiveEventEmitter) SetHandler(handler LiveEventHandler) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.handler = handler
	e.mu.Unlock()
}

// SetStderr overrides the stderr writer used for control-line emission (nil resets to os.Stderr).
func (e *LiveEventEmitter) SetStderr(w io.Writer) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.stderr = w
	e.mu.Unlock()
}

// SetWorkerMode suppresses stderr fallback when no in-process handler is registered.
func (e *LiveEventEmitter) SetWorkerMode(worker bool) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.workerMode = worker
	e.mu.Unlock()
}

// SetStderrEnabled overrides the INFERYARD_STDERR_EVENTS environment check.
func (e *LiveEventEmitter) SetStderrEnabled(enabled bool) {
	if e == nil {
		return
	}
	e.mu.Lock()
	val := enabled
	e.stderrEnabled = &val
	e.mu.Unlock()
}

// Emit publishes eventType and payload to the active sink.
// If an in-process handler is installed, it receives the event and stderr is not written.
// Otherwise, unless worker mode is active, compact JSON is written to stderr when
// INFERYARD_STDERR_EVENTS=1 (or explicitly enabled via SetStderrEnabled).
func (e *LiveEventEmitter) Emit(eventType string, payload map[string]any) {
	if e == nil {
		return
	}
	envelope := deepCopyMap(payload)
	if envelope == nil {
		envelope = map[string]any{}
	}
	if eventType == "" {
		if k, ok := envelope["kind"].(string); ok {
			eventType = k
		}
	} else {
		envelope["kind"] = eventType
	}

	e.mu.Lock()
	handler := e.handler
	workerMode := e.workerMode
	stderrEnabled := e.stderrEnabled
	stderrWriter := e.stderr
	if handler != nil {
		e.mu.Unlock()
		handler(eventType, envelope)
		return
	}
	if workerMode {
		e.mu.Unlock()
		return
	}
	shouldWrite := false
	if stderrEnabled != nil {
		shouldWrite = *stderrEnabled
	} else {
		shouldWrite = os.Getenv(StderrEventsEnv) == "1"
	}
	if !shouldWrite {
		e.mu.Unlock()
		return
	}
	encoded, err := canonicaljson.Marshal(envelope, canonicaljson.Options{})
	if err != nil {
		e.mu.Unlock()
		return
	}
	if stderrWriter == nil {
		stderrWriter = os.Stderr
	}
	line := make([]byte, 0, len(EventStderrPrefix)+len(encoded)+1)
	line = append(line, EventStderrPrefix...)
	line = append(line, encoded...)
	line = append(line, '\n')
	_, _ = stderrWriter.Write(line)
	e.mu.Unlock()
}
