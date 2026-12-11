//go:build darwin

package platforms

import (
	"context"
	"fmt"
	"strings"
)

func recordHostField(values, sources, missing map[string]any, field string, val any, source, missReason string) {
	values[field] = val
	sources[field] = source
	if val == nil {
		missing[field] = missReason
	}
}

func hostSnapshotPlatform(ctx context.Context) map[string]any {
	values := map[string]any{}
	sources := map[string]any{}
	missing := map[string]any{}

	var cpuModel any
	if s, ok := cachedSysctlStringDarwin("machdep.cpu.brand_string"); ok {
		cpuModel = s
	}
	recordHostField(values, sources, missing, "cpu_model", cpuModel, "sysctl:machdep.cpu.brand_string", "not_reported")

	for _, item := range []struct {
		field string
		key   string
	}{
		{"logical_cpus", "hw.logicalcpu"},
		{"physical_cpus", "hw.physicalcpu"},
		{"memory_total_bytes", "hw.memsize"},
	} {
		var val any
		if n, ok := cachedSysctlIntDarwin(item.key); ok && n > 0 {
			val = n
		}
		recordHostField(values, sources, missing, item.field, val, "sysctl:"+item.key, "not_reported")
	}
	if values["logical_cpus"] == nil {
		if n, ok := cachedSysctlIntDarwin("hw.ncpu"); ok && n > 0 {
			values["logical_cpus"] = n
			sources["logical_cpus"] = "sysctl:hw.ncpu"
			delete(missing, "logical_cpus")
		}
	}

	var appleSilicon any
	if arm, ok := cachedSysctlIntDarwin("hw.optional.arm64"); ok && (arm == 0 || arm == 1) {
		appleSilicon = arm == 1
	}
	recordHostField(values, sources, missing, "apple_silicon", appleSilicon, "sysctl:hw.optional.arm64", "not_reported")

	var osVer any
	if v, ok := cachedSysctlStringDarwin("kern.osproductversion"); ok && v != "" {
		osVer = v
	}
	recordHostField(values, sources, missing, "os_version", osVer, "sw_vers:productVersion", "not_reported")

	var acVal any
	if acOnline, _ := ReadNativePower(); acOnline != nil {
		acVal = *acOnline
	}
	recordHostField(values, sources, missing, "ac_online", acVal, "iokit:IOPSCopyPowerSourcesInfo", "not_reported")

	var avail any
	if a, ok := VMAvailableBytes(); ok {
		if total, tok := validBytes(values["memory_total_bytes"]); !tok || a <= total {
			avail = a
		}
	}
	values["mem_available_bytes"] = avail
	values["memory_available_is_estimate"] = true
	sources["memory_available_bytes"] = "host_statistics64:free+inactive"
	if avail == nil {
		missing["memory_available_bytes"] = "invalid_output"
	}

	unified := values["apple_silicon"] == true
	values["apple_gpu"] = AppleGPUSnapshot(ctx, unified)

	cltOK, cltReason := XcodeCLTInstalled(ctx)
	var cltVal any
	if cltOK != nil {
		cltVal = *cltOK
	}
	values["xcode_clt_installed"] = cltVal
	sources["xcode_clt_installed"] = "xcode-select:-p"
	if cltOK == nil && cltReason != "" {
		missing["xcode_clt_installed"] = cltReason
	}

	values["sources"] = sources
	values["missing"] = missing
	return values
}

func cpuFeaturesPlatform() (map[string]any, string, map[string]string) {
	arch := strings.ToLower(ArchitectureName())
	if arch == "arm64" || arch == "aarch64" {
		return missingCPUFeatures("platform.machine", "not_applicable_arm64")
	}
	features := map[string]any{}
	missing := map[string]string{}
	for _, item := range []struct {
		name string
		key  string
	}{
		{"avx2", "hw.optional.avx2_0"},
		{"avx512", "hw.optional.avx512f"},
	} {
		if v, ok := cachedSysctlIntDarwin(item.key); ok && (v == 0 || v == 1) {
			features[item.name] = v == 1
		} else {
			features[item.name] = nil
			missing[item.name] = "not_reported"
		}
	}
	return features, "sysctl:hw.optional", missing
}

func amdSnapshotPlatform(_ context.Context, _ bool) map[string]any {
	return unavailGPU("unsupported_platform")
}

func normalizeDarwinPowerPolicy(powerPolicy map[string]any) any {
	if len(powerPolicy) == 0 {
		return nil
	}
	return powerPolicy
}

// EnvironmentSnapshot returns the macOS runtime environment snapshot matching macos_identity.py.
func EnvironmentSnapshot(ctx context.Context, constants map[string]any) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var total any
	if n, ok := cachedSysctlIntDarwin("hw.memsize"); ok && n > 0 {
		total = n
	}
	var available any
	if a, ok := VMAvailableBytes(); ok {
		if t, tok := validBytes(total); !tok || a <= t {
			available = a
		}
	}
	acPtr, powerPolicy := ReadNativePower()
	var acVal any
	acSources := map[string]any{}
	if acPtr != nil {
		acVal = *acPtr
		acSources["iokit:providing-power"] = "0"
		if *acPtr {
			acSources["iokit:providing-power"] = "1"
		}
	}
	var profile any
	if len(powerPolicy) > 0 {
		if low, ok := strictInt(powerPolicy["low_power_mode"]); ok {
			profile = fmt.Sprintf("macos-low-power:%d", low)
		}
	}
	swap := SwapSnapshot()
	osRel := constantValue(constants, "os_release", func() any {
		ver, _ := cachedSysctlStringDarwin("kern.osproductversion")
		return map[string]any{"ID": "macOS", "VERSION_ID": ver}
	})
	cpuModel := constantValue(constants, "cpu_model", func() any {
		if s, ok := cachedSysctlStringDarwin("machdep.cpu.brand_string"); ok {
			return s
		}
		return nil
	})
	bootVal := constantValue(constants, "boot_id", func() any {
		if b, err := BootID(); err == nil && b != "" {
			return b
		}
		return nil
	})
	durabilityVal := constantValue(constants, "evidence_durability", func() any { return durabilityMeta() })
	overrides := map[string]any{
		"boot_id":             bootVal,
		"memory_source":       "host_statistics64:free+inactive",
		"ac_sources":          acSources,
		"ac_online":           acVal,
		"profile":             profile,
		"macos_power_policy":  normalizeDarwinPowerPolicy(powerPolicy),
		"swap_pages":          map[string]any{"pswpin": swap["pswpin"], "pswpout": swap["pswpout"]},
		"swap_source":         swap["source"],
		"page_size_bytes":     swap["page_size_bytes"],
		"evidence_durability": durabilityVal,
		"limitations":         []string{"linux_cpufreq_not_applicable", "power_policy_is_sampled_not_atomic"},
	}
	return baseEnvironmentSnapshot(constants, "Darwin", osRel, cpuModel, total, available, overrides), nil
}
