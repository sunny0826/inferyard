package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"inferyard/studio/internal/inferyard"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	EngineCheckChecking   = "checking"
	EngineCheckEligible   = "eligible"
	EngineCheckIneligible = "ineligible"
	EngineCheckUnknown    = "unknown"
)

type EngineEligibility struct {
	Family            string          `json:"family,omitempty"`
	DeclarationSHA256 *string         `json:"declaration_sha256,omitempty"`
	VerificationScope string          `json:"verification_scope,omitempty"`
	State             string          `json:"state"`
	Reason            string          `json:"reason"`
	Detail            string          `json:"detail,omitempty"`
	Version           string          `json:"version"`
	Release           string          `json:"release"`
	Modes             map[string]bool `json:"modes,omitempty"`
	Mode              string          `json:"mode,omitempty"`
}

type EngineCheckOverview struct {
	Supported bool                         `json:"supported"`
	Checking  int                          `json:"checking"`
	Engines   map[string]EngineEligibility `json:"engines"`
}

type engineCheckEntry struct {
	key      string
	verified bool
	failedAt time.Time
	result   EngineEligibility
}

type engineCheckTarget struct {
	name, path, receipt, key, installation, cliPath string
	generation                                      uint64
}

func engineCheckArgs(path, receipt string) []string {
	if runtime.GOOS == "windows" {
		return []string{"engine", "check", "--runtime-receipt", receipt}
	}
	return []string{"engine", "check", "--engine", path}
}

func libraryFingerprint(enginePath string) string {
	dir := filepath.Dir(enginePath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	extension := map[string]string{"windows": ".dll", "linux": ".so"}[runtime.GOOS]
	if extension == "" {
		extension = ".dylib"
	}
	var records []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if (extension == ".so" && !strings.Contains(name, ".so")) || (extension != ".so" && !strings.HasSuffix(strings.ToLower(name), extension)) {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			p := filepath.Join(dir, name)
			target, linkErr := os.Readlink(p)
			record := fmt.Sprintf("%s|link|%s|%v", name, target, linkErr)
			if info, err := os.Stat(p); err == nil {
				record += fmt.Sprintf("|%d|%d", info.Size(), info.ModTime().UnixNano())
			} else {
				record += "|dangling"
			}
			records = append(records, record)
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			records = append(records, fmt.Sprintf("%s|%d|%d", name, info.Size(), info.ModTime().UnixNano()))
		}
	}
	sort.Strings(records)
	h := sha256.New()
	for _, record := range records {
		h.Write([]byte(record))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func engineCheckKey(path, receipt string, modified time.Time) string {
	stamp := "missing"
	if info, err := os.Stat(receipt); err == nil {
		stamp = fmt.Sprintf("%d|%d", info.ModTime().UnixNano(), info.Size())
	}
	return fmt.Sprintf("%d|%s|%s|%s", modified.UnixNano(), libraryFingerprint(path), receipt, stamp)
}

func (s *Service) checkEngineWithCLI(ctx context.Context, cliPath, path, receipt string) (inferyard.EngineCheck, *ApiError) {
	result, failure := s.checkEngineArgsWithCLI(ctx, cliPath, engineCheckArgs(path, receipt))
	if failure == nil && result.VerificationScope != "" {
		return inferyard.EngineCheck{}, Err("engine_check_invalid_response")
	}
	return result, failure
}

func (s *Service) checkInstallationWithCLI(ctx context.Context, cliPath, path string) (inferyard.EngineCheck, *ApiError) {
	result, failure := s.checkEngineArgsWithCLI(ctx, cliPath, []string{"engine", "check", "--installation", path})
	if failure == nil && result.VerificationScope != "installation_runtime_closure_only" {
		return inferyard.EngineCheck{}, Err("engine_check_invalid_response")
	}
	if failure == nil && !result.Eligible {
		result.Reason = ptr(localInstallationReason(str(result.Reason)))
	}
	return result, failure
}

func (s *Service) checkEngineArgsWithCLI(ctx context.Context, cliPath string, args []string) (inferyard.EngineCheck, *ApiError) {
	out, err := s.exec(ctx, cliPath, args...)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
			return inferyard.EngineCheck{}, Err("cli_outdated")
		}
		return inferyard.EngineCheck{}, Err("engine_check_error")
	}
	if out.ExitCode == inferyard.ExitBlocked {
		var header struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(out.Stdout, &header) != nil || header.Command != "engine check" {
			return inferyard.EngineCheck{}, Err("cli_outdated")
		}
	}
	result, err := inferyard.ParseEngineCheck(out.Stdout, out.ExitCode)
	if err != nil {
		return inferyard.EngineCheck{}, Err("engine_check_invalid_response")
	}
	if out.ExitCode == inferyard.ExitBlocked || out.ExitCode == inferyard.ExitCancelled || out.ExitCode == inferyard.ExitToolError {
		code := "engine_check_error"
		if out.ExitCode == inferyard.ExitBlocked {
			code = "cli_blocked"
		} else if out.ExitCode == inferyard.ExitCancelled {
			code = "cancelled"
		}
		e := Err(code)
		populateCLIExecutionError(e, &inferyard.CommandResult{Limitations: result.Limitations, Details: result.ErrorDetails}, out.Stderr)
		return result, e
	}
	return result, nil
}

func (s *Service) VerifyEngines() {
	data, p := s.registry(), s.probe(s.userSettings())
	cliKey := str(p.Path) + "|" + str(p.Version) + "|" + p.Status
	targets := make([]engineCheckTarget, 0, len(data.engines))
	for _, e := range data.engines {
		key := engineCheckKey(e.path, e.receipt, e.modified)
		if e.installation != "" {
			key = installationKey(e.installation)
		}
		targets = append(targets, engineCheckTarget{
			name: e.engine.Name, path: e.path, receipt: e.receipt, installation: e.installation,
			cliPath: str(p.Path), key: key,
		})
	}
	var todo []engineCheckTarget
	s.checkMu.Lock()
	if cliKey != s.checkCLI {
		s.resetEngineCheckCacheLocked(cliKey)
	}
	for i := range targets {
		targets[i].generation = s.checkGeneration
	}
	s.checkNames = targets
	if p.Status != "ok" {
		s.checkSupported = false
	}
	if s.checkSupported {
		for _, t := range targets {
			if entry, ok := s.checks[t.path]; ok && entry.key == t.key && (entry.verified || time.Since(entry.failedAt) < s.checkRetry) {
				continue
			}
			if !s.checkInflight[t.path] {
				s.checkInflight[t.path] = true
				todo = append(todo, t)
			}
		}
	}
	s.checkMu.Unlock()
	for _, t := range todo {
		go s.runEngineCheck(t)
	}
}

func (s *Service) runEngineCheck(t engineCheckTarget) {
	s.checkSem <- struct{}{}
	defer func() { <-s.checkSem }()
	s.checkMu.Lock()
	if t.generation != s.checkGeneration {
		s.checkMu.Unlock()
		return
	}
	if !s.checkSupported {
		delete(s.checkInflight, t.path)
		s.checkMu.Unlock()
		return
	}
	s.checkMu.Unlock()

	eligibility, verified := EngineEligibility{State: EngineCheckUnknown, Reason: "engine_check_error"}, false
	if t.installation == "" && runtime.GOOS == "windows" && t.receipt == "" {
		eligibility.Reason = "runtime_receipt_missing"
	} else {
		timeout := 30 * time.Second
		if t.installation != "" {
			timeout = installationCheckTimeout
		}
		ctx, cancel := context.WithTimeout(s.ctx, timeout)
		var result inferyard.EngineCheck
		var e *ApiError
		if t.installation != "" {
			result, e = s.checkInstallationWithCLI(ctx, t.cliPath, t.installation)
		} else {
			result, e = s.checkEngineWithCLI(ctx, t.cliPath, t.path, t.receipt)
		}
		cancel()
		switch {
		case e == nil && result.Eligible:
			eligibility, verified = eligibleFromCheckResult(result, false), true
		case e == nil:
			eligibility, verified = EngineEligibility{State: EngineCheckIneligible, Reason: str(result.Reason), Release: result.ExpectedRelease}, true
		case e.Code == "cli_outdated":
			eligibility = EngineEligibility{State: EngineCheckUnknown, Reason: "cli_outdated"}
		default:
			eligibility = EngineEligibility{State: EngineCheckUnknown, Reason: e.Code, Detail: engineCheckErrorDetail(e)}
			if len(e.Limitations) > 0 {
				eligibility.Reason = e.Limitations[0]
			}
		}
		if t.installation != "" {
			eligibility.Family, eligibility.DeclarationSHA256, eligibility.VerificationScope = str(result.Family), result.DeclarationSHA256, "installation_runtime_closure_only"
		}
	}
	s.checkMu.Lock()
	if t.generation != s.checkGeneration {
		s.checkMu.Unlock()
		return
	}
	delete(s.checkInflight, t.path)
	if eligibility.Reason == "cli_outdated" {
		s.checkSupported = false
	} else {
		entry := engineCheckEntry{key: t.key, verified: verified, result: eligibility}
		if !verified {
			entry.failedAt = time.Now()
		}
		s.checks[t.path] = entry
	}
	s.checkMu.Unlock()
	s.Bus.Publish("engine.check", map[string]any{"engine": t.name, "eligibility": eligibility})
}

func engineCheckErrorDetail(e *ApiError) string {
	if e == nil || len(e.Details) == 0 {
		return ""
	}
	if raw, ok := e.Details["detail"].(string); ok {
		if single := strings.Join(strings.Fields(sanitizeErrorDetail(raw)), " "); single != "" {
			return truncateUTF8Bytes(single, 200)
		}
	}
	return ""
}

func eligibleFromCheckResult(result inferyard.EngineCheck, installation bool) EngineEligibility {
	el := EngineEligibility{State: EngineCheckEligible, Version: str(result.ReportedVersion), Release: result.ExpectedRelease, Mode: str(result.Mode)}
	if result.Modes != nil {
		el.Modes = map[string]bool{"cpu": result.Modes.CPU, "metal": result.Modes.Metal}
	}
	if installation {
		el.Family, el.DeclarationSHA256, el.VerificationScope = str(result.Family), result.DeclarationSHA256, "installation_runtime_closure_only"
	}
	return el
}

func (s *Service) resetEngineCheckCacheLocked(cliKey string) {
	s.checkCLI, s.checks, s.checkInflight, s.checkSupported = cliKey, map[string]engineCheckEntry{}, map[string]bool{}, true
	s.checkGeneration++
}

func (s *Service) captureCheckGeneration(p InferyardProbe) (string, uint64) {
	cliKey := str(p.Path) + "|" + str(p.Version) + "|" + p.Status
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	if s.checks == nil {
		s.checks = map[string]engineCheckEntry{}
	}
	if s.checkInflight == nil {
		s.checkInflight = map[string]bool{}
	}
	if s.checkCLI == "" {
		s.checkCLI, s.checkSupported = cliKey, true
	} else if s.checkCLI != cliKey {
		s.resetEngineCheckCacheLocked(cliKey)
	}
	return cliKey, s.checkGeneration
}

func (s *Service) cacheInstallationCheck(cliKey string, generation uint64, path, key string, result inferyard.EngineCheck) {
	if !result.Eligible {
		return
	}
	eligibility := eligibleFromCheckResult(result, true)
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	if s.checkCLI != cliKey || s.checkGeneration != generation || s.checkInflight[path] {
		return
	}
	if s.checks == nil {
		s.checks = map[string]engineCheckEntry{}
	}
	s.checks[path] = engineCheckEntry{key: key, verified: true, result: eligibility}
}

func (s *Service) resetEngineChecks() {
	if s == nil {
		return
	}
	s.checkMu.Lock()
	s.resetEngineCheckCacheLocked("")
	s.checkMu.Unlock()
}

func (s *Service) EngineChecks() EngineCheckOverview {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	out := EngineCheckOverview{Supported: s.checkSupported, Engines: map[string]EngineEligibility{}}
	for _, n := range s.checkNames {
		if entry, ok := s.checks[n.path]; ok && entry.key == n.key {
			out.Engines[n.name] = entry.result
		} else if s.checkInflight[n.path] || s.checkSupported {
			out.Engines[n.name] = EngineEligibility{State: EngineCheckChecking}
			out.Checking++
		} else {
			out.Engines[n.name] = EngineEligibility{State: EngineCheckUnknown, Reason: "cli_outdated"}
		}
	}
	return out
}
