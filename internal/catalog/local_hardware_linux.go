//go:build linux

package catalog

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func detectLocalHardwarePlatform(diskPath string) HardwareProfile {
	hw := HardwareProfile{
		Platform: "Linux",
		Backend:  "cpu",
	}
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			kib, parseErr := strconv.ParseInt(fields[1], 10, 64)
			if parseErr != nil || kib < 0 {
				continue
			}
			switch fields[0] {
			case "MemTotal:":
				hw.RAMTotalBytes = kib * 1024
			case "MemAvailable:":
				avail := kib * 1024
				hw.RAMAvailableBytes = &avail
			}
		}
	}
	var st unix.Statfs_t
	if err := unix.Statfs(diskPath, &st); err == nil {
		free := int64(st.Bavail) * int64(st.Bsize)
		if free >= 0 {
			hw.DiskFreeBytes = &free
		}
	}
	if vram, name, ok := probeNVIDIAGPU(); ok {
		hw.Backend = "cuda"
		hw.VRAMBytes = vram
		hw.GPULabel = name
		return hw
	}
	if vram, ok := probeLinuxAMDVram(); ok {
		hw.Backend = "hip"
		hw.VRAMBytes = vram
		hw.GPULabel = "AMD GPU"
	}
	return hw
}

func probeLinuxAMDVram() (int64, bool) {
	matches, err := filepath.Glob("/sys/class/drm/card*/device/mem_info_vram_total")
	if err != nil {
		return 0, false
	}
	var best int64
	for _, p := range matches {
		vendorBytes, err := os.ReadFile(filepath.Join(filepath.Dir(p), "vendor"))
		if err != nil || !strings.EqualFold(strings.TrimSpace(string(vendorBytes)), "0x1002") {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if v, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64); err == nil && v > best {
			best = v
		}
	}
	return best, best > 0
}
