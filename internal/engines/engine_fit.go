package engines

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"inferyard/internal/embedded"
	"inferyard/internal/evidence"
)

const stateDirEnvVar = "INFERYARD_NODE_STATE_DIR"

// EngineFitEnginesExecution holds the structured command result for engine-fit engines.
type EngineFitEnginesExecution struct {
	ExitCode     int
	Status       string
	Completeness string
	Limitations  []string
	Details      map[string]any
}

// EngineFitEngines materializes the embedded MLX adapter scripts under stateDir
// (defaulting to INFERYARD_NODE_STATE_DIR or ~/.inferyard/node) and returns the
// engine_fit_capabilities.v1 payload.
func EngineFitEngines(ctx context.Context, stateDir string) (*EngineFitEnginesExecution, error) {
	if ctx != nil && ctx.Err() != nil {
		return &EngineFitEnginesExecution{
			ExitCode:     130,
			Status:       "interrupted",
			Completeness: "incomplete",
			Limitations:  []string{"cancelled"},
		}, nil
	}
	resolvedStateDir, err := resolveStateDir(stateDir)
	if err != nil {
		return &EngineFitEnginesExecution{
			ExitCode:     4,
			Status:       "error",
			Completeness: "incomplete",
			Limitations:  []string{"io_error"},
		}, nil
	}
	mat, err := embedded.MaterializeMLX(resolvedStateDir)
	if err != nil {
		return &EngineFitEnginesExecution{
			ExitCode:     4,
			Status:       "error",
			Completeness: "incomplete",
			Limitations:  []string{"io_error"},
		}, nil
	}
	return &EngineFitEnginesExecution{
		ExitCode:     0,
		Status:       "listed",
		Completeness: "complete",
		Limitations:  []string{},
		Details: map[string]any{
			"schema_version":                   evidence.SchemaVersion,
			"definition":                       "engine_fit_capabilities.v1",
			"diagnostic":                       true,
			"performance_comparison_qualified": false,
			"engines": []any{
				map[string]any{
					"id":          "vllm",
					"platforms":   []string{"Linux", "Darwin"},
					"model_kind":  "directory",
					"execution":   "available",
					"idle_source": "/metrics",
				},
				map[string]any{
					"id":          "llama-cpp",
					"platforms":   []string{"Linux", "Darwin", "Windows"},
					"model_kind":  "gguf",
					"execution":   "available",
					"idle_source": "/metrics",
					"requirement": "externally_started_single_model_llama_server_with_metrics",
				},
				map[string]any{
					"id":            "mlx-lm",
					"platforms":     []string{"Darwin"},
					"model_kind":    "directory",
					"execution":     "controlled_service_required",
					"idle_source":   "/metrics",
					"server_script": mat.DiagnosticPath,
					"requirement":   "operator_starts_installed_script_in_separate_mlx_environment",
				},
				map[string]any{
					"id":          "ollama",
					"platforms":   []string{},
					"model_kind":  "gguf",
					"execution":   "blocked",
					"idle_source": nil,
					"reason":      "ollama_service_idle_observation_unavailable",
					"scope":       "tool_observation_gap_not_hardware_or_model_incompatibility",
				},
			},
		},
	}, nil
}

func resolveStateDir(raw string) (string, error) {
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		return expandUserPath(trimmed)
	}
	if configured := strings.TrimSpace(os.Getenv(stateDirEnvVar)); configured != "" {
		return expandUserPath(configured)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return expandUserPath(filepath.Join(home, ".inferyard", "node"))
}

func expandUserPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve user home dir: %w", err)
		}
		if p == "~" {
			p = home
		} else {
			p = filepath.Join(home, p[2:])
		}
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve absolute state dir: %w", err)
	}
	return filepath.Clean(abs), nil
}
