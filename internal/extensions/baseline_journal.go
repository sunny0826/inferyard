package extensions

import (
	"inferyard/internal/redaction"
	"inferyard/internal/reporting"
)

// BaselineJournal preserves snapshots, events, and observations strictly in memory during
// an observation-off arm of total_observer_control.v2, matching total_control_runtime.py:BaselineJournal.
type BaselineJournal struct {
	runID        string
	clockID      string
	redactor     *redaction.Redactor
	sealed       bool
	snapshots    map[string]any
	events       []map[string]any
	observations []map[string]any
}

// NewBaselineJournal constructs an in-memory baseline journal bound to clockID and frozen inputs.
func NewBaselineJournal(
	plan, cfg, bundle map[string]any,
	clockID string,
	red *redaction.Redactor,
) (*BaselineJournal, error) {
	hexID, err := randomHex32()
	if err != nil {
		return nil, err
	}
	if red == nil {
		red = redaction.NewRedactor()
	}
	b := &BaselineJournal{
		runID:        "baseline-" + hexID,
		clockID:      clockID,
		redactor:     red,
		snapshots:    map[string]any{},
		events:       []map[string]any{},
		observations: []map[string]any{},
	}
	b.Snapshot("plan.json", plan)
	b.Snapshot("config.frozen.json", cfg)
	b.Snapshot("bundle.json", bundle)
	return b, nil
}

func (b *BaselineJournal) clean(v any) any {
	cp := deepCopyAny(v)
	if b.redactor == nil || len(b.redactor.Secrets()) == 0 {
		return cp
	}
	return b.redactor.Clean(cp)
}

func (b *BaselineJournal) Snapshot(name string, data any) {
	if b.sealed {
		return
	}
	b.snapshots[name] = b.clean(data)
}

func (b *BaselineJournal) Event(kind, phase string, requestID any, data map[string]any, monoNS *int64) {
	if b.sealed {
		return
	}
	var ts any
	if monoNS != nil {
		ts = *monoNS
	}
	b.events = append(b.events, map[string]any{
		"event_type":   kind,
		"phase":        phase,
		"request_id":   requestID,
		"data":         b.clean(data),
		"monotonic_ns": ts,
	})
}

func (b *BaselineJournal) Observation(name string, data map[string]any) {
	if b.sealed {
		return
	}
	b.observations = append(b.observations, map[string]any{
		"path": name,
		"data": b.clean(data),
	})
}

func (b *BaselineJournal) Seal() { b.sealed = true }

func (b *BaselineJournal) Requests() []map[string]any {
	return formalRequestsFromEvents(b.events)
}

func (b *BaselineJournal) Buffer() map[string]any {
	return map[string]any{
		"definition":   "trial_control_baseline.v1",
		"run_id":       b.runID,
		"clock_id":     b.clockID,
		"snapshots":    b.snapshots,
		"events":       b.events,
		"observations": b.observations,
		"requests":     b.Requests(),
		"preservation": "memory_during_arm_file_after_measured_close",
	}
}

func formalRequestsFromEvents(events []map[string]any) []map[string]any {
	starts := map[string]map[string]any{}
	for _, ev := range events {
		if ev["phase"] == "formal" && ev["event_type"] == "request_started" {
			if reqID, ok := ev["request_id"].(string); ok {
				starts[reqID] = asMap(ev["data"])
			}
		}
	}
	out := []map[string]any{}
	for _, ev := range events {
		if ev["phase"] == "formal" && ev["event_type"] == "request_finished" {
			reqID, ok := ev["request_id"].(string)
			data := asMap(ev["data"])
			startData := starts[reqID]
			if !ok || data == nil || startData == nil {
				continue
			}
			row := deepCopyMap(data)
			row["case_id"] = startData["case_id"]
			out = append(out, row)
		}
	}
	return out
}

func projectedArmRequests(rows []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		r := reporting.OverheadRequestProjection(row, false, false, false)
		out = append(out, map[string]any{
			"case_id":       r["case_id"],
			"state":         r["execution_state"],
			"duration_ns":   r["duration_ns"],
			"output_sha256": r["output_identity"],
		})
	}
	return out
}
