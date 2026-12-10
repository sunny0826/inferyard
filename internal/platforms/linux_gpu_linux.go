//go:build linux

package platforms

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"inferyard/internal/evidence"
)

var pciBusRE = regexp.MustCompile(`^(?:([0-9a-f]{4}):)?([0-9a-f]{2}:[0-9a-f]{2}\.[0-9a-f])$`)

func normalizePCIBus(raw string) string {
	m := pciBusRE.FindStringSubmatch(strings.ToLower(strings.TrimSpace(raw)))
	if len(m) != 3 {
		return ""
	}
	domain := m[1]
	if domain == "" {
		domain = "0000"
	}
	return domain + ":" + m[2]
}

func sysfsPCIBus(devDir string) string {
	if uevent, ok := readTrimmedFile(evidence.JoinRaw(devDir, "uevent")); ok {
		for _, line := range strings.Split(uevent, "\n") {
			k, v, has := strings.Cut(line, "=")
			if has && strings.TrimSpace(k) == "PCI_SLOT_NAME" {
				if bus := normalizePCIBus(v); bus != "" {
					return bus
				}
			}
		}
	}
	if resolved, err := evidence.ResolvePath(devDir); err == nil {
		return normalizePCIBus(filepath.Base(resolved))
	}
	return ""
}

func rocmSMINamesByBus(ctx context.Context) map[string]string {
	exe, err := exec.LookPath("rocm-smi")
	if err != nil || exe == "" {
		return map[string]string{}
	}
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(qCtx, exe, "--showbus", "--showproductname", "--json").Output()
	if err != nil {
		return map[string]string{}
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		return map[string]string{}
	}
	names := map[string]string{}
	for _, rawVal := range doc {
		row := asMap(rawVal)
		if row == nil {
			continue
		}
		bus := normalizePCIBus(asString(row["PCI Bus"]))
		if bus == "" {
			continue
		}
		for _, k := range []string{"Card Series", "Card Model", "Market Name"} {
			if name := strings.TrimSpace(asString(row[k])); name != "" {
				names[bus] = name
				break
			}
		}
	}
	return names
}

func boundedIntFromFile(path string, minimum int64) *int64 {
	text, ok := readTrimmedFile(path)
	if !ok || text == "" {
		return nil
	}
	v, err := strconv.ParseInt(text, 10, 64)
	if err != nil || v < minimum {
		return nil
	}
	return &v
}

// AMDLinuxSnapshot probes /sys/class/drm/card*/device for AMD GPUs (0x1002) with rocm-smi enrichment.
func AMDLinuxSnapshot(ctx context.Context, sysfsRoot string, rocmNames map[string]string) map[string]any {
	root := sysfsRoot
	if root == "" {
		root = "/sys"
	}
	drmDir := evidence.JoinRaw(evidence.JoinRaw(root, "class"), "drm")
	info, err := os.Stat(drmDir)
	if err != nil || !info.IsDir() {
		return unavailGPU("drm_sysfs_unavailable")
	}
	entries, err := os.ReadDir(drmDir)
	if err != nil {
		return unavailGPU("drm_sysfs_unreadable")
	}
	cards := []string{}
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, "card") && len(name) > 4 {
			if _, err := strconv.Atoi(name[4:]); err == nil {
				cards = append(cards, name)
			}
		}
	}
	sort.Strings(cards)

	resolvedROCm := rocmNames
	devices := []map[string]any{}
	for _, cardName := range cards {
		devDir := evidence.JoinRaw(evidence.JoinRaw(drmDir, cardName), "device")
		vendor, ok := readTrimmedFile(evidence.JoinRaw(devDir, "vendor"))
		if !ok || strings.ToLower(vendor) != "0x1002" {
			continue
		}
		if resolvedROCm == nil {
			if sysfsRoot == "" {
				resolvedROCm = rocmSMINamesByBus(ctx)
			} else {
				resolvedROCm = map[string]string{}
			}
		}
		rawPCI, _ := readTrimmedFile(evidence.JoinRaw(devDir, "device"))
		pciID := strings.ToLower(rawPCI)
		var pciAny, archAny any
		if pciID != "" {
			pciAny = pciID
			if arch, ok := amdPCIArch[pciID]; ok {
				archAny = arch
			}
		}
		totalPtr := boundedIntFromFile(evidence.JoinRaw(devDir, "mem_info_vram_total"), 1)
		usedPtr := boundedIntFromFile(evidence.JoinRaw(devDir, "mem_info_vram_used"), 0)
		var totalAny, freeAny any
		memKind := "unmeasured"
		if totalPtr != nil {
			totalAny = *totalPtr
			memKind = "dedicated"
			if usedPtr != nil && *usedPtr <= *totalPtr {
				freeAny = *totalPtr - *usedPtr
			}
		}
		missing := map[string]any{}
		for _, pair := range []struct {
			k string
			v any
		}{
			{"pci_device_id", pciAny},
			{"memory_total_bytes", totalAny},
			{"memory_free_bytes", freeAny},
			{"arch_family", archAny},
		} {
			if pair.v == nil {
				missing[pair.k] = "not_reported"
			}
		}
		pciBus := sysfsPCIBus(devDir)
		productName := ""
		if pciBus != "" {
			productName = resolvedROCm[pciBus]
		}
		if productName == "" {
			productName, _ = readTrimmedFile(evidence.JoinRaw(devDir, "product_name"))
		}
		if productName == "" {
			if pciID != "" {
				productName = fmt.Sprintf("AMD Radeon (%s)", pciID)
			} else {
				productName = "AMD Radeon GPU"
			}
		}
		idx, _ := strconv.Atoi(cardName[4:])
		devices = append(devices, map[string]any{
			"index":              idx,
			"vendor":             "amd",
			"name":               productName,
			"pci_device_id":      pciAny,
			"arch_family":        archAny,
			"memory_kind":        memKind,
			"memory_total_bytes": totalAny,
			"memory_free_bytes":  freeAny,
			"missing":            missing,
		})
	}
	if len(devices) == 0 {
		return unavailGPU("no_amd_devices")
	}
	return map[string]any{
		"status":  "observed",
		"source":  "sysfs_drm",
		"devices": devices,
	}
}

func amdSnapshotPlatform(ctx context.Context, _ bool) map[string]any {
	return AMDLinuxSnapshot(ctx, "", nil)
}
