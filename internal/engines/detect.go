package engines

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
)

// DetectOptions configures read-only local engine detection.
type DetectOptions struct {
	ExtraPaths []string
}

// DetectExecution holds the structured command result for engine detect.
type DetectExecution struct {
	ExitCode     int
	Status       string
	Completeness string
	Limitations  []string
	Details      map[string]any
}

type detectEnv struct {
	home     string
	cwd      string
	system   string
	getenv   func(string) string
	lookPath func(string) string
	stdLlama []string
	stdOMLX  []string
}

type venvTarget struct {
	dir       string
	preferred string
}

type deferredOMLX struct {
	omlxPath string
	venvRoot string
}

type dedupeKey struct {
	family string
	target string
}

var (
	defaultStandardLlamaPaths = []string{
		"/opt/homebrew/bin/llama-server",
		"/usr/local/bin/llama-server",
	}
	defaultStandardOMLXPaths = []string{
		"/Applications/oMLX.app/Contents/MacOS/omlx-cli",
		"/opt/homebrew/bin/omlx",
		"/usr/local/bin/omlx",
	}
	pythonPackageFamilies = []string{"mlx-lm", "vllm", "omlx"}
	toolVenvRoots         = [][]string{
		{".local", "share", "uv", "tools"},
		{".local", "pipx", "venvs"},
		{"Library", "Application Support", "pipx", "venvs"},
		{".venvs"},
		{"venvs"},
		{"miniconda3", "envs"},
		{"anaconda3", "envs"},
		{"miniforge3", "envs"},
		{"mambaforge", "envs"},
	}
)

// Detect probes common local engine binaries, Python venvs, and PolyStrata/Strata layouts read-only.
func Detect(ctx context.Context, opts DetectOptions) (*DetectExecution, error) {
	if ctx != nil && ctx.Err() != nil {
		return &DetectExecution{
			ExitCode:     130,
			Status:       "interrupted",
			Completeness: "incomplete",
			Limitations:  []string{"cancelled"},
		}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return detectIOError(), nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return detectIOError(), nil
	}
	sys, _ := currentPlatform()
	env := detectEnv{
		home:     home,
		cwd:      cwd,
		system:   sys,
		getenv:   os.Getenv,
		lookPath: defaultLookPath,
		stdLlama: defaultStandardLlamaPaths,
		stdOMLX:  defaultStandardOMLXPaths,
	}
	details := detectLocalEngines(opts.ExtraPaths, env)
	return &DetectExecution{
		ExitCode:     0,
		Status:       "detected",
		Completeness: "complete",
		Limitations:  []string{},
		Details:      details,
	}, nil
}

func detectIOError() *DetectExecution {
	return &DetectExecution{
		ExitCode:     4,
		Status:       "error",
		Completeness: "incomplete",
		Limitations:  []string{"io_error"},
	}
}

func defaultLookPath(name string) string {
	p, err := exec.LookPath(name)
	if err != nil && !errors.Is(err, exec.ErrDot) {
		return ""
	}
	return p
}

func detectLocalEngines(extraPaths []string, env detectEnv) map[string]any {
	extraLlama, extraOMLX, extraVenvs := collectExtraTargets(extraPaths)
	candidates := make([]map[string]any, 0)
	seenBinaries := map[dedupeKey]bool{}

	llamaList := make([]string, 0, len(env.stdLlama)+len(extraLlama))
	llamaList = append(llamaList, env.stdLlama...)
	llamaList = append(llamaList, extraLlama...)
	scanStandaloneFamily("llama-cpp", llamaList, "llama-server", env, seenBinaries, &candidates)

	venvTargets := make([]venvTarget, 0, len(extraVenvs)+16)
	venvTargets = append(venvTargets, extraVenvs...)
	for _, k := range []string{"VIRTUAL_ENV", "CONDA_PREFIX"} {
		if v := env.getenv(k); v != "" {
			venvTargets = append(venvTargets, venvTarget{dir: v})
		}
	}
	venvTargets = append(venvTargets,
		venvTarget{dir: filepath.Join(env.cwd, ".venv")},
		venvTarget{dir: filepath.Join(env.cwd, "venv")},
	)
	for _, parts := range toolVenvRoots {
		parent := filepath.Join(append([]string{env.home}, parts...)...)
		for _, child := range childDirs(parent, "", true) {
			venvTargets = append(venvTargets, venvTarget{dir: child})
		}
	}
	venvTargets = append(venvTargets, collectWhichVenvTargets(env)...)

	standaloneOMLX, deferred := partitionOMLXCandidates(env, extraOMLX, &venvTargets)
	seenVenvs := map[dedupeKey]bool{}
	for _, vt := range venvTargets {
		probePythonVenv(vt.dir, vt.preferred, env.system, seenVenvs, &candidates)
	}
	standaloneOMLX = append(standaloneOMLX, unresolvedDeferredOMLX(deferred, seenVenvs)...)
	scanStandaloneFamily("omlx", standaloneOMLX, "", env, seenBinaries, &candidates)

	seenPolystrata := map[dedupeKey]bool{}
	for _, pt := range collectPolystrataTargets(extraPaths, env.home, env.cwd, env.getenv("POLYSTRATA_ROOT"), env.system) {
		probePolystrataRoot(pt.root, pt.preferred, env.system, env.getenv, seenPolystrata, &candidates)
	}

	sort.Slice(candidates, func(i, j int) bool {
		fi, _ := candidates[i]["family"].(string)
		fj, _ := candidates[j]["family"].(string)
		if fi != fj {
			return fi < fj
		}
		ei, _ := candidates[i]["executable"].(string)
		ej, _ := candidates[j]["executable"].(string)
		return ei < ej
	})
	return map[string]any{
		"definition":          detectDefinition,
		"candidates":          candidates,
		"model_requests_sent": 0,
	}
}

func isStandaloneExecutable(p string) (string, bool) {
	resolved, ok := safeResolve(p)
	if !ok || !isRegularFile(resolved) {
		return "", false
	}
	return resolved, true
}

func scanStandaloneFamily(
	family string,
	paths []string,
	whichName string,
	env detectEnv,
	seen map[dedupeKey]bool,
	out *[]map[string]any,
) {
	all := paths
	if whichName != "" {
		if wp := env.lookPath(whichName); wp != "" {
			all = append(append([]string(nil), paths...), wp)
		}
	}
	for _, p := range all {
		resolved, ok := isStandaloneExecutable(p)
		if !ok {
			continue
		}
		key := dedupeKey{family: family, target: resolved}
		if seen[key] {
			continue
		}
		seen[key] = true
		*out = append(*out, map[string]any{
			"family":            family,
			"executable":        resolved,
			"working_directory": filepath.Dir(resolved),
			"runtime_roots":     binaryRuntimeRoots(p, resolved),
			"label":             fmt.Sprintf("%s · %s", family, resolved),
		})
	}
}

func partitionOMLXCandidates(
	env detectEnv,
	extraOMLX []string,
	venvTargets *[]venvTarget,
) ([]string, []deferredOMLX) {
	rawPaths := make([]string, 0, 1+len(env.stdOMLX)+len(extraOMLX)+2)
	rawPaths = append(rawPaths, filepath.Join(env.home, ".omlx", "bin", "omlx"))
	rawPaths = append(rawPaths, env.stdOMLX...)
	rawPaths = append(rawPaths, extraOMLX...)
	for _, cmdName := range []string{"omlx", "omlx-cli"} {
		if wp := env.lookPath(cmdName); wp != "" {
			rawPaths = append(rawPaths, wp)
		}
	}
	var standalone []string
	var deferred []deferredOMLX
	for _, omlxPath := range rawPaths {
		resolved, ok := isStandaloneExecutable(omlxPath)
		if !ok {
			continue
		}
		if vt, ok := omlxScriptVenv(omlxPath, resolved); ok {
			*venvTargets = append(*venvTargets, vt)
			deferred = append(deferred, deferredOMLX{omlxPath: omlxPath, venvRoot: vt.dir})
		} else {
			standalone = append(standalone, omlxPath)
		}
	}
	return standalone, deferred
}

func unresolvedDeferredOMLX(deferred []deferredOMLX, seenVenvs map[dedupeKey]bool) []string {
	var fallback []string
	for _, item := range deferred {
		resolvedVenv, ok := safeResolve(item.venvRoot)
		if !ok || !seenVenvs[dedupeKey{family: "omlx", target: resolvedVenv}] {
			fallback = append(fallback, item.omlxPath)
		}
	}
	return fallback
}
