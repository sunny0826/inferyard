//go:build darwin

package catalog

import (
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

func detectLocalHardwarePlatform(diskPath string) HardwareProfile {
	hw := HardwareProfile{
		Platform: "Darwin",
		Backend:  "cpu",
	}
	if mem, err := unix.SysctlUint64("hw.memsize"); err == nil && mem > 0 {
		hw.RAMTotalBytes = int64(mem)
	}
	var st unix.Statfs_t
	if err := unix.Statfs(diskPath, &st); err == nil {
		free := int64(st.Bavail) * int64(st.Bsize)
		if free >= 0 {
			hw.DiskFreeBytes = &free
		}
	}
	osVer, _ := unix.Sysctl("kern.osproductversion")
	brand, _ := unix.Sysctl("machdep.cpu.brand_string")
	brand = strings.TrimSpace(brand)
	isArm64 := runtime.GOARCH == "arm64"
	if !isArm64 {
		if v, err := unix.SysctlUint32("hw.optional.arm64"); err == nil && v == 1 {
			isArm64 = true
		}
	}
	verTuple := parseVersion(osVer, 3)
	metalOSOK := verTuple == nil || compareVersionTuple(verTuple, []int{MinMacOSMetalMajor, MinMacOSMetalMinor}) >= 0
	if isArm64 && metalOSOK {
		hw.Backend = "metal"
		hw.VRAMBytes = int64(float64(hw.RAMTotalBytes) * 0.75)
		if brand != "" {
			hw.GPULabel = brand
		} else {
			hw.GPULabel = "Apple Silicon"
		}
	}
	return hw
}
