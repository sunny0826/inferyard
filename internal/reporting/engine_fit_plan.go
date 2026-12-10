package reporting

import (
	"math"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const (
	efModelAssetsDef   = "model-assets.v3"
	efMinMemoryDiskB   = int64(64) << 20
	efMaxCasesAndCount = int64(1000)
	efMaxTokensLimit   = int64(8192)
	efMaxPromptBytes   = 65536
	efMaxOverrideBytes = 1024
)

var (
	efLegacyEngines = map[string]bool{"vllm": true}
	efEngines       = map[string]bool{
		"vllm": true, "llama-cpp": true, "mlx-lm": true,
		"ollama": true, "polystrata": true, "strata": true,
	}
	efGGUFEngines = map[string]bool{"llama-cpp": true, "ollama": true}
	efDirEngines  = map[string]bool{"vllm": true, "mlx-lm": true}
	efPlanKeys    = []string{
		"schema_version", "definition", "plan_id", "model", "host",
		"engines", "cases", "parameters", "request_count", "max_request_wall_seconds",
	}
	efPlanDefinitions = []any{"engine_fit_plan.v1", "engine_fit_plan.v2", "engine_fit_plan.v4"}
	efCaseIDRe        = regexp.MustCompile(`\A[A-Za-z0-9][A-Za-z0-9_.-]{0,63}\z`)
)

func efContractErr(field string) error {
	return &evidence.ContractError{Field: "engine_fit." + field, Reason: "invalid diagnostic input"}
}

func efRequirePlanKeys(v any, keys []string, field string) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok || m == nil || len(m) != len(keys) {
		return nil, efContractErr(field)
	}
	for _, k := range keys {
		if _, exists := m[k]; !exists {
			return nil, efContractErr(field)
		}
	}
	return m, nil
}

func efPlanIntRange(v any, low, high int64) (int64, bool) {
	n, ok := strictInt(v)
	if !ok || n < low || n > high {
		return 0, false
	}
	return n, true
}

func efOverrideReason(v any, field string) error {
	s, ok := v.(string)
	if !ok || strings.TrimSpace(s) == "" || !utf8.ValidString(s) || len(s) > efMaxOverrideBytes {
		return efContractErr(field)
	}
	return nil
}

// LoadEngineFitPlan reads and validates a frozen engine-fit plan JSON file,
// matching cli/src/inferyard/config/engine_fit.py:load_plan.
func LoadEngineFitPlan(path string) (map[string]any, error) {
	resolved, err := evidence.ResolvePath(path)
	if err != nil {
		return nil, evidence.NewEvidenceError("invalid_json_evidence")
	}
	raw, err := os.ReadFile(resolved)
	if err != nil || !utf8.Valid(raw) || efHasLoneSurrogateEscape(raw) {
		return nil, evidence.NewEvidenceError("invalid_json_evidence")
	}
	decoded, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, evidence.NewEvidenceError("invalid_json_evidence")
	}
	obj, ok := decoded.(map[string]any)
	if !ok || obj == nil {
		return nil, efContractErr("plan")
	}
	return ValidateEngineFitPlan(obj)
}

// ValidateEngineFitPlan validates an engine-fit plan document (v1, v2, or v4),
// matching cli/src/inferyard/config/engine_fit.py:validate_plan.
func ValidateEngineFitPlan(plan map[string]any) (map[string]any, error) {
	if _, err := efRequirePlanKeys(plan, efPlanKeys, "plan"); err != nil {
		return nil, err
	}
	body := make(map[string]any, len(plan)-1)
	for k, v := range plan {
		if k != "plan_id" {
			body[k] = v
		}
	}
	bodyDigest, err := canonicaljson.Digest(body, true)
	if err != nil || !efIsHex64(plan["plan_id"]) || plan["plan_id"] != bodyDigest {
		return nil, efContractErr("plan_id")
	}
	if err := evidence.RequireCore(plan, "engine-fit plan"); err != nil {
		return nil, err
	}
	if err := evidence.RequireVersion(plan, "definition", efPlanDefinitions, "engine-fit plan"); err != nil {
		return nil, err
	}
	def := plan["definition"].(string)
	memoryOverride := def == "engine_fit_plan.v4"
	modern := def != "engine_fit_plan.v1"

	engines, err := efValidatePlanEngines(plan["engines"], modern)
	if err != nil {
		return nil, err
	}
	model, err := efValidatePlanModel(plan["model"], engines, modern)
	if err != nil {
		return nil, err
	}
	if err := efValidatePlanModelFiles(model, modern); err != nil {
		return nil, err
	}
	host, ok := plan["host"].(map[string]any)
	if !ok || host == nil || !efIsHex64(host["sha256"]) {
		return nil, efContractErr("host")
	}
	cases, err := efValidateCases(plan["cases"])
	if err != nil {
		return nil, err
	}
	if err := efValidatePlanParameters(plan, len(cases), memoryOverride); err != nil {
		return nil, err
	}
	return plan, nil
}

func efValidatePlanEngines(raw any, modern bool) ([]string, error) {
	engines, ok := toStringSlice(raw)
	if !ok || len(engines) < 1 || len(engines) > len(efEngines) {
		return nil, efContractErr("engines")
	}
	supported := efLegacyEngines
	if modern {
		supported = efEngines
	}
	seen := make(map[string]bool, len(engines))
	for _, e := range engines {
		if !supported[e] || seen[e] {
			return nil, efContractErr("engines")
		}
		seen[e] = true
	}
	return engines, nil
}

func efValidatePlanModel(raw any, engines []string, modern bool) (map[string]any, error) {
	model, ok := raw.(map[string]any)
	if !ok || model == nil {
		return nil, efContractErr("model")
	}
	modelKeys := []string{"path", "files"}
	if modern {
		modelKeys = append(modelKeys, "kind")
	}
	kindStr, _ := model["kind"].(string)
	_, hasDef := model["definition"]
	if modern && kindStr == "directory" && !hasDef {
		return nil, &evidence.UnsupportedFormatError{
			Artifact:        "model-assets",
			SavedVersion:    "unversioned",
			SupportedLabels: []string{efModelAssetsDef},
			Message:         "unsupported_format",
		}
	}
	if hasDef {
		if !modern || kindStr != "directory" {
			return nil, efContractErr("model.definition")
		}
		if err := evidence.RequireVersion(model, "definition", []any{efModelAssetsDef}, "model-assets"); err != nil {
			return nil, err
		}
		modelKeys = append(modelKeys, "definition")
	}
	if _, err := efRequirePlanKeys(model, modelKeys, "model"); err != nil {
		return nil, err
	}
	if modern {
		if kindStr != "directory" && kindStr != "gguf" {
			return nil, efContractErr("model.kind")
		}
		allowed := efDirEngines
		if kindStr == "gguf" {
			allowed = efGGUFEngines
		}
		for _, e := range engines {
			if !allowed[e] {
				return nil, efContractErr("engine_asset_kind")
			}
		}
	}
	pathStr, ok := model["path"].(string)
	if !ok || (!efIsPurePosixAbs(pathStr) && !efIsPureWindowsAbs(pathStr)) {
		return nil, efContractErr("model.path")
	}
	return model, nil
}

func efIsValidRelativeModelFile(v any) bool {
	name, ok := v.(string)
	if !ok || name == "" || strings.Contains(name, `\`) || efIsPurePosixAbs(name) {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func efValidatePlanModelFiles(model map[string]any, modern bool) error {
	files, ok := sliceOfAnyMaps(model["files"])
	if !ok || len(files) == 0 {
		return efContractErr("model.files")
	}
	names := make([]string, 0, len(files))
	for _, entry := range files {
		if _, err := efRequirePlanKeys(entry, []string{"path", "size", "mtime_ns"}, "model.file"); err != nil {
			return err
		}
		if !efIsValidRelativeModelFile(entry["path"]) {
			return efContractErr("model.file.path")
		}
		if _, ok := efPlanIntRange(entry["size"], 0, math.MaxInt64); !ok {
			return efContractErr("model.file")
		}
		if _, ok := efPlanIntRange(entry["mtime_ns"], 0, math.MaxInt64); !ok {
			return efContractErr("model.file")
		}
		names = append(names, entry["path"].(string))
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			return efContractErr("model.files")
		}
	}
	if modern && model["kind"] == "gguf" {
		baseName, suffix := efModelBaseAndSuffix(model["path"].(string))
		if len(files) != 1 || names[0] != baseName || strings.ToLower(suffix) != ".gguf" {
			return efContractErr("model.file")
		}
	}
	return nil
}

func efValidateCases(raw any) ([]map[string]any, error) {
	cases, ok := sliceOfAnyMaps(raw)
	if !ok || len(cases) < 1 || int64(len(cases)) > efMaxCasesAndCount {
		return nil, efContractErr("cases")
	}
	seen := make(map[string]bool, len(cases))
	for _, c := range cases {
		if _, err := efRequirePlanKeys(c, []string{"id", "prompt"}, "case"); err != nil {
			return nil, err
		}
		id, ok := c["id"].(string)
		if !ok || !efCaseIDRe.MatchString(id) {
			return nil, efContractErr("case.id")
		}
		prompt, ok := c["prompt"].(string)
		if !ok || !utf8.ValidString(prompt) || len(prompt) == 0 || len(prompt) > efMaxPromptBytes {
			return nil, efContractErr("case.prompt")
		}
		if seen[id] {
			return nil, efContractErr("case.id")
		}
		seen[id] = true
	}
	return cases, nil
}

func efValidatePlanParameters(plan map[string]any, caseCount int, memoryOverride bool) error {
	paramKeys := []string{
		"max_tokens", "temperature", "repetitions", "request_timeout_seconds",
		"min_free_memory_bytes", "min_free_disk_bytes",
	}
	if memoryOverride {
		paramKeys = append(paramKeys, "memory_stop_override_reason")
	}
	params, err := efRequirePlanKeys(plan["parameters"], paramKeys, "parameters")
	if err != nil {
		return err
	}
	if _, ok := efPlanIntRange(params["max_tokens"], 1, efMaxTokensLimit); !ok {
		return efContractErr("max_tokens")
	}
	if temp, ok := strictInt(params["temperature"]); !ok || temp != 0 {
		return efContractErr("plan")
	}
	reps, ok := efPlanIntRange(params["repetitions"], 1, efMaxCasesAndCount)
	if !ok {
		return efContractErr("repetitions")
	}
	timeout, ok := efStrictFiniteFloat(params["request_timeout_seconds"])
	if !ok || timeout <= 0 || timeout > 600 {
		return efContractErr("request_timeout_seconds")
	}
	if memoryOverride {
		if err := efOverrideReason(params["memory_stop_override_reason"], "memory_stop_override_reason"); err != nil {
			return err
		}
		if params["min_free_memory_bytes"] != nil {
			return efContractErr("memory_safety")
		}
	} else if _, ok := efPlanIntRange(params["min_free_memory_bytes"], efMinMemoryDiskB, math.MaxInt64); !ok {
		return efContractErr("memory")
	}
	if _, ok := efPlanIntRange(params["min_free_disk_bytes"], efMinMemoryDiskB, math.MaxInt64); !ok {
		return efContractErr("disk")
	}
	count := int64(caseCount) * reps
	reqCount, ok := efPlanIntRange(plan["request_count"], 1, efMaxCasesAndCount)
	if !ok || reqCount != count {
		return efContractErr("request_count")
	}
	budget, ok := efStrictFiniteFloat(plan["max_request_wall_seconds"])
	if !ok || budget != float64(count)*timeout {
		return efContractErr("max_request_wall_seconds")
	}
	return nil
}

func efIsPurePosixAbs(p string) bool { return strings.HasPrefix(p, "/") }

func efIsPureWindowsAbs(p string) bool {
	if len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) &&
		p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	if len(p) < 5 || !efIsWinSep(p[0]) || !efIsWinSep(p[1]) || efIsWinSep(p[2]) {
		return false
	}
	i := 2
	for i < len(p) && !efIsWinSep(p[i]) {
		i++
	}
	return i < len(p)-1 && !efIsWinSep(p[i+1])
}

func efIsWinSep(b byte) bool { return b == '\\' || b == '/' }

func efModelBaseAndSuffix(p string) (string, string) {
	if efIsPurePosixAbs(p) {
		trimmed := strings.TrimRight(p, "/")
		if trimmed == "" {
			return "", ""
		}
		base := trimmed[strings.LastIndexByte(trimmed, '/')+1:]
		return base, efPathlibSuffix(base)
	}
	trimmed := strings.TrimRight(strings.ReplaceAll(p, "/", `\`), `\`)
	if (len(trimmed) == 2 && trimmed[1] == ':') || (strings.HasPrefix(trimmed, `\\`) && strings.Count(trimmed[2:], `\`) <= 1) {
		return "", ""
	}
	base := trimmed[strings.LastIndexByte(trimmed, '\\')+1:]
	if len(base) >= 2 && base[1] == ':' {
		base = base[2:]
	}
	return base, efPathlibSuffix(base)
}

func efPathlibSuffix(name string) string {
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 || dot == len(name)-1 {
		return ""
	}
	for i := 0; i < dot; i++ {
		if name[i] != '.' {
			return name[dot:]
		}
	}
	return ""
}
