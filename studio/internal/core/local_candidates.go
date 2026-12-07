package core

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/inferyard"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type CandidateAssets struct {
	ModelPath          string `json:"model_path"`
	EnginePath         string `json:"engine_path"`
	InstallationSHA256 string `json:"installation_sha256,omitempty"`
}

type LocalCandidateRequest struct {
	ModelName, EngineName string
	Bundles               []string
	ServicePID            int64
	Endpoint              string
	ReasoningMode         string
}

type CandidateRun struct {
	CandidatePath string
	Bundle        string
	Family        string
	Description   *inferyard.CandidateDescription
}

type preparedBundleTarget struct {
	bundle, bundlePath, outputDir string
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

func (s *Service) CandidateAssets(candidate string) (CandidateAssets, *ApiError) {
	desc, failure := s.DescribeCandidate(s.ctx, candidate)
	if failure != nil {
		return CandidateAssets{}, failure
	}
	res := CandidateAssets{ModelPath: desc.Assets.Model.Path}
	if desc.Assets.Installation != nil {
		res.InstallationSHA256 = desc.Assets.Installation.DeclarationSHA256
	} else if desc.Assets.Engine != nil {
		res.EnginePath = desc.Assets.Engine.Path
	}
	return res, nil
}

func (s *Service) candidateEngineArgs(args []string, name, platform string) ([]string, *ApiError) {
	for _, entry := range s.registry().engines {
		if entry.engine.Name != name {
			continue
		}
		if entry.installation != "" {
			return nil, Err("local_engine_requires_explicit_candidate")
		}
		flag, path, opposite := "--engine", entry.path, "--runtime-receipt"
		if platform == "windows" {
			flag, path, opposite = "--runtime-receipt", entry.receipt, "--engine"
			if path == "" {
				return nil, Err("runtime_receipt_missing")
			}
		}
		clean := make([]string, 0, len(args))
		for i := 0; i < len(args); i++ {
			if args[i] == opposite {
				i++
				continue
			}
			clean = append(clean, args[i])
		}
		return resourceArg(clean, flag, path), nil
	}
	return nil, Err("not_found")
}

func (s *Service) candidateFile(candidate string) (string, *ApiError) {
	workspace := workspaceRoot(s.userSettings())
	if workspace == nil {
		return "", Conflict("settings_incomplete")
	}
	path, err := Resolve(*workspace, candidate)
	if err != nil {
		return "", Err("invalid_request")
	}
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		path = filepath.Join(path, "candidate.toml")
	}
	if path, err = Resolve(*workspace, path); err != nil {
		return "", Err("invalid_request")
	}
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		return "", Err("not_found")
	}
	return path, nil
}

func installationsFingerprint(installations []string) string {
	if len(installations) == 0 {
		return ""
	}
	var b strings.Builder
	for _, raw := range installations {
		b.WriteString(raw)
		if st, err := os.Stat(raw); err == nil {
			fmt.Fprintf(&b, ":%d:%d;", st.Size(), st.ModTime().UnixNano())
		} else {
			b.WriteString(":missing;")
		}
	}
	return b.String()
}

func statPair(path string) (size, modTime int64, ok bool) {
	if strings.TrimSpace(path) == "" {
		return 0, 0, true
	}
	st, err := os.Stat(path)
	if err != nil {
		return 0, 0, false
	}
	return st.Size(), st.ModTime().UnixNano(), true
}

func (s *Service) describeCandidate(ctx context.Context, candidate string, useCache bool) (inferyard.CandidateDescription, *ApiError) {
	var result inferyard.CandidateDescription
	path, failure := s.candidateFile(candidate)
	if failure != nil {
		return result, failure
	}
	u := s.userSettings()
	probe := s.probe(u)
	if probe.Status != "ok" {
		return result, cliProbeError(probe)
	}
	if useCache {
		if st, err := os.Stat(path); err == nil {
			cliKey, instKey := *probe.Path+"|"+str(probe.Version), installationsFingerprint(u.EngineInstallations)
			s.caches.mu.Lock()
			entry, ok := s.caches.candidates[path]
			s.caches.mu.Unlock()
			if ok && entry.size == st.Size() && entry.modTime == st.ModTime().UnixNano() && entry.cliKey == cliKey && entry.installsKey == instKey {
				engSz, engMT, engOK := statPair(entry.enginePath)
				modSz, modMT, modOK := statPair(entry.modelPath)
				if engOK && modOK && engSz == entry.engineSize && engMT == entry.engineMTime && modSz == entry.modelSize && modMT == entry.modelMTime {
					return cloneCandidateDescription(entry.desc), nil
				}
			}
		}
	}
	evict := func() {
		s.caches.mu.Lock()
		delete(s.caches.candidates, path)
		s.caches.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	out, err := s.exec(ctx, *probe.Path, "config", "describe", "--candidate", path)
	if ctx.Err() != nil {
		return result, Err("cancelled")
	}
	if failure := exitError(out, err); failure != nil {
		evict()
		return result, failure
	}
	if result, err = inferyard.ParseCandidateDescription(out.Stdout, out.ExitCode); err != nil {
		evict()
		return result, Err("candidate_description_invalid")
	}
	s.cacheCandidateDescription(path, probe, u, result)
	return result, nil
}

func (s *Service) describeCandidateCached(ctx context.Context, candidate string) (inferyard.CandidateDescription, *ApiError) {
	return s.describeCandidate(ctx, candidate, true)
}

func (s *Service) DescribeCandidate(ctx context.Context, candidate string) (inferyard.CandidateDescription, *ApiError) {
	return s.describeCandidate(ctx, candidate, false)
}

func (s *Service) cacheCandidateDescription(path string, probe InferyardProbe, u UserSettings, result inferyard.CandidateDescription) {
	if probe.Path == nil {
		return
	}
	st, statErr := os.Stat(path)
	if statErr != nil {
		return
	}
	engPath := ""
	if result.Assets.Engine != nil {
		engPath = result.Assets.Engine.Path
	}
	modPath := result.Assets.Model.Path
	engSz, engMT, engOK := statPair(engPath)
	modSz, modMT, modOK := statPair(modPath)
	if !engOK || !modOK {
		return
	}
	stored := cachedCandidateDesc{
		size: st.Size(), modTime: st.ModTime().UnixNano(),
		cliKey: *probe.Path + "|" + str(probe.Version), installsKey: installationsFingerprint(u.EngineInstallations),
		enginePath: engPath, engineSize: engSz, engineMTime: engMT,
		modelPath: modPath, modelSize: modSz, modelMTime: modMT, desc: cloneCandidateDescription(result),
	}
	s.caches.mu.Lock()
	if s.caches.candidates == nil {
		s.caches.candidates = map[string]cachedCandidateDesc{}
	}
	if len(s.caches.candidates) >= 256 {
		clear(s.caches.candidates)
	}
	s.caches.candidates[path] = stored
	s.caches.mu.Unlock()
}

func readInstallationFamilyFast(installationPath string) string {
	if decl, ok := readInstallationDecl(installationPath); ok {
		return strings.TrimSpace(decl.Family)
	}
	return ""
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
	return cmp.Or(selected.family, selected.engine.Family, readInstallationFamilyFast(selected.installation))
}

func (s *Service) PrepareLocalCandidates(ctx context.Context, req LocalCandidateRequest) ([]CandidateRun, *ApiError) {
	u := s.userSettings()
	workspace, results := workspaceRoot(u), s.resultsRoot(u)
	if workspace == nil || results == nil || len(req.Bundles) < 1 {
		return nil, Err("invalid_request")
	}
	var normalizedMode string
	if rawMode := cmp.Or(strings.TrimSpace(req.ReasoningMode), strings.TrimSpace(u.ReasoningMode)); rawMode != "" {
		var ok bool
		if normalizedMode, ok = ParseReasoningMode(rawMode); !ok {
			return nil, Err("invalid_request")
		}
	}
	selectedEntry, ok := findRegistryEntry(s.registry().engines, req.EngineName)
	if !ok {
		return nil, Err("not_found")
	}
	selected := &selectedEntry
	model, failure := s.resourcePath(req.ModelName, false)
	if failure != nil {
		return nil, failure
	}
	probe := s.probe(u)
	if probe.Status != "ok" {
		return nil, cliProbeError(probe)
	}

	var instKey, expectedDeclSHA string
	if selected.installation != "" {
		instKey = installationKey(selected.installation)
		s.checkMu.Lock()
		if cached, ok := s.checks[selected.path]; ok && cached.verified && cached.key == instKey {
			if cached.result.State == EngineCheckIneligible {
				reason := cached.result.Reason
				s.checkMu.Unlock()
				return nil, &ApiError{Code: "local_engine_installation_rejected", Limitations: []string{reason}}
			}
			expectedDeclSHA = str(cached.result.DeclarationSHA256)
		}
		s.checkMu.Unlock()
	}

	family := s.resolveEngineFamilyFast(selected)
	var port string
	switch {
	case family == "lmstudio" && req.ServicePID <= 0:
		return nil, Err("local_engine_lmstudio_background_pid_required")
	case family == "lmstudio" || req.ServicePID > 0:
		if port, failure = localEndpointPort(req.Endpoint); failure != nil {
			return nil, failure
		}
	case req.ServicePID < 0:
		return nil, Err("invalid_request")
	default:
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
	if normalizedMode != "" {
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
					clear(inlineByCandidate)
					break
				}
				inlineByCandidate[filepath.Join(targets[i].outputDir, "candidate.toml")] = desc
			}
		}
	}

	candidates := make([]CandidateRun, 0, len(targets))
	for _, target := range targets {
		candidate := filepath.Join(target.outputDir, "candidate.toml")
		desc, ok := inlineByCandidate[candidate]
		if ok {
			s.cacheCandidateDescription(candidate, probe, u, desc)
		} else if desc, failure = s.DescribeCandidate(ctx, candidate); failure != nil {
			return nil, failure
		}
		family = cmp.Or(family, desc.Family)
		modelMatches := desc.Assets.Model.Path == model ||
			(inferyard.IsStrataServerFamily(desc.Family) && strings.HasSuffix(strings.ToLower(model), ".json") && filepath.IsAbs(desc.Assets.Model.Path))
		if desc.Family != family || !modelMatches || desc.Assets.Installation == nil {
			return nil, Err("candidate_mismatch")
		}
		declSHA := desc.Assets.Installation.DeclarationSHA256
		if expectedDeclSHA != "" && declSHA != expectedDeclSHA {
			return nil, Err("candidate_mismatch")
		}
		expectedDeclSHA = declSHA
		if selected.installation != "" {
			s.cacheInstallationCheck(cliKey, generation, selected.path, instKey, inferyard.EngineCheck{
				Eligible: true, Family: &desc.Family, DeclarationSHA256: &declSHA, VerificationScope: "installation_runtime_closure_only",
			})
		}
		descCopy := desc
		candidates = append(candidates, CandidateRun{CandidatePath: candidate, Bundle: target.bundle, Family: desc.Family, Description: &descCopy})
	}
	return candidates, nil
}

func parseHTTPBareEndpoint(endpoint string) (host string, port int, ok bool) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return "", 0, false
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil || p < 1 || p > 65535 {
		return "", 0, false
	}
	return u.Hostname(), p, true
}

func localEndpointPort(endpoint string) (string, *ApiError) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return "", Err("invalid_request")
	}
	if u.Hostname() != "127.0.0.1" {
		return "", Err("engine_host_not_loopback")
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil || p < 1 || p > 65535 {
		return "", Err("invalid_request")
	}
	return strconv.Itoa(p), nil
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
	if strings.ContainsRune(endpoint, 0) {
		return false
	}
	host, _, ok := parseHTTPBareEndpoint(endpoint)
	return ok && (host == "localhost" || net.ParseIP(host).IsLoopback())
}
