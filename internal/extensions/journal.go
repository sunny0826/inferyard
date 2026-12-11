package extensions

import (
	"os"
	"path/filepath"
	"sync"
	"time"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/redaction"
)

var (
	extCoreLogs = []string{"events.jsonl", "memory.jsonl", "environment.jsonl", "schedule.jsonl"}
	extCoreObs  = map[string]bool{"environment.jsonl": true, "schedule.jsonl": true}
	extLazyObs  = map[string]bool{
		"external-cpu.jsonl":        true,
		"request-environment.jsonl": true,
		"safety-checks.jsonl":       true,
	}
	extObsDeclarations = map[string]string{
		"collector":         "collector.json",
		"observer":          "observer.json",
		"boundary_observer": "boundary-observer.json",
	}
	extSyncEvents = map[string]bool{
		"request_started":    true,
		"request_finished":   true,
		"tool_terminal":      true,
		"control_checkpoint": true,
	}
)

// ExtensionJournal is a thread-safe, append-only writer for sealed extension packets
// (extension_packet.v2), matching cli/src/inferyard/extensions/extension_evidence.py:ExtensionJournal.
type ExtensionJournal struct {
	mu          sync.Mutex
	path        string
	runID       string
	clockID     string
	redactor    *redaction.Redactor
	clockNS     func() int64
	logs        map[string]*os.File
	pendingSync map[string]bool
	eventSeq    int64
	memorySeq   int64
	lastFlushNS int64
	sealed      bool
	closed      bool
	writeErr    error
}

// OpenExtensionJournal creates a brand-new 0o700 packet directory under root without overwriting
// any existing path, opens the core JSONL logs exclusively, and fsyncs the directory.
func OpenExtensionJournal(root string, red *redaction.Redactor, clockNS func() int64) (*ExtensionJournal, error) {
	if root == "" {
		return nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	if info, err := os.Lstat(root); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, evidence.NewEvidenceError("unsafe_evidence_symlink")
		}
	}
	resolvedRoot, err := evidence.ResolvePath(root)
	if err != nil {
		return nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	runID, err := generateRunID(time.Now())
	if err != nil {
		return nil, evidence.NewEvidenceError("invalid_run_id")
	}
	clockHex, err := randomHex32()
	if err != nil {
		return nil, evidence.NewEvidenceError("evidence_append_failed")
	}
	if err := os.MkdirAll(resolvedRoot, 0o755); err != nil {
		return nil, err
	}
	dir := filepath.Join(resolvedRoot, runID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	_ = syncDir(resolvedRoot)

	clk := resolveClock(clockNS)
	if red == nil {
		red = redaction.NewRedactor()
	}
	j := &ExtensionJournal{
		path:        dir,
		runID:       runID,
		clockID:     "clock-" + clockHex,
		redactor:    red,
		clockNS:     clk,
		logs:        make(map[string]*os.File, len(extCoreLogs)+len(extLazyObs)),
		pendingSync: make(map[string]bool, len(extCoreLogs)+len(extLazyObs)),
		lastFlushNS: clk(),
	}
	if err := j.openLogsLocked(extCoreLogs); err != nil {
		_ = j.Close()
		return nil, err
	}
	return j, nil
}

// Path returns the resolved packet directory path.
func (j *ExtensionJournal) Path() string { return j.path }

// RunID returns the unique run identifier of this extension packet.
func (j *ExtensionJournal) RunID() string { return j.runID }

// ClockID returns the clock identifier bound to this extension journal.
func (j *ExtensionJournal) ClockID() string { return j.clockID }

// ClockNS implements platforms.TrialSamplerSink.
func (j *ExtensionJournal) ClockNS() int64 { return j.clockNS() }

// Sealed reports whether manifest.json has been written for this journal.
func (j *ExtensionJournal) Sealed() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.sealed
}

func (j *ExtensionJournal) ensureWritableLocked() error {
	if j.sealed {
		return evidence.NewEvidenceError("sealed_run")
	}
	if j.writeErr != nil {
		return j.writeErr
	}
	if j.closed {
		return evidence.NewEvidenceError("evidence_append_failed")
	}
	return nil
}

func (j *ExtensionJournal) openLogsLocked(names []string) error {
	if err := j.ensureWritableLocked(); err != nil {
		return err
	}
	for _, name := range names {
		p, err := evidence.LocalFile(j.path, name)
		if err != nil {
			j.writeErr = err
			return err
		}
		f, err := openExclusiveNoFollow(p)
		if err != nil {
			j.writeErr = evidence.NewEvidenceError("evidence_append_failed")
			return j.writeErr
		}
		j.logs[name] = f
		j.pendingSync[name] = true
	}
	if err := syncDir(j.path); err != nil {
		j.writeErr = evidence.NewEvidenceError("evidence_append_failed")
		return j.writeErr
	}
	return nil
}

func (j *ExtensionJournal) cleanValue(v any) any {
	if j.redactor == nil || len(j.redactor.Secrets()) == 0 {
		return deepCopyAny(v)
	}
	return j.redactor.Clean(deepCopyAny(v))
}

// Snapshot atomically publishes a canonical JSON file under the packet directory without overwriting.
func (j *ExtensionJournal) Snapshot(name string, value any) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.snapshotLocked(name, value)
}

func (j *ExtensionJournal) snapshotLocked(name string, value any) error {
	if err := j.ensureWritableLocked(); err != nil {
		return err
	}
	target, err := evidence.LocalFile(j.path, name)
	if err != nil {
		return err
	}
	raw, err := canonicaljson.MarshalCompact(j.cleanValue(value))
	if err != nil {
		return evidence.NewEvidenceError("atomic_write_failed")
	}
	return evidence.AtomicBytesWithOverwrite(target, raw, false)
}

// Observe publishes a prepare-stage collector/observer declaration snapshot.
func (j *ExtensionJournal) Observe(kind, stage string, payload map[string]any) error {
	filename, ok := extObsDeclarations[kind]
	if !ok || stage != "prepare" {
		return evidence.NewEvidenceError("invalid_observation_record")
	}
	return j.Snapshot(filename, payload)
}

// RecordObservation implements platforms.TrialSamplerSink.
func (j *ExtensionJournal) RecordObservation(kind, stage string, payload map[string]any) error {
	return j.Observe(kind, stage, payload)
}

// Event validates and appends an extension_event.v1 row to events.jsonl.
func (j *ExtensionJournal) Event(
	eventType, phase string,
	requestID any,
	data map[string]any,
	monoNS *int64,
) (map[string]any, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.ensureWritableLocked(); err != nil {
		return nil, err
	}
	if !isLabel(phase) || !isLabel(eventType) || data == nil {
		return nil, &evidence.ContractError{Field: "extension_event", Reason: "invalid event fields"}
	}
	if requestID != nil {
		if _, ok := requestID.(string); !ok {
			return nil, &evidence.ContractError{Field: "extension_event.request_id", Reason: "invalid type"}
		}
	}
	ts := j.clockNS()
	if monoNS != nil {
		ts = *monoNS
	}
	if ts < 0 {
		return nil, &evidence.ContractError{Field: "extension_event.monotonic_ns", Reason: "negative timestamp"}
	}
	seq := j.eventSeq + 1
	row := map[string]any{
		"definition":   "extension_event.v1",
		"run_id":       j.runID,
		"seq":          seq,
		"clock_id":     j.clockID,
		"phase":        phase,
		"event_type":   eventType,
		"request_id":   requestID,
		"data":         data,
		"monotonic_ns": ts,
		"utc":          nowISO(),
	}
	if err := j.appendLocked("events.jsonl", row, extSyncEvents[eventType]); err != nil {
		return nil, err
	}
	j.eventSeq = seq
	return row, nil
}

// Sample appends one telemetry sample to memory.jsonl, matching EvidenceStore.append_sample.
func (j *ExtensionJournal) Sample(sample map[string]any) (map[string]any, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.ensureWritableLocked(); err != nil {
		return nil, err
	}
	if sample == nil {
		return nil, evidence.NewEvidenceError("invalid_sample")
	}
	seq := j.memorySeq + 1
	row := deepCopyMap(sample)
	row["schema_version"] = int64(evidence.SchemaVersion)
	row["run_id"] = j.runID
	row["experiment_id"] = "extension"
	row["trial_id"] = j.runID
	row["seq"] = seq
	row["clock_id"] = j.clockID
	row["utc"] = nowISO()
	if err := j.appendLocked("memory.jsonl", row, false); err != nil {
		return nil, err
	}
	j.memorySeq = seq
	return row, nil
}

// RecordSample implements platforms.TrialSamplerSink.
func (j *ExtensionJournal) RecordSample(row map[string]any) error {
	_, err := j.Sample(row)
	return err
}

// Observation appends a row to a core or lazy observation JSONL log.
func (j *ExtensionJournal) Observation(name string, value map[string]any) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.ensureWritableLocked(); err != nil {
		return err
	}
	if value == nil {
		return evidence.NewEvidenceError("invalid_jsonl_record")
	}
	if extLazyObs[name] {
		if _, exists := j.logs[name]; !exists {
			if err := j.openLogsLocked([]string{name}); err != nil {
				return err
			}
		}
		return j.appendLocked(name, value, false)
	}
	if extCoreObs[name] {
		return j.appendLocked(name, value, false)
	}
	return evidence.NewEvidenceError("invalid_observation_log")
}

// RecordObservationLog implements platforms.TrialSamplerSink.
func (j *ExtensionJournal) RecordObservationLog(logName string, row map[string]any) error {
	return j.Observation(logName, row)
}

func (j *ExtensionJournal) appendLocked(name string, value any, syncNow bool) error {
	raw, err := canonicaljson.MarshalCompact(j.cleanValue(value))
	if err != nil {
		j.writeErr = evidence.NewEvidenceError("evidence_append_failed")
		return j.writeErr
	}
	f := j.logs[name]
	if f == nil {
		j.writeErr = evidence.NewEvidenceError("evidence_append_failed")
		return j.writeErr
	}
	for len(raw) > 0 {
		n, wErr := f.Write(raw)
		if wErr != nil {
			j.writeErr = evidence.NewEvidenceError("evidence_append_failed")
			return j.writeErr
		}
		if n == 0 {
			j.writeErr = evidence.NewEvidenceError("evidence_append_failed")
			return j.writeErr
		}
		raw = raw[n:]
	}
	j.pendingSync[name] = true
	if syncNow {
		return j.flushLocked(true)
	}
	return j.flushDueLocked()
}
