package core

import (
	"cmp"
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

type preparedCandidateInputs struct {
	u               UserSettings
	workspace       string
	results         string
	normalizedMode  string
	selected        *registryEntry
	model           string
	probe           InferyardProbe
	instKey         string
	expectedDeclSHA string
	family          string
	port            string
	targets         []preparedBundleTarget
}

func (s *Service) PrepareLocalCandidates(ctx context.Context, req LocalCandidateRequest) ([]CandidateRun, *ApiError) {
	in, failure := s.prepareLocalCandidateInputs(ctx, req)
	if failure != nil {
		return nil, failure
	}
	args, failure := buildConfigCreateArgs(in, req.ServicePID)
	if failure != nil {
		return nil, failure
	}
	cliKey, generation := s.captureCheckGeneration(in.probe)
	out, err := s.exec(ctx, *in.probe.Path, args...)
	if failure := validateConfigCreateOutput(ctx, out, err, in.selected.installation, in.instKey); failure != nil {
		return nil, failure
	}
	inline := parseInlineCandidateDescriptions(out.Stdout, in.targets)
	return s.collectPreparedCandidates(ctx, in, inline, cliKey, generation)
}

func (s *Service) prepareLocalCandidateInputs(ctx context.Context, req LocalCandidateRequest) (preparedCandidateInputs, *ApiError) {
	u := s.userSettings()
	workspace, results := workspaceRoot(u), s.resultsRoot(u)
	if workspace == nil || results == nil || len(req.Bundles) < 1 {
		return preparedCandidateInputs{}, Err("invalid_request")
	}
	normalizedMode, ok := resolveOptionalReasoningMode(req.ReasoningMode, u.ReasoningMode)
	if !ok {
		return preparedCandidateInputs{}, Err("invalid_request")
	}
	selectedEntry, found := findRegistryEntry(s.registry().engines, req.EngineName)
	if !found {
		return preparedCandidateInputs{}, Err("not_found")
	}
	model, failure := s.resourcePath(req.ModelName, false)
	if failure != nil {
		return preparedCandidateInputs{}, failure
	}
	probe := s.probe(u)
	if probe.Status != "ok" {
		return preparedCandidateInputs{}, cliProbeError(probe)
	}
	instKey, expectedDeclSHA, failure := s.checkCachedInstallationEligibility(&selectedEntry)
	if failure != nil {
		return preparedCandidateInputs{}, failure
	}
	port, failure := resolveCandidatePort(req.ServicePID, req.Endpoint)
	if failure != nil {
		return preparedCandidateInputs{}, failure
	}
	targets, failure := resolvePreparedBundleTargets(ctx, *workspace, req.Bundles)
	if failure != nil {
		return preparedCandidateInputs{}, failure
	}
	return preparedCandidateInputs{
		u: u, workspace: *workspace, results: *results, normalizedMode: normalizedMode,
		selected: &selectedEntry, model: model, probe: probe, instKey: instKey,
		expectedDeclSHA: expectedDeclSHA, family: s.resolveEngineFamilyFast(&selectedEntry),
		port: port, targets: targets,
	}, nil
}

func resolveOptionalReasoningMode(reqMode, userMode string) (string, bool) {
	rawMode := cmp.Or(strings.TrimSpace(reqMode), strings.TrimSpace(userMode))
	if rawMode == "" {
		return "", true
	}
	return ParseReasoningMode(rawMode)
}

func (s *Service) checkCachedInstallationEligibility(selected *registryEntry) (string, string, *ApiError) {
	if selected.installation == "" {
		return "", "", nil
	}
	instKey := installationKey(selected.installation)
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	if cached, ok := s.checks[selected.path]; ok && cached.verified && cached.key == instKey {
		if cached.result.State == EngineCheckIneligible {
			return "", "", &ApiError{Code: "local_engine_installation_rejected", Limitations: []string{cached.result.Reason}}
		}
		return instKey, str(cached.result.DeclarationSHA256), nil
	}
	return instKey, "", nil
}

func resolveCandidatePort(servicePID int64, endpoint string) (string, *ApiError) {
	switch {
	case servicePID > 0:
		return localEndpointPort(endpoint)
	case servicePID < 0:
		return "", Err("invalid_request")
	default:
		allocated, err := ChooseFreeLoopbackPort(DefaultBenchmarkPort)
		if err != nil || allocated <= 0 {
			return "", Err("internal_error")
		}
		return strconv.Itoa(allocated), nil
	}
}

func resolvePreparedBundleTargets(ctx context.Context, workspace string, bundles []string) ([]preparedBundleTarget, *ApiError) {
	seen := map[string]bool{}
	targets := make([]preparedBundleTarget, 0, len(bundles))
	for _, bundle := range bundles {
		if ctx.Err() != nil {
			return nil, Err("cancelled")
		}
		if bundle == "" || strings.ContainsAny(bundle, `/\`) || bundle == "." || bundle == ".." || seen[bundle] {
			return nil, Err("invalid_request")
		}
		seen[bundle] = true
		bundlePath, err := Resolve(workspace, filepath.Join("bundles", bundle+".json"))
		if err != nil {
			return nil, Err("invalid_request")
		}
		if info, statErr := os.Stat(bundlePath); statErr != nil || info.IsDir() {
			return nil, Err("invalid_request")
		}
		output, failure := NextOutput(workspace, "candidates", bundle)
		if failure != nil {
			return nil, failure
		}
		targets = append(targets, preparedBundleTarget{bundle: bundle, bundlePath: bundlePath, outputDir: output})
	}
	return targets, nil
}

func buildConfigCreateArgs(in preparedCandidateInputs, servicePID int64) ([]string, *ApiError) {
	args := []string{"config", "create"}
	switch {
	case in.selected.installation != "":
		args = append(args, "--installation", in.selected.installation)
	case runtime.GOOS == "windows":
		if in.selected.receipt == "" {
			return nil, Err("runtime_receipt_missing")
		}
		args = append(args, "--runtime-receipt", in.selected.receipt)
	default:
		args = append(args, "--engine", in.selected.path)
	}
	args = append(args, "--model", in.model, "--results", in.results, "--port", in.port)
	for _, target := range in.targets {
		args = append(args, "--bundle", target.bundlePath, "--out", target.outputDir)
	}
	if in.normalizedMode != "" {
		args = append(args, "--reasoning-mode", in.normalizedMode)
	}
	if servicePID > 0 {
		args = append(args, "--service-pid", strconv.FormatInt(servicePID, 10))
	}
	return args, nil
}

func validateConfigCreateOutput(ctx context.Context, out inferyard.Execution, err error, installation, instKey string) *ApiError {
	if ctx.Err() != nil {
		return Err("cancelled")
	}
	if failure := exitError(out, err); failure != nil {
		if installation != "" && len(failure.Limitations) > 0 && strings.HasPrefix(failure.Limitations[0], "local_engine_") {
			return &ApiError{Code: "local_engine_installation_rejected", Limitations: failure.Limitations}
		}
		return failure
	}
	if out.ExitCode != 0 {
		return Err("cli_error")
	}
	if installation != "" && instKey != installationKey(installation) {
		return Err("local_engine_installation_changed")
	}
	return nil
}

func parseInlineCandidateDescriptions(stdout []byte, targets []preparedBundleTarget) map[string]inferyard.CandidateDescription {
	inline := map[string]inferyard.CandidateDescription{}
	r, parseErr := inferyard.Parse(stdout)
	if parseErr != nil || len(r.Details) == 0 {
		return inline
	}
	var parsed batchCreateDetails
	if json.Unmarshal(r.Details, &parsed) != nil || len(parsed.Candidates) != len(targets) {
		return inline
	}
	for i, item := range parsed.Candidates {
		desc, descErr := inferyard.ParseCandidateDescriptionDetails(item.Description)
		if descErr != nil {
			clear(inline)
			return inline
		}
		inline[filepath.Join(targets[i].outputDir, "candidate.toml")] = desc
	}
	return inline
}

func (s *Service) collectPreparedCandidates(
	ctx context.Context, in preparedCandidateInputs, inline map[string]inferyard.CandidateDescription, cliKey string, generation uint64,
) ([]CandidateRun, *ApiError) {
	family, expectedDeclSHA := in.family, in.expectedDeclSHA
	candidates := make([]CandidateRun, 0, len(in.targets))
	for _, target := range in.targets {
		candidate := filepath.Join(target.outputDir, "candidate.toml")
		desc, failure := s.resolvePreparedDescription(ctx, candidate, in.probe, in.u, inline)
		if failure != nil {
			return nil, failure
		}
		family = cmp.Or(family, desc.Family)
		if !preparedCandidateMatches(desc, family, in.model, expectedDeclSHA) {
			return nil, Err("candidate_mismatch")
		}
		declSHA := desc.Assets.Installation.DeclarationSHA256
		expectedDeclSHA = declSHA
		if in.selected.installation != "" {
			s.cacheInstallationCheck(cliKey, generation, in.selected.path, in.instKey, inferyard.EngineCheck{
				Eligible: true, Family: &desc.Family, DeclarationSHA256: &declSHA, VerificationScope: "installation_runtime_closure_only",
			})
		}
		descCopy := desc
		candidates = append(candidates, CandidateRun{CandidatePath: candidate, Bundle: target.bundle, Family: desc.Family, Description: &descCopy})
	}
	return candidates, nil
}

func (s *Service) resolvePreparedDescription(
	ctx context.Context, candidate string, probe InferyardProbe, u UserSettings, inline map[string]inferyard.CandidateDescription,
) (inferyard.CandidateDescription, *ApiError) {
	if desc, ok := inline[candidate]; ok {
		s.cacheCandidateDescription(candidate, probe, u, desc)
		return desc, nil
	}
	return s.DescribeCandidate(ctx, candidate)
}

func preparedCandidateMatches(desc inferyard.CandidateDescription, family, model, expectedDeclSHA string) bool {
	modelMatches := desc.Assets.Model.Path == model ||
		(inferyard.IsStrataServerFamily(desc.Family) && strings.HasSuffix(strings.ToLower(model), ".json") && filepath.IsAbs(desc.Assets.Model.Path))
	if desc.Family != family || !modelMatches || desc.Assets.Installation == nil {
		return false
	}
	return expectedDeclSHA == "" || desc.Assets.Installation.DeclarationSHA256 == expectedDeclSHA
}
