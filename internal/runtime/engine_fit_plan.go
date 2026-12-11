package runtime

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/reporting"
)

const (
	// EngineFitDefaultMaxTokens is the default max_tokens for engine-fit plan.
	EngineFitDefaultMaxTokens = 128
	// EngineFitDefaultTimeoutSeconds is the default per-request timeout for engine-fit plan.
	EngineFitDefaultTimeoutSeconds = 60.0
	// EngineFitDefaultRepetitions is the default case repetition count for engine-fit plan.
	EngineFitDefaultRepetitions = 1
	// EngineFitDefaultMinFreeMemoryMiB is the default minimum free memory guard (512 MiB).
	EngineFitDefaultMinFreeMemoryMiB int64 = 512
	// EngineFitMinFreeDiskBytes is the fixed minimum free disk threshold (256 MiB).
	EngineFitMinFreeDiskBytes int64 = 256 * 1024 * 1024
)

var (
	efDiagnosticEngines = map[string]bool{
		"vllm": true, "llama-cpp": true, "mlx-lm": true,
		"ollama": true, "polystrata": true, "strata": true,
	}
	efLegacyPlanEngines = map[string]bool{"vllm": true}
	efCaseIDPattern     = regexp.MustCompile(`\A[A-Za-z0-9][A-Za-z0-9_.-]{0,63}\z`)
)

// EngineFitPlanOptions configures PrepareEngineFitPlan and WriteEngineFitPlan.
type EngineFitPlanOptions struct {
	ModelPath                string
	Engines                  []string
	PromptsPath              string
	MaxTokens                *int
	RequestTimeoutSeconds    *float64
	Repetitions              *int
	MinFreeMemoryMiB         *int64
	MemoryStopOverrideReason *string
	OutDir                   string

	// Optional test seam.
	HostIdentityFn func() (map[string]any, error)
}

// EngineFitDefaultCases returns a fresh copy of the built-in diagnostic prompt cases.
func EngineFitDefaultCases() []map[string]any {
	return []map[string]any{
		{"id": "arithmetic", "prompt": "What is 17 + 25? Reply with only the integer."},
		{"id": "json", "prompt": `Return only valid JSON with key "status" and value "ok".`},
		{"id": "chinese", "prompt": "请用一句中文解释什么是本地推理。"},
	}
}

func efContractErr(field string) error {
	return &evidence.ContractError{Field: "engine_fit." + field, Reason: "invalid diagnostic input"}
}

func efCheckOverrideReason(reason string) error {
	if strings.TrimSpace(reason) == "" || !utf8.ValidString(reason) || len(reason) > 1024 {
		return efContractErr("memory_stop_override_reason")
	}
	return nil
}

func efLoadPromptsFile(rawPath string) ([]map[string]any, error) {
	if rawPath == "" || strings.ContainsRune(rawPath, 0) {
		return nil, evidence.NewEvidenceError("invalid_json_evidence")
	}
	resolved, err := evidence.ResolvePath(rawPath)
	if err != nil {
		return nil, evidence.NewEvidenceError("invalid_json_evidence")
	}
	raw, err := os.ReadFile(resolved)
	if err != nil || !utf8.Valid(raw) || efHasLoneSurrogate(raw) {
		return nil, evidence.NewEvidenceError("invalid_json_evidence")
	}
	decoded, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, evidence.NewEvidenceError("invalid_json_evidence")
	}
	items, ok := decoded.([]any)
	if !ok {
		return nil, efContractErr("cases")
	}
	out := make([]map[string]any, len(items))
	for i, item := range items {
		m, okM := item.(map[string]any)
		if !okM || m == nil {
			return nil, efContractErr("case")
		}
		out[i] = m
	}
	return out, nil
}

func efValidateCasesInput(cases []map[string]any) error {
	if len(cases) < 1 || len(cases) > 1000 {
		return efContractErr("cases")
	}
	seen := make(map[string]bool, len(cases))
	for _, c := range cases {
		if len(c) != 2 {
			return efContractErr("case")
		}
		id, okID := c["id"].(string)
		prompt, okP := c["prompt"].(string)
		if !okID || !okP {
			return efContractErr("case")
		}
		if !efCaseIDPattern.MatchString(id) || seen[id] {
			return efContractErr("case.id")
		}
		if !utf8.ValidString(prompt) || len(prompt) == 0 || len(prompt) > 65536 {
			return efContractErr("case.prompt")
		}
		seen[id] = true
	}
	return nil
}

// PrepareEngineFitPlan validates inputs and builds a frozen engine-fit plan document
// (engine_fit_plan.v1, v2, or v4), matching cli/src/inferyard/config/engine_fit.py:prepare
// without writing to disk.
func PrepareEngineFitPlan(ctx context.Context, opts EngineFitPlanOptions) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.OutDir == "" || strings.ContainsRune(opts.OutDir, 0) {
		return nil, efContractErr("out")
	}
	trimmedOut := efTrimTrailingSep(opts.OutDir)
	if _, err := os.Lstat(trimmedOut); err == nil || !errors.Is(err, os.ErrNotExist) {
		return nil, efContractErr("out")
	}
	if opts.ModelPath == "" || strings.ContainsRune(opts.ModelPath, 0) {
		return nil, &evidence.PreflightError{Code: "engine_fit_model_unreadable"}
	}
	cases := EngineFitDefaultCases()
	if opts.PromptsPath != "" {
		var err error
		cases, err = efLoadPromptsFile(opts.PromptsPath)
		if err != nil {
			return nil, err
		}
	}
	if err := efValidateCasesInput(cases); err != nil {
		return nil, err
	}

	maxTokens := EngineFitDefaultMaxTokens
	if opts.MaxTokens != nil {
		maxTokens = *opts.MaxTokens
	}
	if maxTokens < 1 || maxTokens > 8192 {
		return nil, efContractErr("max_tokens")
	}
	reps := EngineFitDefaultRepetitions
	if opts.Repetitions != nil {
		reps = *opts.Repetitions
	}
	if reps < 1 || reps > 1000 || len(cases)*reps > 1000 {
		return nil, efContractErr("repetitions")
	}
	timeout := EngineFitDefaultTimeoutSeconds
	if opts.RequestTimeoutSeconds != nil {
		timeout = *opts.RequestTimeoutSeconds
	}
	if math.IsNaN(timeout) || math.IsInf(timeout, 0) || timeout <= 0 || timeout > 600 {
		return nil, efContractErr("request_timeout")
	}
	minMemMiB := EngineFitDefaultMinFreeMemoryMiB
	if opts.MinFreeMemoryMiB != nil {
		minMemMiB = *opts.MinFreeMemoryMiB
	}
	if minMemMiB < 64 || minMemMiB > (int64(1)<<40) {
		return nil, efContractErr("min_free_memory_mib")
	}
	if opts.MemoryStopOverrideReason != nil {
		if err := efCheckOverrideReason(*opts.MemoryStopOverrideReason); err != nil {
			return nil, err
		}
	}

	modelInfo, modelStatErr := os.Stat(opts.ModelPath)
	modelIsDir := modelStatErr == nil && modelInfo.IsDir()
	engines := opts.Engines
	if len(engines) == 0 {
		if modelIsDir {
			engines = []string{"vllm"}
		} else {
			engines = []string{"llama-cpp"}
		}
	} else {
		engines = append([]string(nil), engines...)
	}
	seenEng := make(map[string]bool, len(engines))
	hasNonLegacy := false
	for _, e := range engines {
		if !efDiagnosticEngines[e] || seenEng[e] {
			return nil, efContractErr("engines")
		}
		seenEng[e] = true
		if !efLegacyPlanEngines[e] {
			hasNonLegacy = true
		}
	}
	resolvedOut, err := evidence.ResolvePath(opts.OutDir)
	if err != nil {
		return nil, efContractErr("out")
	}
	resolvedModel, err := evidence.ResolvePath(opts.ModelPath)
	if err != nil {
		return nil, &evidence.PreflightError{Code: "engine_fit_model_unreadable"}
	}
	if efPathIsRelativeTo(resolvedOut, resolvedModel) {
		return nil, efContractErr("out_inside_model")
	}

	modern := opts.MemoryStopOverrideReason != nil || !modelIsDir || hasNonLegacy
	definition := "engine_fit_plan.v1"
	if opts.MemoryStopOverrideReason != nil {
		definition = "engine_fit_plan.v4"
	} else if modern {
		definition = "engine_fit_plan.v2"
	}

	var modelDoc map[string]any
	if modern {
		modelDoc, err = platforms.EngineFitModelAssetManifest(opts.ModelPath, "", false)
	} else {
		modelDoc, err = platforms.EngineFitModelManifest(opts.ModelPath, "")
	}
	if err != nil {
		return nil, err
	}
	hostFn := opts.HostIdentityFn
	if hostFn == nil {
		hostFn = platforms.EngineFitHostIdentity
	}
	hostDoc, err := hostFn()
	if err != nil {
		return nil, err
	}

	count := len(cases) * reps
	var minMemBytes any = minMemMiB * (1 << 20)
	params := map[string]any{
		"max_tokens":              maxTokens,
		"temperature":             0,
		"repetitions":             reps,
		"request_timeout_seconds": timeout,
		"min_free_memory_bytes":   minMemBytes,
		"min_free_disk_bytes":     EngineFitMinFreeDiskBytes,
	}
	if opts.MemoryStopOverrideReason != nil {
		params["min_free_memory_bytes"] = nil
		params["memory_stop_override_reason"] = *opts.MemoryStopOverrideReason
	}
	plan := map[string]any{
		"schema_version":           evidence.SchemaVersion,
		"definition":               definition,
		"model":                    modelDoc,
		"host":                     hostDoc,
		"engines":                  engines,
		"cases":                    cases,
		"parameters":               params,
		"request_count":            count,
		"max_request_wall_seconds": float64(count) * timeout,
	}
	planID, err := canonicaljson.Digest(plan, true)
	if err != nil {
		return nil, efContractErr("plan_id")
	}
	plan["plan_id"] = planID
	if _, err := reporting.ValidateEngineFitPlan(plan); err != nil {
		return nil, err
	}
	return plan, nil
}

// WriteEngineFitPlan freezes a diagnostic plan and writes <OutDir>/plan.json atomically.
func WriteEngineFitPlan(ctx context.Context, opts EngineFitPlanOptions) (map[string]any, error) {
	plan, err := PrepareEngineFitPlan(ctx, opts)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := canonicaljson.MarshalCompact(plan)
	if err != nil {
		return nil, evidence.NewEvidenceError("engine_fit_invalid_json")
	}
	resolvedOut, err := evidence.ResolvePath(opts.OutDir)
	if err != nil {
		return nil, efContractErr("out")
	}
	parent := filepath.Dir(resolvedOut)
	if parent != "" && parent != "." && parent != resolvedOut {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return nil, err
		}
	}
	if err := os.Mkdir(resolvedOut, 0o700); err != nil {
		return nil, err
	}
	if err := evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(resolvedOut, "plan.json"), raw, false); err != nil {
		return nil, err
	}
	return plan, nil
}

// ExecuteEngineFitPlan runs WriteEngineFitPlan and returns the structured CLI envelope.
func ExecuteEngineFitPlan(ctx context.Context, opts EngineFitPlanOptions) RunResult {
	if ctx == nil {
		ctx = context.Background()
	}
	plan, err := WriteEngineFitPlan(ctx, opts)
	if err != nil {
		return mapTopLevelError(err)
	}
	evDir := opts.OutDir
	return RunResult{
		ExitCode:     0,
		Status:       "frozen",
		Completeness: "complete",
		EvidenceDir:  &evDir,
		Limitations:  []string{},
		Details:      plan,
	}
}
