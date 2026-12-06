package inferyard

import (
	"bytes"
	"encoding/json"
	"errors"
)

const (
	LocalEngineDetectDefinition = "local-engine-detect.v1"
	LocalEngineInitDefinition   = "local-engine-init.v1"
)

type DetectedEngine struct {
	Family           string   `json:"family"`
	Executable       string   `json:"executable"`
	WorkingDirectory string   `json:"working_directory"`
	RuntimeRoots     []string `json:"runtime_roots" strict:"nonempty"`
	ModelsRoot       *string  `json:"models_root"`
	DataDir          *string  `json:"data_dir,omitempty"`
	Version          *string  `json:"version,omitempty"`
	ModelConfigs     []string `json:"model_configs,omitempty"`
	Label            string   `json:"label"`
}

type EngineDetectResult struct {
	Definition        string           `json:"definition"`
	Candidates        []DetectedEngine `json:"candidates"`
	ModelRequestsSent int              `json:"model_requests_sent"`
}

type InitInstallationResult struct {
	Definition        string          `json:"definition"`
	Out               string          `json:"out"`
	Family            string          `json:"family"`
	Installation      json.RawMessage `json:"installation" strict:"nonnull"`
	Verified          bool            `json:"verified"`
	ModelRequestsSent int             `json:"model_requests_sent"`
}

func ParseEngineDetect(raw []byte) (EngineDetectResult, error) {
	invalid := errors.New("invalid engine detect result")
	data, err := unwrapStrictCommandDetails(raw, "engine detect", "detected", true)
	if err != nil {
		return EngineDetectResult{}, invalid
	}
	var out EngineDetectResult
	if err := decodeStrictShape(data, &out); err != nil ||
		out.Definition != LocalEngineDetectDefinition || out.ModelRequestsSent != 0 {
		return EngineDetectResult{}, invalid
	}
	for _, c := range out.Candidates {
		if !validDetectedEngine(c) {
			return EngineDetectResult{}, invalid
		}
	}
	return out, nil
}

func validDetectedEngine(c DetectedEngine) bool {
	if !localFamily(c.Family) || !candidatePath(c.Executable) || !candidatePath(c.WorkingDirectory) || !candidateText(c.Label) {
		return false
	}
	for _, root := range c.RuntimeRoots {
		if !candidatePath(root) {
			return false
		}
	}
	if c.ModelsRoot != nil && (c.Family != "lmstudio" || !candidatePath(*c.ModelsRoot)) {
		return false
	}
	if c.DataDir != nil && (!IsStrataServerFamily(c.Family) || !candidatePath(*c.DataDir)) {
		return false
	}
	if c.Version != nil && (!IsStrataServerFamily(c.Family) || !candidateText(*c.Version)) {
		return false
	}
	if c.ModelConfigs != nil {
		if !IsStrataServerFamily(c.Family) {
			return false
		}
		for _, cfg := range c.ModelConfigs {
			if !candidatePath(cfg) {
				return false
			}
		}
	}
	return true
}

func ParseInitInstallation(raw []byte) (InitInstallationResult, error) {
	invalid := errors.New("invalid engine init-installation result")
	data, err := unwrapStrictCommandDetails(raw, "engine init-installation", "prepared", true)
	if err != nil {
		return InitInstallationResult{}, invalid
	}
	var out InitInstallationResult
	if err := decodeStrictShape(data, &out); err != nil ||
		out.Definition != LocalEngineInitDefinition || !candidatePath(out.Out) || !localFamily(out.Family) || out.ModelRequestsSent != 0 {
		return InitInstallationResult{}, invalid
	}
	var decl struct {
		Definition string `json:"definition"`
		Family     string `json:"family"`
	}
	trimmedDecl := bytes.TrimSpace(out.Installation)
	if len(trimmedDecl) == 0 || trimmedDecl[0] != '{' ||
		json.Unmarshal(trimmedDecl, &decl) != nil ||
		decl.Definition != "local-engine-installation.v1" || decl.Family != out.Family {
		return InitInstallationResult{}, invalid
	}
	out.Installation = trimmedDecl
	return out, nil
}
