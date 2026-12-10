package analysis

import "inferyard/internal/evidence"

// ReadTrialOptions configures offline trial reduction in ReadTrial.
type ReadTrialOptions struct {
	AllowUnsealed bool
	Projection    bool
}

// TrialData holds the reduced offline documents, ledger rows, summary, and source metadata
// produced by ReadTrial, ReadRunProjection, ReadUnsealedTrial, and ComparisonInput.
type TrialData struct {
	Root                 string
	Run                  map[string]any
	Plan                 map[string]any
	Selection            map[string]any
	Config               map[string]any
	Bundle               map[string]any
	ResourceCollector    map[string]any
	HasResourceCollector bool
	Requests             []map[string]any
	Samples              []map[string]any
	Summary              map[string]any
	EventsSHA256         string
	HasEventsSHA256      bool

	Evidence          *evidence.TrialEvidence
	Manifest          map[string]any
	ManifestSHA256    string
	HasManifestSHA256 bool
	ManifestSealed    bool
	FirstEventUTC     any
	Identity          map[string]any
	EnvironmentStart  map[string]any
	ServiceDrain      map[string]any
	SourceRef         map[string]any
}

// RawMap returns the canonical dictionary shape returned by Python ledger.read_trial.
func (d *TrialData) RawMap() map[string]any {
	var eventsSHA any
	if d.HasEventsSHA256 {
		eventsSHA = d.EventsSHA256
	}
	out := map[string]any{
		"run":           d.Run,
		"plan":          d.Plan,
		"selection":     d.Selection,
		"config":        d.Config,
		"bundle":        d.Bundle,
		"requests":      nonNilMapSlice(d.Requests),
		"samples":       nonNilMapSlice(d.Samples),
		"summary":       d.Summary,
		"events_sha256": eventsSHA,
	}
	if d.HasResourceCollector {
		out["resource_collector"] = d.ResourceCollector
	}
	return out
}

// ComparisonMap returns the exact dictionary shape hashed by comparison_input when bind_unsealed=True.
func (d *TrialData) ComparisonMap() map[string]any {
	out := d.RawMap()
	idMap := d.Identity
	if idMap == nil {
		idMap = map[string]any{}
	}
	envStart := d.EnvironmentStart
	if envStart == nil {
		envStart = map[string]any{}
	}
	out["identity"] = idMap
	out["environment_start"] = envStart
	out["first_event_utc"] = d.FirstEventUTC
	return out
}

// RunVerifyResult captures the exact output shape and exit status of verify on a run directory.
type RunVerifyResult struct {
	ExitCode     int
	Status       string
	Completeness string
	Limitations  []string
	Details      map[string]any
}

// CommandPayload returns the exact JSON command payload produced by `inferyard verify --path <run>`.
func (r RunVerifyResult) CommandPayload() map[string]any {
	lims := r.Limitations
	if lims == nil {
		lims = []string{}
	}
	return map[string]any{
		"command":      "verify",
		"status":       r.Status,
		"completeness": r.Completeness,
		"run_id":       nil,
		"evidence_dir": nil,
		"limitations":  lims,
		"details":      r.Details,
	}
}

func nonNilMapSlice(rows []map[string]any) []map[string]any {
	if rows == nil {
		return []map[string]any{}
	}
	return rows
}
