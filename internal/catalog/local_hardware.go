package catalog

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// DetectLocalHardware probes the local host for catalog fit evaluation under CGO_ENABLED=0
// without invoking Python. Explicit --hardware-json inputs bypass this probe.
func DetectLocalHardware(diskPath string) HardwareProfile {
	path := strings.TrimSpace(diskPath)
	if path == "" {
		if cwd, err := os.Getwd(); err == nil && cwd != "" {
			path = cwd
		} else {
			path = "."
		}
	}
	return detectLocalHardwarePlatform(path)
}

func probeNVIDIAGPU() (vramBytes int64, label string, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(
		ctx,
		"nvidia-smi",
		"--query-gpu=name,memory.total,compute_cap",
		"--format=csv,noheader,nounits",
	)
	out, err := cmd.Output()
	if err != nil {
		return 0, "", false
	}
	var bestVRAM int64
	var bestName string
	for _, rawLine := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Split(rawLine, ",")
		if len(parts) < 3 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		mib, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err != nil || mib <= 0 {
			continue
		}
		capStr := strings.TrimSpace(parts[2])
		if !isEligibleNVIDIA(map[string]any{"compute_capability": capStr}) {
			continue
		}
		bytesVal := int64(mib * 1024 * 1024)
		if bytesVal > bestVRAM {
			bestVRAM = bytesVal
			bestName = name
		}
	}
	if bestVRAM <= 0 {
		return 0, "", false
	}
	if bestName == "" {
		bestName = "NVIDIA GPU"
	}
	return bestVRAM, bestName, true
}
