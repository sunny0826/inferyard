package inferyard

import (
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type ServePlan struct {
	SchemaVersion    int               `json:"schema_version"`
	Argv             []string          `json:"argv" strict:"nonempty"`
	Environment      map[string]string `json:"environment" strict:"empty"`
	WorkingDirectory string            `json:"working_directory"`
	Endpoint         string            `json:"endpoint"`
	ModelPath        string            `json:"model_path"`
	ModelKind        string            `json:"model_kind"`
	ContextSize      int64             `json:"context_size" strict:"pos"`
	Family           string            `json:"family"`
	Adapter          string            `json:"adapter"`
	Local            bool              `json:"local"`
}

var (
	servePlanRequiredKeys = []string{
		"schema_version", "argv", "environment", "working_directory", "endpoint",
		"model_path", "model_kind", "context_size", "family", "adapter", "local",
	}
	servePlanModelKinds = []string{"gguf", "ninfer", "directory", "strata_pack"}
	servePlanFamilies   = []string{"llama-cpp", "mlx-lm", "omlx", "vllm", "polystrata", "strata", "ninfer"}
	servePlanAdapters   = []string{"local_openai_v1", "prism_llama_server_v1"}
)

func validLoopbackEndpoint(raw string) bool {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || raw != "http://"+u.Host {
		return false
	}
	var portStr string
	switch {
	case strings.HasPrefix(u.Host, "127.0.0.1:"):
		portStr = strings.TrimPrefix(u.Host, "127.0.0.1:")
	case strings.HasPrefix(u.Host, "localhost:"):
		portStr = strings.TrimPrefix(u.Host, "localhost:")
	case strings.HasPrefix(u.Host, "[::1]:"):
		portStr = strings.TrimPrefix(u.Host, "[::1]:")
	default:
		return false
	}
	if portStr == "" || strings.HasPrefix(portStr, "0") {
		return false
	}
	for i := range len(portStr) {
		if portStr[i] < '0' || portStr[i] > '9' {
			return false
		}
	}
	port, err := strconv.Atoi(portStr)
	return err == nil && port >= 1 && port <= 65535
}

func ParseServePlan(raw []byte) (ServePlan, error) {
	data, err := validateUniqueJSONObject(raw)
	if err != nil {
		return ServePlan{}, err
	}
	var plan ServePlan
	if err := decodeStrictShape(data, &plan); err != nil {
		return ServePlan{}, errors.New("invalid serve plan fields")
	}
	if plan.SchemaVersion != 3 ||
		!slices.Contains(servePlanModelKinds, plan.ModelKind) ||
		!slices.Contains(servePlanFamilies, plan.Family) ||
		!slices.Contains(servePlanAdapters, plan.Adapter) ||
		!validLoopbackEndpoint(plan.Endpoint) {
		return ServePlan{}, errors.New("invalid serve plan fields")
	}
	return plan, nil
}

func SupportsServePlanSchema(raw []byte) bool {
	data, err := validateUniqueJSONObject(raw)
	if err != nil {
		return false
	}
	var doc struct {
		ID         string                     `json:"$id"`
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(data, &doc) != nil || doc.ID != "urn:local-ai-bench:schema:v3:serve_plan" || doc.Type != "object" {
		return false
	}
	for _, key := range servePlanRequiredKeys {
		if _, ok := doc.Properties[key]; !ok {
			return false
		}
	}
	return true
}
