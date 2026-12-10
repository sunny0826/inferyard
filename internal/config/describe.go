package config

import (
	"context"
	"os"
	"strings"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/embedded"
	"inferyard/internal/evidence"
)

// DescribeOptions configures optional runtime paths for DescribeCandidate.
type DescribeOptions struct {
	// StateDir overrides the directory where embedded MLX runtime scripts are
	// materialized when normalizing legacy bootstrap.py or remapping missing
	// managed mlx_server.py paths. Defaults to INFERYARD_NODE_STATE_DIR or
	// ~/.inferyard/node when empty.
	StateDir string
}

var pythonInterpreterFlags = map[string]bool{
	"-u": true, "-B": true, "-E": true, "-I": true,
	"-s": true, "-S": true, "-P": true, "-O": true, "-OO": true,
}

func skipPythonFlags(args []string) int {
	cur := 0
	for cur < len(args) && pythonInterpreterFlags[args[cur]] {
		cur++
	}
	return cur
}

func isLegacyBootstrapPath(raw string) bool {
	return strings.HasSuffix(raw, "/data/local_engine/bootstrap.py") ||
		strings.HasSuffix(raw, `\data\local_engine\bootstrap.py`)
}

func materializeMLXForDescribe(stateDir string) (embedded.MLXMaterialized, error) {
	resolvedDir := strings.TrimSpace(stateDir)
	if resolvedDir == "" {
		var err error
		resolvedDir, err = resolveDefaultStateDir()
		if err != nil {
			return embedded.MLXMaterialized{}, err
		}
	}
	return embedded.MaterializeMLX(resolvedDir)
}

func normalizeStartupArgsForDescribe(family string, args []string, stateDir string) ([]string, error) {
	out := append([]string(nil), args...)
	if family != "mlx-lm" && family != "vllm" {
		return out, nil
	}
	skip := skipPythonFlags(out)
	rest := out[skip:]
	if len(rest) >= 2 && isLegacyBootstrapPath(rest[0]) && rest[1] == family {
		tail := rest[2:]
		if family == "vllm" {
			return append([]string{"-m", "vllm.entrypoints.openai.api_server"}, tail...), nil
		}
		mat, err := materializeMLXForDescribe(stateDir)
		if err != nil {
			return nil, err
		}
		return append([]string{mat.FormalPath}, tail...), nil
	}
	if family == "mlx-lm" && len(rest) >= 1 && strings.HasSuffix(strings.ReplaceAll(rest[0], `\`, "/"), "mlx_server.py") {
		if info, err := os.Stat(rest[0]); err == nil && !info.IsDir() {
			return out, nil
		}
		if _, managed := embedded.RemapManagedMLXScript(rest[0], embedded.MLXMaterialized{}); managed {
			mat, err := materializeMLXForDescribe(stateDir)
			if err != nil {
				return nil, err
			}
			if remapped, ok := embedded.RemapManagedMLXScript(rest[0], mat); ok {
				out[skip] = remapped
			}
		}
	}
	return out, nil
}

// DescribeLegacyConfig builds the exact 9-key engine-description.v1 payload
// matching config/local_engines/binding.py:describe_legacy.
func DescribeLegacyConfig(cfg map[string]any) map[string]any {
	model, _ := asMap(cfg["model"])
	eng, _ := asMap(cfg["engine"])
	startupArgs, _ := stringSlice(eng["startup_args"])
	argv := make([]any, 0, 1+len(startupArgs))
	argv = append(argv, stringVal(eng["binary_path"]))
	for _, a := range startupArgs {
		argv = append(argv, a)
	}
	modelKind := "gguf"
	if k, ok := model["kind"].(string); ok && k != "" {
		modelKind = k
	}
	return map[string]any{
		"schema_version": int64(SchemaVersion),
		"definition":     LegacyDescriptionDefinition,
		"adapter":        eng["adapter"],
		"launch": map[string]any{
			"kind":              "direct_process",
			"argv":              argv,
			"working_directory": nil,
			"environment":       nil,
			"ownership":         "operator",
		},
		"assets": map[string]any{
			"engine":   map[string]any{"path": eng["binary_path"], "sha256": eng["binary_sha256"]},
			"model":    map[string]any{"path": model["local_path"], "kind": modelKind},
			"template": map[string]any{"path": model["template_path"], "sha256": model["template_sha256"]},
		},
		"generation":          deepCopyValue(cfg["generation"]),
		"conditions":          deepCopyValue(cfg["conditions"]),
		"endpoint":            deepCopyValue(cfg["endpoint"]),
		"model_requests_sent": int64(0),
	}
}

// DescribeCandidate mirrors config/local_engines/binding.py:describe and
// candidate_batch.py:build_candidate_description, returning either the exact 14-key
// local-engine-description.v2 or 9-key engine-description.v1 payload.
func DescribeCandidate(ctx context.Context, candidatePath string, opts DescribeOptions) (map[string]any, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	loaded, err := LoadConfigWithBundle(candidatePath)
	if err != nil {
		return nil, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	cfg := loaded.Config
	if !IsLocalConfig(cfg) {
		return DescribeLegacyConfig(cfg), nil
	}
	runtimeDoc, _, _, err := InspectLocalAssets(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	inst, _ := asMap(runtimeDoc["installation"])
	declBytes, err := canonicaljson.MarshalCompact(inst)
	if err != nil {
		return nil, err
	}
	declSHA := evidence.SHA256Bytes(declBytes)

	model, _ := asMap(cfg["model"])
	eng, _ := asMap(cfg["engine"])
	ep, _ := asMap(cfg["endpoint"])
	startupArgs, _ := stringSlice(eng["startup_args"])
	normArgs, err := normalizeStartupArgsForDescribe(stringVal(eng["family"]), startupArgs, opts.StateDir)
	if err != nil {
		return nil, err
	}
	argv := make([]any, 0, 1+len(normArgs))
	argv = append(argv, stringVal(inst["executable"]))
	for _, a := range normArgs {
		argv = append(argv, a)
	}
	_, bound := ep["binding_path"]
	return map[string]any{
		"schema_version": int64(SchemaVersion),
		"definition":     LocalDescriptionDefinition,
		"family":         eng["family"],
		"launch": map[string]any{
			"kind":              "direct_process",
			"working_directory": eng["working_directory"],
			"environment":       deepCopyValue(eng["environment"]),
			"ownership":         "operator",
			"argv":              argv,
		},
		"assets": map[string]any{
			"installation": map[string]any{
				"path":               eng["installation_path"],
				"sha256":             eng["installation_sha256"],
				"declaration_sha256": declSHA,
			},
			"model":    map[string]any{"path": model["local_path"], "kind": model["kind"]},
			"template": map[string]any{"path": model["template_path"], "sha256": model["template_sha256"]},
		},
		"generation":               deepCopyValue(cfg["generation"]),
		"conditions":               deepCopyValue(cfg["conditions"]),
		"safety":                   deepCopyValue(cfg["safety"]),
		"endpoint":                 deepCopyValue(cfg["endpoint"]),
		"bound":                    bound,
		"effective_parameters":     nil,
		"effective_template":       nil,
		"effective_unknown_reason": "requires_live_engine_observation",
		"model_requests_sent":      int64(0),
	}, nil
}
