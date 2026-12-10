package provisioning

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"inferyard/internal/platforms"
)

var (
	psMinNVIDIADriverMajor = 580
	psLinuxSourceFamilies  = map[string]bool{
		"glm": true, "qwen36": true, "flint": true, "gemma4": true, "lfm25": true, "ornith": true,
		"tiel": true, "minicpmv": true, "clover": true, "ornith122": true, "deepseek": true, "kolibri": true,
	}
	psNVCCVerRE = regexp.MustCompile(`(?i)release\s+(\d+)\.(\d+)`)
)

func psDefaultXcodeCLTCheck(ctx context.Context) bool {
	rc, out, ok := psRunProbe(ctx, 10*time.Second, "xcode-select", "-p")
	return ok && rc == 0 && strings.TrimSpace(out) != "" && psIsDirPath(strings.TrimSpace(out))
}

func psDefaultLinuxBuildToolsCheck(ctx context.Context, needNVCC bool, minCUDA [2]int) []string {
	var missing []string
	if _, err := exec.LookPath("g++"); err != nil {
		missing = append(missing, "g++")
	}
	if !needNVCC {
		return missing
	}
	nvcc, _ := exec.LookPath("nvcc")
	if nvcc == "" {
		for _, base := range []string{"/usr/local", "/opt"} {
			entries, err := os.ReadDir(base)
			if err != nil {
				continue
			}
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, e.Name())
			}
			sort.Sort(sort.Reverse(sort.StringSlice(names)))
			for _, n := range names {
				if strings.HasPrefix(n, "cuda") {
					if cand := filepath.Join(base, n, "bin", "nvcc"); psIsRegularFilePath(cand) {
						nvcc = cand
						break
					}
				}
			}
			if nvcc != "" {
				break
			}
		}
	}
	if nvcc == "" {
		return append(missing, "nvcc")
	}
	rc, out, ok := psRunProbe(ctx, 10*time.Second, nvcc, "--version")
	if !ok || rc != 0 {
		return append(missing, fmt.Sprintf("nvcc>=%d.%d", minCUDA[0], minCUDA[1]))
	}
	m := psNVCCVerRE.FindStringSubmatch(out)
	if len(m) != 3 {
		return append(missing, fmt.Sprintf("nvcc>=%d.%d", minCUDA[0], minCUDA[1]))
	}
	maj, _ := strconv.Atoi(m[1])
	minV, _ := strconv.Atoi(m[2])
	if maj < minCUDA[0] || (maj == minCUDA[0] && minV < minCUDA[1]) {
		return append(missing, fmt.Sprintf("nvcc>=%d.%d", minCUDA[0], minCUDA[1]))
	}
	return missing
}

func psCheckGPUAndBuildTools(ctx context.Context, system, backend, family string, gpuProbe func(context.Context, string) map[string]any, buildCheck func(bool) []string) []map[string]any {
	if system != "Linux" && system != "Windows" {
		return nil
	}
	if gpuProbe == nil {
		gpuProbe = platforms.DetectGPUs
	}
	res := gpuProbe(ctx, system)
	var devices []map[string]any
	if res != nil {
		switch raw := res["devices"].(type) {
		case []map[string]any:
			devices = raw
		case []any:
			for _, item := range raw {
				if m, ok := item.(map[string]any); ok {
					devices = append(devices, m)
				}
			}
		}
	}
	var nvidia, amd []map[string]any
	for _, d := range devices {
		switch strings.ToLower(fmt.Sprint(d["vendor"])) {
		case "nvidia":
			nvidia = append(nvidia, d)
		case "amd":
			amd = append(amd, d)
		}
	}
	if backend == "cuda" && len(nvidia) == 0 {
		return []map[string]any{psMakeBlocker("polystrata_nvidia_gpu_missing", "CUDA backend requested, but no NVIDIA GPU was detected.", "", nil)}
	}
	if backend == "hip" && len(amd) == 0 {
		return []map[string]any{psMakeBlocker("polystrata_amd_gpu_missing", "HIP backend requested, but no supported AMD GPU was detected.", "", nil)}
	}
	if (backend == "" || backend == "auto") && len(nvidia) == 0 && len(amd) == 0 {
		return []map[string]any{psMakeBlocker("polystrata_gpu_missing", "No supported NVIDIA or AMD GPU was detected for PolyStrata.", "", nil)}
	}
	var blockers []map[string]any
	usingCUDA := backend == "cuda" || (backend != "hip" && len(nvidia) > 0)
	usingHIP := backend == "hip" || (backend != "cuda" && len(nvidia) == 0 && len(amd) > 0)
	if usingCUDA {
		maxMajor := -1
		for _, d := range nvidia {
			if s, ok := d["driver_version"].(string); ok {
				if v := psParseVersion(s); len(v) > 0 && v[0] > maxMajor {
					maxMajor = v[0]
				}
			}
		}
		if maxMajor < 0 {
			blockers = append(blockers, psMakeBlocker("polystrata_nvidia_driver_unverified", "NVIDIA GPU driver version could not be verified.", "", nil))
		} else if maxMajor < psMinNVIDIADriverMajor {
			blockers = append(blockers, psMakeBlocker("polystrata_nvidia_driver_too_old",
				fmt.Sprintf("NVIDIA driver %d is below the required %d+ for PolyStrata CUDA 13.", maxMajor, psMinNVIDIADriverMajor), "", nil))
		}
	}
	if system == "Linux" {
		minCUDA, lowCC := [2]int{12, 0}, false
		for _, d := range nvidia {
			if cc := psParseVersion(fmt.Sprint(d["compute_capability"])); len(cc) >= 2 {
				if psCmpVer(cc, []int{12, 0}) >= 0 {
					minCUDA = [2]int{12, 8}
				}
				if psCmpVer(cc, []int{7, 5}) < 0 {
					lowCC = true
				}
			}
		}
		needsCUDABuild := usingCUDA && (psLinuxSourceFamilies[strings.ToLower(strings.TrimSpace(family))] || lowCC)
		if usingHIP || needsCUDABuild {
			chk := buildCheck
			if chk == nil {
				chk = func(need bool) []string { return psDefaultLinuxBuildToolsCheck(ctx, need, minCUDA) }
			}
			if missing := chk(needsCUDABuild); len(missing) > 0 {
				fix := ""
				for _, m := range missing {
					if m == "g++" {
						fix = "sudo apt install build-essential"
						break
					}
				}
				blockers = append(blockers, psMakeBlocker("polystrata_build_tools_missing",
					fmt.Sprintf("Missing Linux build tools required to compile PolyStrata without interactive sudo: %s.", strings.Join(missing, ", ")), fix, nil))
			}
		}
	}
	return blockers
}
