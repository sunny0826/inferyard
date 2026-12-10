//go:build windows

package platforms

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"
)

const (
	winDisplayClassKey = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`
	winCIMScript       = "Get-CimInstance Win32_VideoController | Select-Object Name,DriverVersion,AdapterRAM,PNPDeviceID | ConvertTo-Json -Compress"
)

var winPCIDevRE = regexp.MustCompile(`DEV_([0-9A-F]{4})`)

func queryWinRegStr(k registry.Key, name string) string {
	if s, _, err := k.GetStringValue(name); err == nil {
		return strings.TrimSpace(s)
	}
	if multi, _, err := k.GetStringsValue(name); err == nil {
		return strings.TrimSpace(strings.Join(multi, " "))
	}
	return ""
}

func isFourDigits(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func readWinRegDisplayAdapters() ([]map[string]any, bool) {
	root, err := registry.OpenKey(registry.LOCAL_MACHINE, winDisplayClassKey, registry.READ)
	if err != nil {
		return nil, false
	}
	defer root.Close()
	names, err := root.ReadSubKeyNames(256)
	if err != nil && len(names) == 0 {
		return nil, false
	}
	rows := []map[string]any{}
	for _, subName := range names {
		if !isFourDigits(subName) {
			continue
		}
		sub, err := registry.OpenKey(root, subName, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		desc := queryWinRegStr(sub, "DriverDesc")
		pnp := queryWinRegStr(sub, "MatchingDeviceId")
		if pnp == "" {
			pnp = queryWinRegStr(sub, "ComponentId")
		}
		driver := queryWinRegStr(sub, "DriverVersion")
		_ = sub.Close()
		if desc != "" || pnp != "" {
			rows = append(rows, map[string]any{
				"Name":          desc,
				"DriverVersion": driver,
				"PNPDeviceID":   pnp,
			})
		}
	}
	return rows, true
}

func buildWindowsAMDDevices(rows []map[string]any) []map[string]any {
	devices := []map[string]any{}
	for idx, row := range rows {
		if row == nil {
			continue
		}
		name := strings.TrimSpace(asString(row["Name"]))
		pnp := strings.ToUpper(strings.TrimSpace(asString(row["PNPDeviceID"])))
		low := strings.ToLower(name)
		if !strings.Contains(pnp, "VEN_1002") && !strings.Contains(low, "amd") && !strings.Contains(low, "radeon") {
			continue
		}
		var driverAny any
		if drv := strings.TrimSpace(asString(row["DriverVersion"])); drv != "" {
			driverAny = drv
		}
		var pciAny, archAny any
		if m := winPCIDevRE.FindStringSubmatch(pnp); len(m) == 2 {
			pciID := "0x" + strings.ToLower(m[1])
			pciAny = pciID
			if arch, ok := amdPCIArch[pciID]; ok {
				archAny = arch
			}
		}
		missing := map[string]any{
			"memory_total_bytes": "windows_wmi_32bit_cap",
			"memory_free_bytes":  "not_measured",
		}
		if driverAny == nil {
			missing["driver_version"] = "not_reported"
		}
		if pciAny == nil {
			missing["pci_device_id"] = "not_reported"
		}
		if archAny == nil {
			missing["arch_family"] = "not_reported"
		}
		if name == "" {
			name = "AMD Radeon GPU"
		}
		devices = append(devices, map[string]any{
			"index":              idx,
			"vendor":             "amd",
			"name":               name,
			"driver_version":     driverAny,
			"pci_device_id":      pciAny,
			"arch_family":        archAny,
			"memory_kind":        "unmeasured",
			"memory_total_bytes": nil,
			"memory_free_bytes":  nil,
			"missing":            missing,
		})
	}
	return devices
}

func parseWindowsAMDAdapters(stdout string) ([]map[string]any, error) {
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return []map[string]any{}, nil
	}
	var raw any
	if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
		return nil, err
	}
	var rows []map[string]any
	switch v := raw.(type) {
	case []any:
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				rows = append(rows, m)
			}
		}
	case map[string]any:
		rows = []map[string]any{v}
	}
	return buildWindowsAMDDevices(rows), nil
}

// AMDWindowsSnapshot probes Windows Registry display class with optional PowerShell CIM fallback.
func AMDWindowsSnapshot(ctx context.Context, allowPowerShell bool) map[string]any {
	if rows, ok := readWinRegDisplayAdapters(); ok {
		devs := buildWindowsAMDDevices(rows)
		if len(devs) == 0 {
			return unavailGPU("no_amd_devices")
		}
		return map[string]any{
			"status":  "observed",
			"source":  "winreg_display_class",
			"devices": devs,
		}
	}
	if !allowPowerShell {
		return unavailGPU("no_amd_devices")
	}
	ps, err := exec.LookPath("powershell")
	if err != nil || ps == "" {
		ps, err = exec.LookPath("pwsh")
		if err != nil || ps == "" {
			return unavailGPU("powershell_not_found")
		}
	}
	qCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(qCtx, ps, "-NoProfile", "-NonInteractive", "-Command", winCIMScript)
	applyNoWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(qCtx.Err(), context.DeadlineExceeded) {
			return unavailGPU("probe_timeout")
		}
		return unavailGPU("windows_gpu_query_failed")
	}
	devs, err := parseWindowsAMDAdapters(string(out))
	if err != nil {
		return unavailGPU("windows_gpu_query_failed")
	}
	if len(devs) == 0 {
		return unavailGPU("no_amd_devices")
	}
	return map[string]any{
		"status":  "observed",
		"source":  "win32_video_controller",
		"devices": devs,
	}
}

func amdSnapshotPlatform(ctx context.Context, allowPS bool) map[string]any {
	return AMDWindowsSnapshot(ctx, allowPS)
}
