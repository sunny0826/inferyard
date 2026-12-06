package inferyard

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
)

type EngineCheck struct {
	Eligible          bool
	Reason            *string
	ReportedVersion   *string
	ExpectedRelease   string
	Modes             *EngineCheckModes
	Mode              *string
	Limitations       []string
	Status            string
	Family            *string
	DeclarationSHA256 *string
	VerificationScope string
	ErrorDetails      json.RawMessage `json:"-"`
}

type EngineCheckModes struct {
	CPU   bool `json:"cpu"`
	Metal bool `json:"metal"`
}

var engineCheckReasons = []string{
	"invalid_library_manifest",
	"unsupported_engine_build_requires_adapter_validation",
	"unsupported_runtime_profile",
	"runtime_receipt_invalid",
	"runtime_profile_mismatch",
	"runtime_asset_mismatch",
}

var engineCheckLimitations = []string{
	"invalid_input",
	"unsupported_platform",
	"engine_version_query_failed",
	"package_resource_invalid",
	"io_error",
	"internal_error",
	"cancelled",
}

func ParseEngineCheck(raw []byte, exitCode int) (EngineCheck, error) {
	invalid := errors.New("invalid engine check result")
	r, err := parseStrictEnvelope(raw, "engine check")
	if err != nil || r.EvidenceDir != nil {
		return EngineCheck{}, invalid
	}
	for _, code := range r.Limitations {
		if !slices.Contains(engineCheckLimitations, code) {
			return EngineCheck{}, invalid
		}
	}
	if exitCode == 2 || exitCode == 130 || exitCode == 4 {
		status := map[int]string{2: "blocked", 130: "interrupted", 4: "error"}[exitCode]
		trimmed := bytes.TrimSpace(r.Details)
		if r.Status != status || r.Completeness != "incomplete" || len(r.Limitations) == 0 || !validEngineCheckErrorDetails(trimmed) {
			return EngineCheck{}, invalid
		}
		if exitCode == 130 && (len(r.Limitations) != 1 || r.Limitations[0] != "cancelled" || !isJSONNull(trimmed)) {
			return EngineCheck{}, invalid
		}
		var errDetails json.RawMessage
		if !isJSONNull(trimmed) {
			errDetails = append(json.RawMessage(nil), trimmed...)
		}
		return EngineCheck{Limitations: r.Limitations, Status: status, ErrorDetails: errDetails}, nil
	}
	if exitCode != 0 || r.Status != "checked" || r.Completeness != "complete" || len(r.Limitations) != 0 {
		return EngineCheck{}, invalid
	}
	var branch map[string]json.RawMessage
	if json.Unmarshal(r.Details, &branch) != nil {
		return EngineCheck{}, invalid
	}
	if _, ok := branch["definition"]; ok {
		return parseLocalEngineCheck(r.Details)
	}
	var details struct {
		Eligible        bool              `json:"eligible"`
		Reason          *string           `json:"reason"`
		ReportedVersion *string           `json:"reported_version"`
		ExpectedRelease string            `json:"expected_release"`
		Modes           *EngineCheckModes `json:"modes"`
		Mode            *string           `json:"mode"`
	}
	if err := decodeStrictShape(r.Details, &details); err != nil {
		return EngineCheck{}, invalid
	}
	if details.Eligible {
		if details.Reason != nil || details.ReportedVersion == nil {
			return EngineCheck{}, invalid
		}
		switch {
		case details.Modes != nil && details.Mode == nil:
		case details.Modes == nil && details.Mode != nil && slices.Contains([]string{"cpu", "cuda"}, *details.Mode):
		default:
			return EngineCheck{}, invalid
		}
	} else if details.Reason == nil || !slices.Contains(engineCheckReasons, *details.Reason) ||
		details.ReportedVersion != nil || details.Modes != nil || details.Mode != nil {
		return EngineCheck{}, invalid
	}
	return EngineCheck{
		Eligible:        details.Eligible,
		Reason:          details.Reason,
		ReportedVersion: details.ReportedVersion,
		ExpectedRelease: details.ExpectedRelease,
		Modes:           details.Modes,
		Mode:            details.Mode,
		Limitations:     []string{},
		Status:          r.Status,
	}, nil
}

func validEngineCheckErrorDetails(trimmed []byte) bool {
	if isJSONNull(trimmed) {
		return true
	}
	if len(trimmed) < 2 || trimmed[0] != '{' {
		return false
	}
	var obj map[string]json.RawMessage
	return json.Unmarshal(trimmed, &obj) == nil
}

func parseLocalEngineCheck(raw []byte) (EngineCheck, error) {
	invalid := errors.New("invalid local engine check result")
	var d struct {
		Definition        string  `json:"definition"`
		Eligible          bool    `json:"eligible"`
		Reason            *string `json:"reason"`
		Family            *string `json:"family"`
		DeclarationSHA256 *string `json:"declaration_sha256"`
		Scope             string  `json:"verification_scope"`
		Requests          int     `json:"model_requests_sent"`
		Ready             bool    `json:"ready_to_run"`
	}
	if err := decodeStrictShape(raw, &d); err != nil || d.Definition != "local-engine-check.v2" ||
		d.Ready || d.Requests != 0 || d.Scope != "installation_runtime_closure_only" ||
		(d.Family != nil && !localFamily(*d.Family)) {
		return EngineCheck{}, invalid
	}
	if d.Eligible {
		if d.Reason != nil || d.Family == nil || d.DeclarationSHA256 == nil || !candidateHash(*d.DeclarationSHA256) {
			return EngineCheck{}, invalid
		}
	} else if d.Reason == nil || d.DeclarationSHA256 != nil {
		return EngineCheck{}, invalid
	}
	return EngineCheck{
		Eligible:          d.Eligible,
		Reason:            d.Reason,
		Family:            d.Family,
		DeclarationSHA256: d.DeclarationSHA256,
		VerificationScope: d.Scope,
		Limitations:       []string{},
		Status:            "checked",
	}, nil
}
