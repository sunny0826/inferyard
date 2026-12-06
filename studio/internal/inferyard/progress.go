package inferyard

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
)

type WorkspaceProgress struct {
	Kind                 string            `json:"kind"`
	ProgressVersion      int               `json:"progress_version"`
	Workspace            string            `json:"workspace"`
	DevicePreflight      ProgressPreflight `json:"device_preflight"`
	Bundles              []BundleProgress  `json:"bundles"`
	Report               ProgressReport    `json:"report"`
	NextAction           string            `json:"next_action"`
	NextCommand          *string           `json:"next_command"`
	DefaultScopeComplete bool              `json:"default_scope_complete"`
}
type ProgressPreflight struct {
	Status string  `json:"status"`
	Path   *string `json:"path"`
}
type ProgressRun struct {
	Path     string `json:"path"`
	Complete bool   `json:"complete"`
	Sealed   bool   `json:"sealed"`
}
type BundleProgress struct {
	Bundle        string          `json:"bundle"`
	DisplayName   json.RawMessage `json:"display_name,omitempty"`
	Description   json.RawMessage `json:"description,omitempty"`
	Phase         string          `json:"phase"`
	CandidatePath *string         `json:"candidate_path"`
	BoundPath     *string         `json:"bound_path"`
	Runs          []ProgressRun   `json:"runs"`
	NextAction    string          `json:"next_action"`
	NextCommand   *string         `json:"next_command"`
	BlockedReason *string         `json:"blocked_reason"`
}
type ProgressReport struct {
	Status string   `json:"status"`
	Path   *string  `json:"path"`
	Runs   []string `json:"runs"`
}

type ProgressVersionError struct {
	Version int
}

func (e ProgressVersionError) Error() string { return "unsupported progress version" }

func ResolveLocalizedText(raw json.RawMessage, lang string) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || isJSONNull(trimmed) {
		return ""
	}
	var plain string
	if json.Unmarshal(trimmed, &plain) == nil {
		return plain
	}
	var localized map[string]string
	if json.Unmarshal(trimmed, &localized) != nil || len(localized) == 0 {
		return ""
	}
	for _, key := range []string{lang, "en"} {
		if v := localized[key]; v != "" {
			return v
		}
	}
	for _, v := range localized {
		if v != "" {
			return v
		}
	}
	return ""
}

func ParseProgress(raw []byte) (WorkspaceProgress, error) {
	var result WorkspaceProgress
	data, err := validateUniqueJSONObject(raw)
	if err != nil {
		return result, err
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return result, err
	}
	if result.Kind != "progress" {
		return result, errors.New("unsupported progress kind")
	}
	if result.ProgressVersion != 2 {
		return result, ProgressVersionError{Version: result.ProgressVersion}
	}
	if result.Workspace == "" {
		return result, errors.New("workspace is empty")
	}
	if result.Bundles == nil {
		return result, errors.New("bundles must be an array")
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) != nil || requireProgressFields(obj, "kind", "progress_version", "workspace", "device_preflight", "bundles", "report", "next_action", "next_command", "default_scope_complete") != nil {
		return result, errors.New("missing progress fields")
	}
	if !slices.Contains([]string{"device_check", "prepare_candidate", "bind", "run", "report", "done"}, result.NextAction) {
		return result, errors.New("invalid progress action")
	}
	var pre, report map[string]json.RawMessage
	_ = json.Unmarshal(obj["device_preflight"], &pre)
	_ = json.Unmarshal(obj["report"], &report)
	if requireProgressFields(pre, "status", "path") != nil || requireProgressFields(report, "status", "path", "runs") != nil ||
		result.Report.Runs == nil || !slices.Contains([]string{"ok", "missing"}, result.DevicePreflight.Status) ||
		!slices.Contains([]string{"missing", "present"}, result.Report.Status) {
		return result, errors.New("invalid progress state")
	}
	switch result.NextAction {
	case "report":
		if result.Report.Status != "missing" || result.Report.Path != nil || len(result.Report.Runs) != 0 || result.DefaultScopeComplete {
			return result, errors.New("invalid progress state")
		}
	case "done":
		if result.Report.Status != "present" || result.Report.Path == nil || *result.Report.Path == "" || result.NextCommand != nil || !result.DefaultScopeComplete {
			return result, errors.New("invalid progress state")
		}
	default:
		if result.DefaultScopeComplete {
			return result, errors.New("invalid progress state")
		}
	}
	var bundles []map[string]json.RawMessage
	_ = json.Unmarshal(obj["bundles"], &bundles)
	for i, b := range result.Bundles {
		if requireProgressFields(bundles[i], "bundle", "phase", "candidate_path", "bound_path", "runs", "next_action", "next_command", "blocked_reason") != nil ||
			b.Bundle == "" || b.Runs == nil ||
			!slices.Contains([]string{"preflight_missing", "candidate_missing", "bound_missing", "run_missing", "run_incomplete", "run_complete"}, b.Phase) ||
			!slices.Contains([]string{"device_check", "prepare_candidate", "bind", "run", "resume", "none"}, b.NextAction) {
			return result, errors.New("invalid bundle progress")
		}
		var runs []map[string]json.RawMessage
		_ = json.Unmarshal(bundles[i]["runs"], &runs)
		for j, r := range b.Runs {
			if requireProgressFields(runs[j], "path", "complete", "sealed") != nil || r.Path == "" {
				return result, errors.New("invalid run progress")
			}
		}
	}
	return result, nil
}

func requireProgressFields(obj map[string]json.RawMessage, names ...string) error {
	for _, name := range names {
		value, ok := obj[name]
		nullable := slices.Contains([]string{"path", "candidate_path", "bound_path", "next_command", "blocked_reason"}, name)
		if !ok || (!nullable && isJSONNull(value)) {
			return errors.New("missing field")
		}
	}
	return nil
}
