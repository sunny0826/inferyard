package platforms

import (
	"context"
	"os"
	"runtime"
	"strings"

	"inferyard/internal/evidence"
)

var (
	envConstantFields = []string{
		"platform", "kernel", "architecture", "cpu_model", "logical_cpus", "memory_total_bytes",
		"os_release", "cpu_flags", "boot_id", "page_size_bytes", "gpu", "evidence_durability",
	}

	trackedHWFields = []string{
		"cpu_model", "logical_cpus", "physical_cpus", "memory_total_bytes",
		"memory_available_bytes", "ac_online",
	}

	benignSecondaryGPU = map[string]bool{
		"no_amd_devices":       true,
		"nvidia_smi_not_found": true,
		"unsupported_platform": true,
	}
)

// CaptureEnvConstants copies run-start constant fields from an environment snapshot.
func CaptureEnvConstants(snapshot map[string]any) map[string]any {
	if snapshot == nil {
		return nil
	}
	out := make(map[string]any, len(envConstantFields))
	for _, key := range envConstantFields {
		if val, ok := snapshot[key]; ok {
			out[key] = cloneAny(val)
		}
	}
	return out
}

// ApplyEnvConstants overlays captured start constants onto a periodic snapshot.
func ApplyEnvConstants(snapshot, constants map[string]any) map[string]any {
	if constants == nil {
		return snapshot
	}
	for _, key := range envConstantFields {
		if val, ok := constants[key]; ok {
			snapshot[key] = cloneAny(val)
		} else {
			delete(snapshot, key)
		}
	}
	return snapshot
}

func constantValue(constants map[string]any, key string, read func() any) any {
	if constants != nil {
		return constants[key]
	}
	return read()
}

func baseEnvironmentSnapshot(
	constants map[string]any,
	platformValue string,
	osRelease any,
	cpuModel any,
	memoryTotal any,
	memAvailable any,
	overrides map[string]any,
) map[string]any {
	result := map[string]any{
		"platform":            platformValue,
		"architecture":        constantValue(constants, "architecture", func() any { return ArchitectureName() }),
		"kernel":              constantValue(constants, "kernel", func() any { return kernelRelease() }),
		"os_release":          osRelease,
		"cpu_flags":           nil,
		"scaling_driver":      nil,
		"cpu_policies":        map[string]any{"policies": []any{}, "status": "unavailable"},
		"cpu_model":           cpuModel,
		"memory_total_bytes":  memoryTotal,
		"logical_cpus":        constantValue(constants, "logical_cpus", func() any { return runtime.NumCPU() }),
		"mem_available_bytes": memAvailable,
		"ac_sources":          map[string]any{},
		"ac_online":           nil,
		"profile":             nil,
		"governor":            nil,
		"epp":                 nil,
		"swap_pages":          map[string]any{},
		"page_size_bytes":     nil,
		"gpu":                 map[string]any{"backend": "not_observed", "reason": "backend_requires_service_binding"},
	}
	for k, v := range overrides {
		result[k] = v
	}
	return ApplyEnvConstants(result, constants)
}

// SensorSample constructs a standardized sensor sample record matching environment_constants.py.
func SensorSample(
	collector string,
	phase any,
	requestID any,
	metricName string,
	source string,
	unit string,
	semantics string,
	rawValue any,
	value any,
	missingReason any,
	startedNS int64,
	finishedNS int64,
) map[string]any {
	return map[string]any{
		"collector":           collector,
		"server_pid":          nil,
		"process_start_ticks": nil,
		"phase":               phase,
		"request_id":          requestID,
		"metric_name":         metricName,
		"source":              source,
		"unit":                unit,
		"semantics":           semantics,
		"raw_value":           rawValue,
		"value":               value,
		"missing_reason":      missingReason,
		"read_started_ns":     startedNS,
		"read_finished_ns":    finishedNS,
	}
}

func windowsDiskFreeQueryPath(
	path string,
	isDir bool,
	statErr error,
	dirFn func(string) string,
	volFn func(string) string,
) string {
	target := path
	if statErr == nil && !isDir {
		target = dirFn(path)
	}
	if vol := volFn(target); vol != "" && target == vol && len(target) >= 2 &&
		(target[0] == '\\' || target[0] == '/') && (target[1] == '\\' || target[1] == '/') {
		if !strings.HasSuffix(target, `\`) && !strings.HasSuffix(target, `/`) {
			target += `\`
		}
	}
	return target
}

func diskFreeWithReason(path string) (any, string) {
	free, err := DiskFreeBytes(path)
	if err != nil {
		return nil, "disk_usage_unavailable"
	}
	return free, ""
}

// HardwareSnapshot collects a bounded cross-OS hardware snapshot matching device_preflight.py:hardware_snapshot.
func HardwareSnapshot(ctx context.Context, diskPath string) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if diskPath == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		diskPath = cwd
	}
	system := PlatformName()
	env := hostSnapshotPlatform(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return buildHardwareSnapshot(ctx, system, diskPath, env, nil, false)
}

func buildHardwareSnapshot(
	ctx context.Context,
	system string,
	diskPath string,
	env map[string]any,
	gpuOverride map[string]any,
	envInjected bool,
) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sources := map[string]any{}
	if rawSrc := asMap(env["sources"]); rawSrc != nil {
		for k, v := range rawSrc {
			sources[k] = v
		}
	}
	missing := map[string]any{}
	if rawMiss := asMap(env["missing"]); rawMiss != nil {
		for k, v := range rawMiss {
			missing[k] = v
		}
	}

	resolvedDisk, err := evidence.ResolvePath(diskPath)
	if err != nil {
		resolvedDisk = diskPath
	}
	diskFree, diskErr := diskFreeWithReason(resolvedDisk)
	if diskErr != "" {
		missing["disk_free_bytes"] = diskErr
	}

	var cpuFeatures map[string]any
	var featSource string
	var featMissing map[string]string
	if existingFeats, ok := env["cpu_features"].(map[string]any); ok {
		cpuFeatures = cloneMap(existingFeats)
		featSource = asString(sources["cpu_features"])
		if featSource == "" {
			featSource = "runtime_environment"
		}
		featMissing = map[string]string{}
	} else {
		cpuFeatures, featSource, featMissing = CPUFeaturesSnapshot(system)
	}

	osVersion := env["os_version"]
	if osVersion == nil && system != "Darwin" {
		if rel := kernelRelease(); rel != "" {
			osVersion = rel
		}
		if _, exists := sources["os_version"]; !exists {
			sources["os_version"] = "platform.release"
		}
	}

	var gpu map[string]any
	switch {
	case system == "Darwin":
		gpu = asMap(env["apple_gpu"])
	case gpuOverride != nil:
		gpu = gpuOverride
	default:
		gpu = DetectGPUs(ctx, system)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if gpu == nil {
		gpu = unavailGPU("not_measured")
	}

	logicalCPUs := env["logical_cpus"]
	if logicalCPUs == nil {
		if n := runtime.NumCPU(); n > 0 {
			logicalCPUs = int64(n)
			sources["logical_cpus"] = "os.cpu_count"
		}
	}
	memAvailEst := false
	if b, ok := env["memory_available_is_estimate"].(bool); ok {
		memAvailEst = b
	}
	var pageFile any
	if system == "Windows" {
		pageFile = env["page_file_total_bytes"]
	}

	result := map[string]any{
		"observed_at":                  nowISO(),
		"platform":                     system,
		"os_version":                   osVersion,
		"architecture":                 ArchitectureName(),
		"cpu_model":                    env["cpu_model"],
		"cpu_features":                 cpuFeatures,
		"logical_cpus":                 logicalCPUs,
		"physical_cpus":                env["physical_cpus"],
		"memory_total_bytes":           env["memory_total_bytes"],
		"memory_available_bytes":       env["mem_available_bytes"],
		"memory_available_is_estimate": memAvailEst,
		"page_file_total_bytes":        pageFile,
		"ac_online":                    env["ac_online"],
		"disk_free_bytes":              diskFree,
		"disk_path":                    resolvedDisk,
		"gpu":                          gpu,
	}
	if system == "Darwin" {
		result["apple_silicon"] = env["apple_silicon"]
		result["xcode_clt_installed"] = env["xcode_clt_installed"]
	}

	defaultSrc := "not_measured"
	if envInjected {
		defaultSrc = "runtime_environment"
	}
	tracked := make([]string, 0, len(trackedHWFields)+1)
	tracked = append(tracked, trackedHWFields...)
	if system == "Windows" {
		tracked = append(tracked, "page_file_total_bytes")
	} else {
		sources["page_file_total_bytes"] = "platform.system"
		missing["page_file_total_bytes"] = "not_applicable_non_windows"
	}
	for _, field := range tracked {
		if _, exists := sources[field]; !exists {
			sources[field] = defaultSrc
		}
	}
	for _, field := range append(tracked, "os_version") {
		if result[field] == nil {
			if _, exists := missing[field]; !exists {
				missing[field] = "not_reported"
			}
		} else {
			delete(missing, field)
		}
	}
	sources["cpu_features"] = featSource
	sources["disk_free_bytes"] = "shutil.disk_usage"
	sources["gpu"] = gpu["source"]
	for featName, reason := range featMissing {
		missing["cpu_features."+featName] = reason
	}
	if asString(gpu["status"]) == "unavailable" {
		reason := asString(gpu["reason"])
		if reason == "" {
			reason = "not_reported"
		}
		missing["gpu"] = reason
	}
	if vr := asMap(gpu["vendor_reasons"]); vr != nil {
		for vendor, rawReason := range vr {
			reason := asString(rawReason)
			if !(asString(gpu["status"]) == "unavailable" && vendor == "nvidia") && !benignSecondaryGPU[reason] {
				missing["gpu."+vendor] = reason
			}
		}
	}
	result["sources"] = sources
	result["missing"] = missing
	return result, nil
}
