package evidence

import (
	"os"
	"sort"
	"strings"

	"inferyard/internal/contracts/canonicaljson"
)

func (t *TrialEvidence) legacyObservationName(kind, stage, key string) (string, error) {
	if err := ValidateObservationQuery(kind, stage, key); err != nil {
		return "", err
	}
	if kind == "native_clean_receipt" {
		return CleanReceiptName(key), nil
	}
	if stage == "" && len(ObservationStages[kind]) == 1 {
		stage = ObservationStages[kind][0]
	}
	if kind == "service_properties" {
		cfg, err := t.Config()
		if err != nil {
			return "", err
		}
		eng, _ := asMap(cfg["engine"])
		adapter, _ := eng["adapter"].(string)
		actual := "post_idle"
		if ObservesBeforeIdle(adapter) {
			actual = "pre_idle"
		}
		if stage != "" && stage != actual {
			return "", nil
		}
		stage = ""
	} else if kind == "identity" {
		stage = ""
	}
	name, ok := ObservationFiles[[2]string{kind, stage}]
	if !ok {
		return "", NewEvidenceError("ambiguous_observation_query")
	}
	return name, nil
}

// Observation retrieves the payload map for (kind, stage, key), or (nil, nil) if absent.
func (t *TrialEvidence) Observation(kind, stage, key string) (map[string]any, error) {
	if t.layoutVersion == LayoutVersionV2 {
		rec, err := t.observations.Get(kind, stage, key)
		if err != nil || rec == nil {
			return nil, err
		}
		return rec.Payload, nil
	}
	name, err := t.legacyObservationName(kind, stage, key)
	if err != nil || name == "" {
		return nil, err
	}
	exists, err := t.Exists(name)
	if err != nil || !exists {
		return nil, err
	}
	payload, err := t.reads.CheckedJSONObject(name)
	if err != nil {
		return nil, err
	}
	if err := t.checkSealed(name); err != nil {
		return nil, err
	}
	return payload, nil
}

// HasObservation reports whether an observation exists for (kind, stage, key).
func (t *TrialEvidence) HasObservation(kind, stage, key string) (bool, error) {
	obs, err := t.Observation(kind, stage, key)
	return obs != nil, err
}

// ObservationKeys returns keys (or empty string markers for keyless kinds) present for kind/stage.
func (t *TrialEvidence) ObservationKeys(kind, stage string) ([]string, error) {
	probeKey := ""
	if kind == "native_clean_receipt" {
		probeKey = "query"
	}
	if err := ValidateObservationQuery(kind, stage, probeKey); err != nil {
		return nil, err
	}
	if t.layoutVersion == LayoutVersionV2 {
		if err := t.observations.Scan(); err != nil {
			return nil, err
		}
		var keys []string
		for _, rec := range t.observations.records {
			if rec.Kind == kind && (stage == "" || rec.Stage == stage) {
				keys = append(keys, rec.Key)
			}
		}
		return keys, nil
	}
	if kind != "native_clean_receipt" {
		var stages []string
		if stage != "" || kind == "identity" || kind == "service_properties" {
			stages = []string{stage}
		} else {
			stages = ObservationStages[kind]
		}
		var keys []string
		for _, s := range stages {
			ok, err := t.HasObservation(kind, s, "")
			if err != nil {
				return nil, err
			}
			if ok {
				keys = append(keys, "")
			}
		}
		return keys, nil
	}
	return t.legacyCleanReceiptKeys()
}

func (t *TrialEvidence) legacyCleanReceiptKeys() ([]string, error) {
	entries, err := os.ReadDir(t.root)
	if err != nil {
		return nil, err
	}
	diskNames := map[string]bool{}
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, "client-http-clean-") && strings.HasSuffix(n, ".json") {
			diskNames[n] = true
		}
	}
	if t.manifest != nil {
		files, _ := asMap(t.manifest["files"])
		manifestNames := map[string]bool{}
		for n := range files {
			if strings.HasPrefix(n, "client-http-clean-") {
				manifestNames[n] = true
			}
		}
		if len(manifestNames) != len(diskNames) {
			return nil, NewEvidenceError("native_clean_receipt_inventory_mismatch")
		}
		for n := range diskNames {
			if !manifestNames[n] {
				return nil, NewEvidenceError("native_clean_receipt_inventory_mismatch")
			}
		}
	}
	sortedNames := make([]string, 0, len(diskNames))
	for n := range diskNames {
		sortedNames = append(sortedNames, n)
	}
	sort.Strings(sortedNames)
	runDoc, err := t.Run()
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(sortedNames))
	for _, name := range sortedNames {
		receipt, err := t.reads.CheckedJSONObject(name)
		if err != nil {
			return nil, err
		}
		key, _ := receipt["request_id"].(string)
		if key == "" || CleanReceiptName(key) != name || receipt["run_id"] != runDoc["run_id"] {
			return nil, NewEvidenceError("native_clean_receipt_binding_mismatch")
		}
		if err := t.checkSealed(name); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// ObservationsByKind returns all observation entries matching kind (v1 or v2).
func (t *TrialEvidence) ObservationsByKind(kind string) ([]ObservationEntry, error) {
	if _, ok := ObservationStages[kind]; !ok {
		return nil, NewEvidenceError("invalid_observation_query")
	}
	if t.layoutVersion == LayoutVersionV2 {
		if err := t.observations.Scan(); err != nil {
			return nil, err
		}
		var out []ObservationEntry
		for _, rec := range t.observations.records {
			if rec.Kind == kind {
				out = append(out, rec)
			}
		}
		return out, nil
	}
	if kind == "native_clean_receipt" {
		keys, err := t.legacyCleanReceiptKeys()
		if err != nil {
			return nil, err
		}
		out := make([]ObservationEntry, 0, len(keys))
		for _, k := range keys {
			payload, err := t.Observation(kind, "client_complete", k)
			if err != nil {
				return nil, err
			}
			sha, _ := canonicaljson.Digest(payload, true)
			out = append(out, ObservationEntry{Kind: kind, Stage: "client_complete", Key: k, Payload: payload, PayloadSHA256: sha})
		}
		return out, nil
	}
	var out []ObservationEntry
	for _, stage := range ObservationStages[kind] {
		payload, err := t.Observation(kind, stage, "")
		if err != nil {
			return nil, err
		}
		if payload != nil {
			sha, _ := canonicaljson.Digest(payload, true)
			out = append(out, ObservationEntry{Kind: kind, Stage: stage, Payload: payload, PayloadSHA256: sha})
			if kind == "identity" || kind == "service_properties" {
				break
			}
		}
	}
	return out, nil
}

// AllObservations returns all observations in sequence order (v2) or deterministic kind order (v1).
func (t *TrialEvidence) AllObservations() ([]ObservationEntry, error) {
	if t.layoutVersion == LayoutVersionV2 {
		return t.observations.Records()
	}
	kinds := make([]string, 0, len(ObservationStages))
	for k := range ObservationStages {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	var all []ObservationEntry
	for _, k := range kinds {
		items, err := t.ObservationsByKind(k)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
	}
	return all, nil
}
