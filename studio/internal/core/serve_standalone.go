package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

type StandaloneStartRequest struct {
	PresetName  string   `json:"preset_name,omitempty"`
	Model       string   `json:"model"`
	Engine      string   `json:"engine"`
	ContextSize int64    `json:"context_size"`
	Port        int      `json:"port,omitempty"`
	LANAccess   bool     `json:"lan_access,omitempty"`
	GPULayers   *int     `json:"gpu_layers,omitempty"`
	Threads     *int     `json:"threads,omitempty"`
	ExtraArgs   []string `json:"extra_args,omitempty"`
}

func sanitizeSlugPart(raw string, limit int) string {
	var b strings.Builder
	prevDash := false
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= limit {
			break
		}
	}
	return cmp.Or(strings.Trim(b.String(), "-"), "item")
}

func standaloneSlug(model, engine string, contextSize int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", model, engine, contextSize)))
	return fmt.Sprintf("%s-%s-%d-%s", sanitizeSlugPart(model, 32), sanitizeSlugPart(engine, 24), contextSize, hex.EncodeToString(sum[:4]))
}

func extractModelDirFromArgs(args []string) string {
	var dir string
	for i := 0; i < len(args); i++ {
		key, val, inline := strings.Cut(args[i], "=")
		if key != "--model-dir" {
			continue
		}
		if !inline && i+1 < len(args) {
			i++
			val = args[i]
		}
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			dir = trimmed
		}
	}
	return dir
}

func omlxServedModelFromPath(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/\\")
	if trimmed == "" {
		return ""
	}
	base := filepath.Base(trimmed)
	if slices.Contains([]string{"", ".", "..", "/", `\`, string(filepath.Separator)}, base) {
		return ""
	}
	return base
}

func defaultServedModelForFamily(family, modelPath string, args []string) string {
	if served := extractServedModelFromArgs(args); served != "" {
		return served
	}
	switch strings.TrimSpace(family) {
	case "mlx-lm":
		return "default_model"
	case "omlx":
		if dir := extractModelDirFromArgs(args); dir != "" {
			if base := omlxServedModelFromPath(dir); base != "" {
				return base
			}
		}
		return omlxServedModelFromPath(modelPath)
	}
	return ""
}

func servePlanToStartup(plan inferyard.ServePlan) Startup {
	var args []string
	if len(plan.Argv) > 1 {
		args = append(args, plan.Argv[1:]...)
	}
	servedModel := defaultServedModelForFamily(plan.Family, plan.ModelPath, args)
	result := Startup{
		Kind: "direct_process", Path: plan.Argv[0], Args: args, Family: plan.Family, Adapter: plan.Adapter,
		Local: plan.Local, WorkingDirectory: plan.WorkingDirectory, Environment: plan.Environment,
		Endpoint: plan.Endpoint, ModelPath: plan.ModelPath, ModelKind: plan.ModelKind,
		ServedModel: servedModel, ContextSize: plan.ContextSize,
	}
	for _, arg := range result.Args {
		if arg == "--no-webui" || strings.HasPrefix(arg, "--no-webui=") {
			result.WebUIDisabled = true
			break
		}
	}
	return result
}

func normalizedPath(p string) string {
	if p == "" {
		return ""
	}
	if eval, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(eval)
	}
	return filepath.Clean(p)
}

func expectedEngineExecutable(eng registryEntry) (string, bool) {
	if eng.installation != "" {
		if decl, ok := readInstallationDecl(eng.installation); ok && decl.Executable != "" {
			return decl.Executable, true
		}
		return "", false
	}
	if runtime.GOOS == "windows" {
		if eng.receipt == "" {
			return "", false
		}
		raw, err := os.ReadFile(eng.receipt)
		if err != nil {
			return "", false
		}
		var rec struct {
			EngineBinary string `json:"engine_binary"`
		}
		if json.Unmarshal(raw, &rec) != nil || rec.EngineBinary == "" {
			return "", false
		}
		return filepath.Join(filepath.Dir(eng.receipt), rec.EngineBinary), true
	}
	return eng.path, eng.path != ""
}

func safeServeDir(workspace, slug string) (string, *ApiError) {
	serveRoot := filepath.Join(workspace, "serve")
	for _, p := range []string{serveRoot, filepath.Join(serveRoot, slug)} {
		if info, err := os.Lstat(p); err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return "", Err("invalid_input")
			}
		} else if !os.IsNotExist(err) {
			return "", Err("invalid_input")
		}
	}
	resolved, err := Resolve(workspace, filepath.Join("serve", slug))
	if err != nil {
		return "", Err("invalid_input")
	}
	return resolved, nil
}

func (s *Service) StartStandalone(ctx context.Context, req StandaloneStartRequest) (EngineState, *ApiError) {
	state, _, apiErr := s.startStandalone(ctx, req, "")
	return state, apiErr
}

func (s *Service) startStandalone(ctx context.Context, req StandaloneStartRequest, sweepID string) (EngineState, Startup, *ApiError) {
	req.Model, req.Engine = strings.TrimSpace(req.Model), strings.TrimSpace(req.Engine)
	state, startup, apiErr := s.launchStandalone(ctx, req, sweepID)
	if apiErr != nil || sweepID != "" || startup.Path == "" {
		return state, startup, apiErr
	}
	_ = s.SaveServicePreset(ServicePreset{
		PresetName: strings.TrimSpace(req.PresetName), Model: req.Model, Engine: req.Engine,
		Port: req.Port, LANAccess: req.LANAccess, ContextSize: req.ContextSize,
		GPULayers: cloneValPtr(req.GPULayers), Threads: cloneValPtr(req.Threads),
		ExtraArgs: append([]string(nil), startup.ExtraArgs...), LastStartedAt: now(),
	})
	return state, startup, nil
}

func (s *Service) launchStandalone(ctx context.Context, req StandaloneStartRequest, sweepID string) (EngineState, Startup, *ApiError) {
	req.Model, req.Engine = strings.TrimSpace(req.Model), strings.TrimSpace(req.Engine)
	if apiErr := validateStandaloneStartRequest(req); apiErr != nil {
		return EngineState{}, Startup{}, apiErr
	}
	if ctx.Err() != nil {
		return EngineState{}, Startup{}, Err("cancelled")
	}

	slug, serviceID := standaloneSlug(req.Model, req.Engine, req.ContextSize), ServiceIDFor(req.Model, req.Engine)
	var (
		u                     UserSettings
		workspace             string
		modelEntry, engEntry  registryEntry
		budget                ServiceMemoryBudget
		occupied              map[int]bool
	)
	earlyState, earlyErr, shouldReturn := func() (EngineState, *ApiError, bool) {
		s.settingsMu.Lock()
		defer s.settingsMu.Unlock()
		if ctx.Err() != nil {
			return EngineState{}, Err("cancelled"), true
		}
		u = s.userSettings()
		w := workspaceRoot(u)
		if w == nil {
			return EngineState{}, Conflict("settings_incomplete"), true
		}
		workspace = *w
		reg := s.registry()
		var mFound, eFound bool
		for i := range reg.models {
			if reg.models[i].model.Name == req.Model {
				modelEntry, mFound = reg.models[i], true
				break
			}
		}
		if !mFound {
			return EngineState{}, Err("not_found"), true
		}
		if !modelEntry.model.Available {
			return EngineState{}, Err("model_unavailable"), true
		}
		for i := range reg.engines {
			if reg.engines[i].engine.Name == req.Engine {
				engEntry, eFound = reg.engines[i], true
				break
			}
		}
		if !eFound {
			return EngineState{}, Err("not_found"), true
		}

		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case s.closing:
			return EngineState{}, Err("service_closing"), true
		case s.deletingAssets > 0:
			return EngineState{}, workspaceBusyError(), true
		case s.localSweepBlocksLocked(sweepID):
			return EngineState{}, Conflict("sweep_active"), true
		case s.runsActiveLocked():
			return EngineState{}, Err("run_active"), true
		case s.orphan != nil:
			return clone(s.orphan.state), Err("engine_orphaned"), true
		case s.orphanedServices[serviceID] != nil:
			return clone(s.orphanedServices[serviceID].state), Err("engine_orphaned"), true
		}
		if existing := s.services[serviceID]; existing != nil && isActiveServiceState(existing.state.State) {
			state := clone(existing.state)
			if state.Candidate == slug && state.LANAccess == req.LANAccess {
				runningPort := cmp.Or(state.Port, portFromEndpoint(state.Endpoint))
				if req.Port == 0 || req.Port == runningPort {
					return state, nil, true
				}
			}
			return state, Err("engine_candidate_mismatch"), true
		}
		if s.preparingServices == nil {
			s.preparingServices = map[string]preparingService{}
		}
		if _, busy := s.preparingServices[serviceID]; busy {
			return EngineState{}, Err("engine_candidate_mismatch"), true
		}
		budget = s.checkServiceMemoryBudgetWithArgsLocked(req.Model, req.Engine, req.ContextSize, req.GPULayers, req.ExtraArgs, reg)
		if budget.Known && !budget.Enough {
			return EngineState{}, &ApiError{
				Code: "insufficient_memory",
				Message: l10n.TRf("core.engine.err.insufficient_memory",
					"required", fmt.Sprintf("%.1f", budget.EstimatedGB), "remaining", fmt.Sprintf("%.1f", budget.RemainingGB)),
				Details: map[string]any{"required_gb": budget.EstimatedGB, "remaining_gb": budget.RemainingGB, "available_gb": budget.AvailableGB, "used_gb": budget.UsedGB},
			}, true
		}
		s.preparingServices[serviceID] = preparingService{estimatedMemoryGB: budget.EstimatedGB, gpuLayers: cloneValPtr(req.GPULayers)}
		occupied = s.occupiedPortsLocked()
		return EngineState{}, nil, false
	}()
	if shouldReturn {
		return earlyState, Startup{}, earlyErr
	}
	defer func() {
		s.mu.Lock()
		delete(s.preparingServices, serviceID)
		s.mu.Unlock()
	}()

	bindHost := "127.0.0.1"
	if req.LANAccess {
		bindHost = "0.0.0.0"
	}
	if req.Port > 0 && (occupied[req.Port] || checkBindPortAvailable(bindHost, req.Port) != nil) {
		return EngineState{}, Startup{}, portInUseError(req.Port)
	}
	serveDir, dirErr := safeServeDir(workspace, slug)
	if dirErr != nil {
		return EngineState{}, Startup{}, dirErr
	}
	planPath, reservedPort := filepath.Join(serveDir, "serve-plan.json"), 0
	defer func() {
		if reservedPort > 0 {
			s.releaseReservedPort(reservedPort)
		}
	}()

	var startup Startup
	reused := false
	if cached, _, cachedPort, ok := loadCachedStandalonePlan(planPath, modelEntry.path, engEntry, req.ContextSize); ok {
		if (req.Port == 0 || req.Port == cachedPort) && s.tryReservePort(bindHost, cachedPort) {
			reservedPort, startup, reused = cachedPort, cached, true
		} else {
			targetPort, portErr := s.reserveStandalonePort(bindHost, req.Port)
			if portErr != nil {
				return EngineState{}, Startup{}, portErr
			}
			reservedPort = targetPort
			if rewritten, ok := rewriteStartupPort(cached, targetPort); ok {
				startup, reused = rewritten, true
			}
		}
	}
	if !reused {
		cliPath, cliErr := s.resolveServeCLI(ctx, u)
		if cliErr != nil {
			return EngineState{}, Startup{}, cliErr
		}
		if ctx.Err() != nil {
			return EngineState{}, Startup{}, Err("cancelled")
		}
		port := reservedPort
		if port == 0 {
			var portErr *ApiError
			if port, portErr = s.reserveStandalonePort(bindHost, req.Port); portErr != nil {
				return EngineState{}, Startup{}, portErr
			}
			reservedPort = port
		}
		args := []string{"serve", "prepare", "--model", modelEntry.path, "--context-size", strconv.FormatInt(req.ContextSize, 10), "--port", strconv.Itoa(port), "--out", serveDir, "--json"}
		switch {
		case engEntry.installation != "":
			args = append(args, "--installation", engEntry.installation)
		case runtime.GOOS == "windows":
			if engEntry.receipt == "" {
				return EngineState{}, Startup{}, Err("runtime_receipt_missing")
			}
			args = append(args, "--runtime-receipt", engEntry.receipt)
		default:
			args = append(args, "--engine", engEntry.path)
		}
		out, execErr := s.exec(ctx, cliPath, args...)
		if ctx.Err() != nil {
			return EngineState{}, Startup{}, Err("cancelled")
		}
		if execErr != nil || out.ExitCode != 0 {
			if parsed, parseErr := inferyard.Parse(out.Stdout); parseErr == nil {
				code := "cli_error"
				if len(parsed.Limitations) > 0 {
					code = parsed.Limitations[0]
				}
				apiErr := Err(code)
				populateCLIExecutionError(apiErr, &parsed, out.Stderr)
				return EngineState{}, Startup{}, apiErr
			}
			detail := summarizeStderr(out.Stderr)
			if detail == "" && execErr != nil {
				detail = sanitizeErrorDetail(execErr.Error())
			}
			return EngineState{}, Startup{}, apiErrorWithDetail("cli_error", detail)
		}
		if !isRegularNonSymlink(planPath) {
			return EngineState{}, Startup{}, Err("cli_error")
		}
		raw, readErr := os.ReadFile(planPath)
		if readErr != nil {
			return EngineState{}, Startup{}, Err("cli_error")
		}
		plan, parseErr := inferyard.ParseServePlan(raw)
		if parseErr != nil {
			return EngineState{}, Startup{}, Err("cli_error")
		}
		startup = servePlanToStartup(plan)
	}
	if ctx.Err() != nil {
		return EngineState{}, Startup{}, Err("cancelled")
	}

	startup = applyStandaloneArgs(startup, req)
	startup, lanErr := applyLANAccess(startup, serveDir, req.LANAccess)
	if lanErr != nil {
		return EngineState{}, Startup{}, lanErr
	}
	startup.ServiceID, startup.EstimatedMemoryGB = serviceID, budget.EstimatedGB
	state, apiErr := s.startManagedServiceLocked(startup, slug, serviceID, reservedPort, workspace)
	if apiErr != nil {
		return state, Startup{}, apiErr
	}
	if reservedPort > 0 {
		s.mu.Lock()
		delete(s.reservedPorts, reservedPort)
		s.mu.Unlock()
		if state.Port != reservedPort {
			releaseProcessPort(reservedPort)
		}
		reservedPort = 0
	}
	s.mu.Lock()
	s.clearExitNoticesForServiceLocked(serviceID, req.Model, req.Engine)
	s.mu.Unlock()
	return state, startup, nil
}

func portInUseError(port int) *ApiError {
	if port > 0 {
		return &ApiError{
			Code: "engine_port_in_use", Message: l10n.TRf("core.engine.err.port_in_use_numbered", "port", strconv.Itoa(port)),
			Details: map[string]any{"port": port},
		}
	}
	return &ApiError{Code: "engine_port_in_use", Message: l10n.TR("core.engine.err.port_in_use")}
}
