package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

type LocalCandidateRequest struct {
	ModelName, EngineName string
	Bundles               []string
	ServicePID            int64
	Endpoint              string
	ReasoningEffort       string
	ReasoningMode         string
}

type CandidateRun struct {
	CandidatePath string
	Bundle        string
	Family        string
	Description   *inferyard.CandidateDescription
}

type localCandidateOrigin struct {
	installationPath, installationKey, declarationHash string
}

type preparedBundleTarget struct {
	bundle     string
	bundlePath string
	outputDir  string
}

type batchCreateCandidateItem struct {
	Bundle      string          `json:"bundle"`
	BundleID    string          `json:"bundle_id"`
	Out         string          `json:"out"`
	Candidate   string          `json:"candidate"`
	Description json.RawMessage `json:"description"`
}

type batchCreateDetails struct {
	Family            string                     `json:"family"`
	DeclarationSHA256 string                     `json:"declaration_sha256"`
	Candidates        []batchCreateCandidateItem `json:"candidates"`
}

func readInstallationFamilyFast(installationPath string) string {
	raw, err := os.ReadFile(installationPath)
	if err != nil {
		return ""
	}
	var doc struct {
		Family string `json:"family"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	return strings.TrimSpace(doc.Family)
}

func (s *Service) resolveEngineFamilyFast(selected *registryEntry) string {
	if selected.installation == "" {
		return "llama-cpp"
	}
	key := installationKey(selected.installation)
	s.checkMu.Lock()
	if cached, ok := s.checks[selected.path]; ok && cached.verified && cached.key == key && cached.result.Family != "" {
		fam := cached.result.Family
		s.checkMu.Unlock()
		return fam
	}
	s.checkMu.Unlock()
	if selected.family != "" {
		return selected.family
	}
	if selected.engine.Family != "" {
		return selected.engine.Family
	}
	return readInstallationFamilyFast(selected.installation)
}

func (s *Service) PrepareLocalCandidates(ctx context.Context, req LocalCandidateRequest) ([]CandidateRun, *ApiError) {
	u := s.userSettings()
	workspace := workspaceRoot(u)
	results := s.resultsRoot(u)
	if workspace == nil || results == nil || len(req.Bundles) < 1 {
		return nil, Err("invalid_request")
	}
	rawEffort := strings.TrimSpace(req.ReasoningEffort)
	if rawEffort == "" {
		rawEffort = strings.TrimSpace(u.ReasoningEffort)
	}
	var normalizedEffort string
	if rawEffort != "" {
		var ok bool
		normalizedEffort, ok = ParseReasoningEffort(rawEffort)
		if !ok {
			return nil, Err("invalid_request")
		}
	}
	rawMode := strings.TrimSpace(req.ReasoningMode)
	if rawMode == "" {
		rawMode = strings.TrimSpace(u.ReasoningMode)
	}
	var normalizedMode string
	if rawMode != "" {
		var ok bool
		normalizedMode, ok = ParseReasoningMode(rawMode)
		if !ok {
			return nil, Err("invalid_request")
		}
	}
	var selected *registryEntry
	for _, entry := range s.registry().engines {
		if entry.engine.Name == req.EngineName {
			copyEntry := entry
			selected = &copyEntry
			break
		}
	}
	if selected == nil {
		return nil, Err("not_found")
	}
	model, failure := s.resourcePath(req.ModelName, false)
	if failure != nil {
		return nil, failure
	}
	probe := s.probe(u)
	if probe.Status != "ok" {
		return nil, cliProbeError(probe)
	}

	var instKey string
	var expectedDeclSHA string
	if selected.installation != "" {
		instKey = installationKey(selected.installation)
		s.checkMu.Lock()
		if cached, ok := s.checks[selected.path]; ok && cached.verified && cached.key == instKey {
			if cached.result.State == EngineCheckIneligible {
				reason := cached.result.Reason
				s.checkMu.Unlock()
				return nil, &ApiError{Code: "local_engine_installation_rejected", Limitations: []string{reason}}
			}
			if cached.result.DeclarationSHA256 != nil {
				expectedDeclSHA = *cached.result.DeclarationSHA256
			}
		}
		s.checkMu.Unlock()
	}

	family := s.resolveEngineFamilyFast(selected)
	port := strconv.Itoa(DefaultBenchmarkPort)
	if family == "lmstudio" {
		if req.ServicePID <= 0 {
			return nil, Err("local_engine_lmstudio_background_pid_required")
		}
		port, failure = localEndpointPort(req.Endpoint)
		if failure != nil {
			return nil, failure
		}
	} else if req.ServicePID > 0 {
		port, failure = localEndpointPort(req.Endpoint)
		if failure != nil {
			return nil, failure
		}
	} else if req.ServicePID < 0 {
		return nil, Err("invalid_request")
	} else {
		allocated, err := ChooseFreeLoopbackPort(DefaultBenchmarkPort)
		if err != nil || allocated <= 0 {
			return nil, Err("internal_error")
		}
		port = strconv.Itoa(allocated)
	}

	seen := map[string]bool{}
	targets := make([]preparedBundleTarget, 0, len(req.Bundles))
	for _, bundle := range req.Bundles {
		if ctx.Err() != nil {
			return nil, Err("cancelled")
		}
		if bundle == "" || strings.ContainsAny(bundle, `/\`) || bundle == "." || bundle == ".." || seen[bundle] {
			return nil, Err("invalid_request")
		}
		seen[bundle] = true
		bundlePath, err := Resolve(*workspace, filepath.Join("bundles", bundle+".json"))
		if err != nil {
			return nil, Err("invalid_request")
		}
		if info, statErr := os.Stat(bundlePath); statErr != nil || info.IsDir() {
			return nil, Err("invalid_request")
		}
		output, failure := NextOutput(*workspace, "candidates", bundle)
		if failure != nil {
			return nil, failure
		}
		targets = append(targets, preparedBundleTarget{bundle: bundle, bundlePath: bundlePath, outputDir: output})
	}

	args := []string{"config", "create"}
	if selected.installation != "" {
		args = append(args, "--installation", selected.installation)
	} else if runtime.GOOS == "windows" {
		if selected.receipt == "" {
			return nil, Err("runtime_receipt_missing")
		}
		args = append(args, "--runtime-receipt", selected.receipt)
	} else {
		args = append(args, "--engine", selected.path)
	}
	args = append(args, "--model", model, "--results", *results, "--port", port)
	for _, target := range targets {
		args = append(args, "--bundle", target.bundlePath, "--out", target.outputDir)
	}
	if family == "polystrata" && normalizedEffort != "" && normalizedEffort != ReasoningEffortNone {
		args = append(args, "--reasoning-effort", normalizedEffort)
	} else if family != "polystrata" && normalizedMode != "" {
		args = append(args, "--reasoning-mode", normalizedMode)
	}
	if req.ServicePID > 0 {
		args = append(args, "--service-pid", strconv.FormatInt(req.ServicePID, 10))
	}

	cliKey, generation := s.captureCheckGeneration(probe)
	out, err := s.exec(ctx, *probe.Path, args...)
	if ctx.Err() != nil {
		return nil, Err("cancelled")
	}
	if failure := exitError(out, err); failure != nil {
		if selected.installation != "" && len(failure.Limitations) > 0 && strings.HasPrefix(failure.Limitations[0], "local_engine_") {
			return nil, &ApiError{Code: "local_engine_installation_rejected", Limitations: failure.Limitations}
		}
		return nil, failure
	}
	if out.ExitCode != 0 {
		return nil, Err("cli_error")
	}
	if selected.installation != "" && instKey != installationKey(selected.installation) {
		return nil, Err("local_engine_installation_changed")
	}

	inlineByCandidate := map[string]inferyard.CandidateDescription{}
	var parsed batchCreateDetails
	if r, parseErr := inferyard.Parse(out.Stdout); parseErr == nil && len(r.Details) > 0 {
		if json.Unmarshal(r.Details, &parsed) == nil && len(parsed.Candidates) == len(targets) {
			for i, item := range parsed.Candidates {
				desc, descErr := inferyard.ParseCandidateDescriptionDetails(item.Description)
				if descErr != nil {
					inlineByCandidate = map[string]inferyard.CandidateDescription{}
					break
				}
				candPath := filepath.Join(targets[i].outputDir, "candidate.toml")
				inlineByCandidate[candPath] = desc
			}
		}
	}

	candidates := make([]CandidateRun, 0, len(targets))
	for _, target := range targets {
		candidate := filepath.Join(target.outputDir, "candidate.toml")
		description, ok := inlineByCandidate[candidate]
		if ok {
			s.cacheCandidateDescription(candidate, probe, u, description)
		} else {
			var failure *ApiError
			description, failure = s.DescribeCandidate(ctx, candidate)
			if failure != nil {
				return nil, failure
			}
		}
		if family == "" {
			family = description.Family
		}
		modelMatches := description.Assets.Model.Path == model ||
			(description.Family == "polystrata" && strings.HasSuffix(strings.ToLower(model), ".json") && filepath.IsAbs(description.Assets.Model.Path))
		if description.Family != family || !modelMatches || description.Assets.Installation == nil {
			return nil, Err("candidate_mismatch")
		}
		declSHA := description.Assets.Installation.DeclarationSHA256
		if expectedDeclSHA != "" && declSHA != expectedDeclSHA {
			return nil, Err("candidate_mismatch")
		}
		expectedDeclSHA = declSHA
		originPath := selected.installation
		originKey := instKey
		if originPath == "" {
			originPath = description.Assets.Installation.Path
			originKey = installationKey(originPath)
		}
		if selected.installation != "" {
			s.cacheInstallationCheck(cliKey, generation, selected.path, instKey, inferyard.EngineCheck{
				Eligible:          true,
				Family:            &description.Family,
				DeclarationSHA256: &declSHA,
				VerificationScope: "installation_runtime_closure_only",
			})
		}
		s.mu.Lock()
		if s.candidateOrigins == nil {
			s.candidateOrigins = map[string]localCandidateOrigin{}
		}
		s.candidateOrigins[candidate] = localCandidateOrigin{originPath, originKey, declSHA}
		s.mu.Unlock()
		descCopy := description
		candidates = append(candidates, CandidateRun{
			CandidatePath: candidate,
			Bundle:        target.bundle,
			Family:        description.Family,
			Description:   &descCopy,
		})
	}
	return candidates, nil
}

func localEndpointPort(endpoint string) (string, *ApiError) {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "http" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "" {
		return "", Err("invalid_request")
	}
	if parsed.Hostname() != "127.0.0.1" {
		return "", Err("engine_host_not_loopback")
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil || port < 1 || port > 65535 {
		return "", Err("invalid_request")
	}
	return strconv.Itoa(port), nil
}

func NextOutput(workspace, category, prefix string) (string, *ApiError) {
	if workspace == "" || !ValidDownloadName(prefix) {
		return "", Err("invalid_request")
	}
	for i := 1; i <= 1000; i++ {
		path, err := Resolve(workspace, filepath.Join(category, prefix+"-"+strconv.Itoa(i)))
		if err != nil {
			return "", Err("invalid_request")
		}
		if _, err = os.Lstat(path); os.IsNotExist(err) {
			return path, nil
		} else if err != nil {
			return "", Err("internal_error")
		}
	}
	return "", Err("output_name_exhausted")
}

func validBindingEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return false
	}
	host := u.Hostname()
	if host != "localhost" && !net.ParseIP(host).IsLoopback() {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port > 0 && port <= 65535 && !strings.ContainsRune(endpoint, 0)
}
