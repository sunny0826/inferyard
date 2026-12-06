package inferyard

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
)

var (
	errSpeedResult = errors.New("invalid context speed result")
	speedHash      = regexp.MustCompile(`^[a-f0-9]{64}$`)
	speedID        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
)

func ParseContextSpeed(raw []byte, exitCode int) (ContextSpeedResult, error) {
	r, err := parseStrictEnvelope(raw, "speed-results")
	if err != nil {
		return ContextSpeedResult{}, errSpeedResult
	}
	var header struct {
		ReadState string `json:"read_state"`
	}
	if json.Unmarshal(r.Details, &header) != nil {
		return ContextSpeedResult{}, errSpeedResult
	}
	if header.ReadState == "error" {
		var wire struct {
			SchemaVersion int            `json:"schema_version"`
			Kind          string         `json:"kind"`
			ReadState     string         `json:"read_state"`
			Error         SpeedReadError `json:"error"`
		}
		if decodeStrictShape(r.Details, &wire) != nil || wire.SchemaVersion != 3 || wire.Kind != "context_speed_result.v1" ||
			(exitCode != 2 && exitCode != 4) || r.Status != "error" || r.Completeness != "incomplete" {
			return ContextSpeedResult{}, errSpeedResult
		}
		return ContextSpeedResult{SchemaVersion: 3, Kind: wire.Kind, ReadState: "error", ReadError: &wire.Error}, nil
	}
	if r.EvidenceDir == nil || *r.EvidenceDir == "" {
		return ContextSpeedResult{}, errSpeedResult
	}
	value, err := decodeReadableContextSpeed(r.Details)
	if err != nil {
		return ContextSpeedResult{}, errSpeedResult
	}
	switch exitCode {
	case 0:
		if r.Status != "finished" || r.Completeness != "complete" || value.Execution.StopReason.Value == nil || *value.Execution.StopReason.Value != "plan_finished" {
			return ContextSpeedResult{}, errSpeedResult
		}
		for _, s := range value.Samples {
			if (s.ExecutionState != "completed" && s.ExecutionState != "failed") || s.Run == nil || s.Run.Integrity != "sealed" {
				return ContextSpeedResult{}, errSpeedResult
			}
		}
	case 3:
		if r.Status != "partial" || r.Completeness != "incomplete" {
			return ContextSpeedResult{}, errSpeedResult
		}
	default:
		return ContextSpeedResult{}, errSpeedResult
	}
	return value, nil
}

func ParseContextSpeedDocument(raw []byte) (ContextSpeedResult, error) {
	data, err := validateUniqueJSONObject(raw)
	if err != nil {
		return ContextSpeedResult{}, errSpeedResult
	}
	return decodeReadableContextSpeed(data)
}

func decodeReadableContextSpeed(raw []byte) (ContextSpeedResult, error) {
	var value ContextSpeedResult
	if decodeStrictShape(raw, &value) != nil || value.SchemaVersion != 3 ||
		value.Kind != "context_speed_result.v1" || value.ReadState != "readable" ||
		value.Profile != "context-speed.v1" || !validSpeedResult(value) {
		return ContextSpeedResult{}, errSpeedResult
	}
	return value, nil
}

func speedPath(path string) bool {
	if path == "" || strings.ContainsAny(path, `\:`) {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}

func validSpeedRef(r SpeedRef) bool {
	if !speedPath(r.Path) || !speedHash.MatchString(r.SHA256) {
		return false
	}
	if len(r.Member) == 0 {
		return true
	}
	var m struct {
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		Seq       int64  `json:"seq"`
		RequestID string `json:"request_id"`
		SHA256    string `json:"sha256"`
	}
	if json.Unmarshal(r.Member, &m) != nil || !speedHash.MatchString(m.SHA256) {
		return false
	}
	switch m.Kind {
	case "input":
		return exactKeys(r.Member, "kind", "name", "sha256") && slices.Contains([]string{"run", "plan", "selection", "config", "bundle"}, m.Name)
	case "observation":
		return exactKeys(r.Member, "kind", "seq", "sha256") && m.Seq > 0
	case "request":
		return exactKeys(r.Member, "kind", "request_id", "sha256") && speedID.MatchString(m.RequestID)
	}
	return false
}

func validSpeedValue[T any](v SpeedValue[T]) bool {
	if (v.Value == nil) != (v.MissingReason != nil) || (v.Value != nil && len(v.EvidenceRefs) == 0) {
		return false
	}
	for _, ref := range v.EvidenceRefs {
		if !validSpeedRef(ref) {
			return false
		}
	}
	return true
}
