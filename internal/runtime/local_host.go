package runtime

import (
	"errors"
	"os"
	"strings"

	"inferyard/internal/analysis"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/platforms"
)

// RequireGone verifies that a previously admitted local service process and every tracked worker
// are no longer alive, matching runtime/local_host.py:require_gone.
func RequireGone(svc hostlock.ServiceProcess, processStart func(int) (int64, error)) error {
	if processStart == nil {
		processStart = platforms.ProcessStartTicks
	}
	check := func(pid, started int64) error {
		alive, err := isProcessAlive(processStart, int(pid), started)
		if err != nil {
			return err
		}
		if alive {
			return &evidence.PreflightError{Code: "previous_local_process_still_alive"}
		}
		return nil
	}
	if err := check(svc.PID, svc.StartTicks); err != nil {
		return err
	}
	for _, w := range svc.Workers {
		if err := check(w.PID, w.StartTicks); err != nil {
			return err
		}
	}
	return nil
}

// AdmitLocalHost computes scope_sha256 for cfg (+ preflight.Bundle or cfg["bundle"]) and persists
// local_service to host-state.json via lock.AdmitLocalService, matching runtime/local_host.py:admit.
func AdmitLocalHost(lock *hostlock.Lock, cfg map[string]any, preflight PreflightResult) error {
	bundle := preflight.Bundle
	if bundle == nil && cfg != nil {
		bundle = asMap(cfg["bundle"])
	}
	return AdmitLocalHostWithBundle(lock, cfg, bundle, preflight)
}

// AdmitLocalHostWithBundle persists local_service using an explicit bundle document for scope_sha256.
func AdmitLocalHostWithBundle(lock *hostlock.Lock, cfg, bundle map[string]any, preflight PreflightResult) error {
	if lock == nil {
		return &evidence.PreflightError{Code: hostlock.ErrCodeLockNotHeld}
	}
	if cfg == nil {
		return &evidence.PreflightError{Code: "local_engine_binding_invalid"}
	}
	scope := map[string]any{
		"model":      cfg["model"],
		"engine":     cfg["engine"],
		"generation": cfg["generation"],
		"conditions": cfg["conditions"],
		"bundle":     bundle,
	}
	scopeSHA, err := canonicaljson.Digest(scope, true)
	if err != nil {
		return &evidence.PreflightError{Code: "local_engine_binding_invalid"}
	}
	svcMap := extractLocalServiceMap(preflight)
	svc, err := toHostLockServiceProcess(svcMap)
	if err != nil {
		return err
	}
	return lock.AdmitLocalService(scopeSHA, svc)
}

func extractLocalServiceMap(preflight PreflightResult) map[string]any {
	if preflight.LocalEngine != nil {
		if b := asMap(preflight.LocalEngine["binding"]); b != nil {
			if s := asMap(b["service"]); s != nil {
				return s
			}
		}
	}
	if preflight.Identity != nil {
		if le := asMap(preflight.Identity["local_engine"]); le != nil {
			if b := asMap(le["binding"]); b != nil {
				if s := asMap(b["service"]); s != nil {
					return s
				}
			}
		}
	}
	return preflight.Process
}

func toHostLockServiceProcess(svcMap map[string]any) (hostlock.ServiceProcess, error) {
	if svcMap == nil {
		return hostlock.ServiceProcess{}, &evidence.PreflightError{Code: "local_engine_binding_invalid"}
	}
	pid, pidOK := strictInt64(svcMap["pid"])
	ticks, ticksOK := strictInt64(svcMap["start_ticks"])
	if !pidOK || pid <= 0 || !ticksOK || ticks <= 0 {
		return hostlock.ServiceProcess{}, &evidence.PreflightError{Code: "local_engine_binding_invalid"}
	}
	rawWorkers := asMapSlice(svcMap["workers"])
	workers := make([]hostlock.WorkerProcess, 0, len(rawWorkers))
	for _, rw := range rawWorkers {
		wpid, pOK := strictInt64(rw["pid"])
		wticks, tOK := strictInt64(rw["start_ticks"])
		if !pOK || wpid <= 0 || !tOK || wticks <= 0 {
			return hostlock.ServiceProcess{}, &evidence.PreflightError{Code: "local_engine_binding_invalid"}
		}
		workers = append(workers, hostlock.WorkerProcess{PID: wpid, StartTicks: wticks})
	}
	return hostlock.ServiceProcess{PID: pid, StartTicks: ticks, Workers: workers}, nil
}

// LocalSafetyPolicy validates that plan["experiment"]["safety"] satisfies the local-engine config's
// required safety profile and fixed-protocol constraints, matching runtime/local_host.py:safety_policy.
func LocalSafetyPolicy(plan, cfg map[string]any) (map[string]any, error) {
	exp := asMap(plan["experiment"])
	policy := asMap(exp["safety"])
	required := asMap(cfg["safety"])
	if policy == nil || required == nil {
		return nil, &evidence.PreflightError{Code: "local_engine_safety_policy_required"}
	}
	polInterval, polOK := asFloat64(policy["interval_seconds"])
	reqInterval, reqOK := asFloat64(required["interval_seconds"])
	if !polOK || !reqOK || polInterval > reqInterval || (asBool(required["check_environment"]) && !asBool(policy["check_environment"])) {
		return nil, &evidence.PreflightError{Code: "local_engine_safety_policy_required"}
	}
	for _, w := range asMapSlice(exp["workloads"]) {
		proto := asMap(w["protocol"])
		if asString(proto["kind"]) != "fixed" ||
			w["input_target_tokens"] != nil ||
			w["cache_protocol"] != nil ||
			asString(w["output_mode"]) == config.FixedOutputMode {
			return nil, &evidence.PreflightError{Code: "local_engine_protocol_not_supported"}
		}
	}
	return policy, nil
}

// SameProcess reports whether two endpoint maps reference the exact same process incarnation.
func SameProcess(oldEndpoint, newEndpoint map[string]any) bool {
	if oldEndpoint == nil || newEndpoint == nil {
		return false
	}
	oldPID, ok1 := strictInt64(oldEndpoint["server_pid"])
	newPID, ok2 := strictInt64(newEndpoint["server_pid"])
	oldTicks, ok3 := strictInt64(oldEndpoint["process_start_ticks"])
	newTicks, ok4 := strictInt64(newEndpoint["process_start_ticks"])
	return ok1 && ok2 && ok3 && ok4 && oldPID == newPID && oldTicks == newTicks
}

// ReuseAllowed reports whether cfg may reuse the same live service process as previousCfg,
// matching runtime/local_host.py:reuse_allowed.
func ReuseAllowed(previousCfg, cfg map[string]any) bool {
	if previousCfg == nil || cfg == nil {
		return false
	}
	if asBool(asMap(cfg["execution"])["require_fresh_process"]) || asBool(asMap(previousCfg["execution"])["require_fresh_process"]) {
		return false
	}
	for _, section := range []string{"model", "engine", "generation"} {
		if !evidence.ValuesEqual(previousCfg[section], cfg[section]) {
			return false
		}
	}
	oldCond, newCond := asMap(previousCfg["conditions"]), asMap(cfg["conditions"])
	for _, key := range []string{"context_size", "threads", "threads_batch", "cache_policy"} {
		if !evidence.ValuesEqual(oldCond[key], newCond[key]) {
			return false
		}
	}
	return asString(asMap(previousCfg["endpoint"])["url"]) == asString(asMap(cfg["endpoint"])["url"])
}

// ValidateServiceTransition checks whether transitioning from previous to newCfg is a valid
// "same_process" reuse or a clean "replaced_process" transition, matching local_host.py:require_transition.
func ValidateServiceTransition(
	previous *analysis.TrialData,
	newCfg map[string]any,
	processStart func(int) (int64, error),
	reason string,
	serialContinuation bool,
) (string, error) {
	if previous == nil || previous.Config == nil || newCfg == nil {
		return "", &evidence.PreflightError{Code: reason}
	}
	if processStart == nil {
		processStart = platforms.ProcessStartTicks
	}
	oldEP := asMap(previous.Config["endpoint"])
	newEP := asMap(newCfg["endpoint"])
	if SameProcess(oldEP, newEP) {
		if !ReuseAllowed(previous.Config, newCfg) {
			return "", &evidence.PreflightError{Code: reason}
		}
		if !serialContinuation && len(previous.ServiceDrain) == 0 {
			return "", &evidence.PreflightError{Code: "service_reuse_drain_evidence_missing"}
		}
		return "same_process", nil
	}
	oldPID, _ := strictInt64(oldEP["server_pid"])
	oldTicks, _ := strictInt64(oldEP["process_start_ticks"])
	alive, err := isProcessAlive(processStart, int(oldPID), oldTicks)
	if err != nil {
		return "", err
	}
	if alive {
		return "", &evidence.PreflightError{Code: "previous_service_still_alive"}
	}
	if evidence.IsLocalConfig(previous.Config) {
		workers := localWorkersFromIdentity(previous.Identity)
		if workers == nil {
			return "", &evidence.PreflightError{Code: "previous_local_workers_unverified"}
		}
		for _, w := range workers {
			wpid, _ := strictInt64(w["pid"])
			wticks, _ := strictInt64(w["start_ticks"])
			wAlive, wErr := isProcessAlive(processStart, int(wpid), wticks)
			if wErr != nil {
				return "", wErr
			}
			if wAlive {
				return "", &evidence.PreflightError{Code: "previous_service_worker_still_alive"}
			}
		}
	}
	return "replaced_process", nil
}

// RequireTransition validates a sealed single-run parent for `run --rerun-from` and its service
// replacement transition (runner.py:143-178 + local_host.py:92-125), returning the exact `parent`
// observation payload for TrialJournal.Observe("parent", "prepare", "", payload).
func RequireTransition(parentRunDir string, newCfg map[string]any, preflight PreflightResult) (map[string]any, error) {
	if parentRunDir == "" {
		return nil, &evidence.PreflightError{Code: "rerun_requires_sealed_source"}
	}
	resolvedRoot, err := evidence.ResolvePath(parentRunDir)
	if err != nil {
		return nil, &evidence.PreflightError{Code: "rerun_requires_sealed_source"}
	}
	reasons, err := evidence.VerifyManifest(resolvedRoot)
	if err != nil {
		return nil, err
	}
	for _, r := range reasons {
		if strings.Contains(r, "manifest_missing") {
			return nil, &evidence.PreflightError{Code: "rerun_requires_sealed_source"}
		}
	}
	parent, err := analysis.ReadTrial(resolvedRoot, analysis.ReadTrialOptions{AllowUnsealed: false})
	if err != nil {
		return nil, err
	}
	cls, err := config.ClassifyVerifiedInputs(parent.Plan, parent.Config, parent.Bundle)
	if err != nil {
		return nil, err
	}
	if cls != "" {
		return nil, &evidence.PreflightError{Code: "context_speed_requires_new_plan_and_batch"}
	}
	if asString(parent.Run["execution_mode"]) != "single" || asString(parent.Run["kind"]) != "run" {
		return nil, &evidence.PreflightError{Code: "rerun_requires_single_run_source"}
	}
	effectiveCfg := newCfg
	if effectiveCfg == nil {
		return nil, &evidence.PreflightError{Code: "rerun_requires_new_service"}
	}
	if SameProcess(asMap(parent.Config["endpoint"]), asMap(effectiveCfg["endpoint"])) {
		return nil, &evidence.PreflightError{Code: "rerun_requires_new_service"}
	}
	ticksFn := preflight.ProcessStartTicksFn
	if ticksFn == nil {
		ticksFn = platforms.ProcessStartTicks
	}
	if _, err := ValidateServiceTransition(parent, effectiveCfg, ticksFn, "rerun_requires_new_service", false); err != nil {
		return nil, err
	}
	manifestPath, err := evidence.LocalFile(resolvedRoot, "manifest.json")
	if err != nil {
		return nil, err
	}
	manifestSHA, _, err := evidence.SHA256File(manifestPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"run_id":          parent.Run["run_id"],
		"path":            parentRunDir,
		"manifest_sha256": manifestSHA,
		"events_sha256":   parent.EventsSHA256,
	}, nil
}

// RecordServiceReuse records the service_reuse prepare observation, matching local_host.py:record_reuse.
func RecordServiceReuse(
	journal *evidence.TrialJournal,
	previous *analysis.TrialData,
	cfg map[string]any,
	lock *hostlock.Lock,
	serialContinuation bool,
) error {
	if previous == nil || journal == nil {
		return nil
	}
	reused := SameProcess(asMap(previous.Config["endpoint"]), asMap(cfg["endpoint"]))
	if reused && !serialContinuation && lock != nil && lock.State().Dirty {
		return &evidence.PreflightError{Code: "dirty_service_requires_bound_recovery"}
	}
	if reused && !serialContinuation && len(previous.ServiceDrain) == 0 {
		return &evidence.PreflightError{Code: "service_reuse_drain_evidence_missing"}
	}
	transition := "replaced_process"
	var prevDrain any
	if reused {
		transition = "same_process"
		if len(previous.ServiceDrain) > 0 {
			prevDrain = previous.ServiceDrain
		}
	}
	warmup, _ := strictInt64(asMap(cfg["execution"])["warmup_count"])
	return journal.Observe("service_reuse", "prepare", "", map[string]any{
		"definition":           "service-reuse.v1",
		"previous_run_id":      previous.Run["run_id"],
		"transition":           transition,
		"serial_continuation":  serialContinuation,
		"cache_state":          "unknown",
		"warmup_count":         warmup,
		"fresh_probe_required": true,
		"previous_drain":       prevDrain,
	})
}

func localWorkersFromIdentity(identity map[string]any) []map[string]any {
	if identity == nil {
		return nil
	}
	le := asMap(identity["local_engine"])
	binding := asMap(le["binding"])
	svc := asMap(binding["service"])
	if svc == nil {
		return nil
	}
	raw, exists := svc["workers"]
	if !exists || raw == nil {
		return nil
	}
	workers := asMapSlice(raw)
	if workers == nil {
		return []map[string]any{}
	}
	return workers
}

func isProcessAlive(processStart func(int) (int64, error), pid int, expectedTicks int64) (bool, error) {
	ticks, err := processStart(pid)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		var pe *evidence.PreflightError
		if errors.As(err, &pe) && pe.Code == "service_process_unavailable" {
			return false, nil
		}
		return false, err
	}
	return ticks == expectedTicks, nil
}
