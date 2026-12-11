package platforms

import (
	"bytes"
	"context"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const (
	// EngineFitWindowsStartSource identifies the Windows process creation FILETIME source.
	EngineFitWindowsStartSource = "GetProcessTimes:creation_FILETIME_100ns_since_1601"
	// EngineFitWindowsListenerSource identifies the Windows TCP listener owner source.
	EngineFitWindowsListenerSource = "GetExtendedTcpTable:owner_pid"
)

// EngineFitWindowsLimitations returns the required diagnostic limitations for Windows runs.
func EngineFitWindowsLimitations() []string {
	return []string{
		"model_binding_is_startup_file_not_observed_gpu_residency",
		"windows_cpu_temperature_not_collected",
		"windows_executable_hash_is_current_disk_file_not_loaded_image_bytes",
		"windows_gpu_backend_and_model_residency_not_independently_verified",
	}
}

// EngineFitWindowsScope returns the canonical resource scope for Windows engine-fit runs.
func EngineFitWindowsScope() map[string]any {
	return map[string]any{
		"processes":        "bound_pid_and_observed_live_descendants_via_psutil_Process_children",
		"rss":              "psutil:Windows:Process.memory_info:working_set_bytes; summed_shared_pages_may_be_counted_more_than_once",
		"cpu":              "psutil:Windows:Process.cpu_times:user+system_seconds; cumulative_live_processes_excludes_exited_children",
		"memory_available": "GlobalMemoryStatusEx:ullAvailPhys; host_not_model_attribution",
		"process_start":    EngineFitWindowsStartSource,
	}
}

// EngineFitHostIdentity returns the OS machine identity and stable hardware fingerprint,
// matching cli/src/inferyard/platforms/engine_fit.py:host_identity byte-for-byte.
func EngineFitHostIdentity() (map[string]any, error) {
	ident, source, err := engineFitMachineIdentityPlatform()
	if err != nil {
		return nil, err
	}
	cpuModel, logicalCPUs, memTotal, err := engineFitHostHardwarePlatform()
	if err != nil {
		return nil, err
	}
	if cpuModel == "" || logicalCPUs <= 0 || memTotal <= 0 {
		return nil, preflightErr("engine_fit_host_hardware_unavailable")
	}
	result := map[string]any{
		"platform":           PlatformName(),
		"architecture":       ArchitectureName(),
		"identity_source":    source,
		"cpu_model":          cpuModel,
		"logical_cpus":       logicalCPUs,
		"memory_total_bytes": memTotal,
	}
	withID := make(map[string]any, len(result)+1)
	for k, v := range result {
		withID[k] = v
	}
	withID["machine_id"] = ident
	digest, err := canonicaljson.Digest(withID, true)
	if err != nil {
		return nil, preflightErr("engine_fit_host_identity_unavailable")
	}
	result["sha256"] = digest
	return result, nil
}

// EngineFitBindService binds a same-user native listener to an explicit supported startup entrypoint.
func EngineFitBindService(engine, modelPath string, pid int, rawURL string) (map[string]any, error) {
	return engineFitBindServicePlatform(engine, modelPath, pid, rawURL)
}

// EngineFitCheckService re-binds a previously bound service and verifies its identity did not drift.
func EngineFitCheckService(binding map[string]any) error {
	mb := asMap(binding["model_binding"])
	engine := asString(mb["engine"])
	modelPath := asString(mb["path"])
	origin := asString(binding["origin"])
	pidVal, ok := strictInt(binding["pid"])
	if !ok || pidVal < 1 {
		return preflightErr("engine_fit_service_identity_changed")
	}
	current, err := EngineFitBindService(engine, modelPath, int(pidVal), origin)
	if err != nil {
		return err
	}
	a, errA := canonicaljson.MarshalCompact(current)
	b, errB := canonicaljson.MarshalCompact(binding)
	if errA != nil || errB != nil || !bytes.Equal(a, b) {
		return preflightErr("engine_fit_service_identity_changed")
	}
	return nil
}

// EngineFitResourceSnapshot captures a point-in-time memory + process-tree resource snapshot.
func EngineFitResourceSnapshot(binding map[string]any) map[string]any {
	return engineFitResourceSnapshotPlatform(binding)
}

// EngineFitCollectTemperatures collects platform-native temperature samples for phase="engine_fit".
func EngineFitCollectTemperatures(ctx context.Context) ([]map[string]any, any) {
	samples := engineFitCollectTemperaturesPlatform(ctx)
	if samples == nil {
		samples = []map[string]any{}
	}
	for _, s := range samples {
		if startNS, okS := strictInt(s["read_started_ns"]); okS {
			if finNS, okF := strictInt(s["read_finished_ns"]); okF && finNS < startNS {
				s["read_finished_ns"] = startNS
			}
		}
	}
	for _, s := range samples {
		if s["value"] != nil {
			return samples, nil
		}
	}
	return samples, "no_verified_temperature_source"
}

func efJoinRawArgv(args []string) []byte {
	var buf bytes.Buffer
	for _, a := range args {
		buf.WriteString(a)
		buf.WriteByte(0)
	}
	return buf.Bytes()
}

func efToPreflight(err error, fallback string) error {
	if err == nil {
		return nil
	}
	if _, ok := err.(*evidence.PreflightError); ok {
		return err
	}
	return preflightErr(fallback)
}
