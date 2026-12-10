package platforms

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"time"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

var (
	memBaseLimitations = []string{
		"rss_sum_is_not_releasable_memory",
		"application_membership_may_be_incomplete",
		"embedded_or_unrecognized_agents_cannot_be_identified",
		"review_requires_user_check_of_work_tasks_and_connections",
		"snapshot_is_not_atomic_or_authorization_to_close",
	}
	memWindowsLimitations = []string{
		"private_commit_is_not_resident_or_reclaimable_memory",
		"executable_groups_do_not_prove_application_ownership",
		"windows_unknown_groups_never_recommend_termination",
	}
)

// MemoryCheckOptions configures RunMemoryCheck (matching memory-check CLI flags
// and optional test overrides for worker executable/args/deadline).
type MemoryCheckOptions struct {
	ProtectPIDs []int
	OutDir      string
	Executable  string
	WorkerArgs  []string
	Deadline    time.Duration
}

// MemoryCheckExecution holds the structured command result for memory-check.
type MemoryCheckExecution struct {
	ExitCode     int
	Status       string
	Completeness string
	EvidenceDir  string
	Limitations  []string
	Details      map[string]any
}

func memUnsupportedPlatformResult() *MemoryCheckExecution {
	return &MemoryCheckExecution{
		ExitCode:     2,
		Status:       "blocked",
		Completeness: "incomplete",
		Limitations:  []string{"unsupported_platform"},
	}
}

// RunMemoryCheck executes the standalone read-only memory diagnostic via the
// isolated killable memory sampler subprocess.
func RunMemoryCheck(ctx context.Context, opts MemoryCheckOptions) (*MemoryCheckExecution, error) {
	if !memPlatformSupported() {
		return memUnsupportedPlatformResult(), nil
	}
	if err := memValidateProtectPIDsInput(opts.ProtectPIDs); err != nil {
		return nil, err
	}
	snapshot, err := memCollectViaSubprocess(ctx, opts)
	if err != nil {
		return &MemoryCheckExecution{
			ExitCode:     4,
			Status:       "error",
			Completeness: "incomplete",
			Limitations:  []string{"io_error"},
		}, nil
	}
	deadlineSec := int(memDefaultDeadline.Seconds())
	if opts.Deadline > 0 {
		deadlineSec = int(math.Ceil(opts.Deadline.Seconds()))
		if deadlineSec < 1 {
			deadlineSec = 1
		}
	}
	report, err := memBuildMemoryReport(
		snapshot,
		opts.ProtectPIDs,
		memPlatformIsWindows(),
		os.Getuid(),
		deadlineSec,
		memDefaultMaxProcesses,
	)
	if err != nil {
		return nil, err
	}
	if opts.OutDir != "" {
		if err := memWriteMemoryCheckOutput(opts.OutDir, report); err != nil {
			return &MemoryCheckExecution{
				ExitCode:     4,
				Status:       "error",
				Completeness: "incomplete",
				Limitations:  []string{"io_error"},
			}, nil
		}
	}
	cov, _ := report["coverage"].(map[string]any)
	complete, _ := cov["complete"].(bool)
	exitCode, status, completeness := 3, "partial", "incomplete"
	if complete {
		exitCode, status, completeness = 0, "inspected", "complete"
	}
	limits, _ := report["limitations"].([]string)
	return &MemoryCheckExecution{
		ExitCode:     exitCode,
		Status:       status,
		Completeness: completeness,
		EvidenceDir:  opts.OutDir,
		Limitations:  append([]string(nil), limits...),
		Details:      report,
	}, nil
}

func memValidateProtectPIDsInput(pids []int) error {
	for _, pid := range pids {
		if pid <= 0 {
			return &evidence.ContractError{Field: "protect_pids", Reason: "PID must be a positive integer"}
		}
	}
	return nil
}

func memBuildMemoryReport(
	snapshot map[string]any,
	protectPIDs []int,
	windows bool,
	uid int,
	deadlineSeconds int,
	maxProcesses int,
) (map[string]any, error) {
	if err := memValidateProtectPIDsInput(protectPIDs); err != nil {
		return nil, err
	}
	var processes, groups, requests []map[string]any
	var missing int
	if windows {
		processes, groups, requests = memProjectWindows(snapshot, protectPIDs)
		for _, row := range processes {
			if memWindowsMissing(row) {
				missing++
			}
		}
	} else {
		processes, groups, requests = memProjectMacOS(snapshot, protectPIDs, uid)
		for _, row := range processes {
			if row["missing_reason"] != nil || row["parent_identity_missing_reason"] != nil {
				missing++
			}
		}
	}
	totalPIDs64, _ := memStrictInt(snapshot["total_pids"])
	unobserved := int(totalPIDs64) - len(processes)
	allReqVerified := true
	for _, req := range requests {
		if req["status"] != "verified" {
			allReqVerified = false
			break
		}
	}
	memTotal, _ := snapshot["memory_total"].(map[string]any)
	memAvail, _ := snapshot["memory_available"].(map[string]any)
	complete := missing == 0 &&
		unobserved == 0 &&
		snapshot["truncation_reason"] == nil &&
		allReqVerified &&
		memTotal != nil && memTotal["value"] != nil &&
		memAvail != nil && memAvail["value"] != nil

	kind := "memory_check.v1"
	plat := "Darwin"
	limits := append([]string(nil), memBaseLimitations...)
	if windows {
		kind = "memory_check.windows.v1"
		plat = "Windows"
		limits = append(limits, memWindowsLimitations...)
	}
	collNS, _ := memStrictInt(snapshot["collection_ns"])
	if collNS < 0 {
		collNS = 0
	}
	report := map[string]any{
		"schema_version":   evidence.SchemaVersion,
		"kind":             kind,
		"platform":         plat,
		"captured_at":      time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00"),
		"collection_ns":    collNS,
		"memory_total":     memTotal,
		"memory_available": memAvail,
		"coverage": map[string]any{
			"total_pids":        int(totalPIDs64),
			"observed":          len(processes),
			"missing":           missing,
			"unobserved":        unobserved,
			"complete":          complete,
			"truncation_reason": snapshot["truncation_reason"],
		},
		"budget": map[string]any{
			"deadline_seconds": deadlineSeconds,
			"max_processes":    maxProcesses,
		},
		"protected_requests": requests,
		"processes":          processes,
		"groups":             groups,
		"limitations":        limits,
	}
	if err := ValidateMemoryCheckResult(report); err != nil {
		return nil, err
	}
	return report, nil
}

func memWriteMemoryCheckOutput(outDir string, report map[string]any) error {
	if _, err := os.Lstat(outDir); err == nil {
		return os.ErrExist
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outDir), 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(outDir, 0o700); err != nil {
		return err
	}
	raw, err := canonicaljson.MarshalCompact(report)
	if err != nil {
		return err
	}
	return evidence.AtomicBytes(filepath.Join(outDir, "memory-check.json"), raw)
}
