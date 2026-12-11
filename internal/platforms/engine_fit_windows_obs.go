//go:build windows

package platforms

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os/exec"
	"slices"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"inferyard/internal/evidence"
)

const efWinTempOutputLimit = 64 * 1024

type efWinProcRow struct {
	start    int64
	parent   int
	rss      int64
	cpu      float64
	children []int
}

func efWinReadProcRow(pid int, deadline time.Time) (efWinProcRow, error) {
	if err := efWinCheckDeadline(deadline); err != nil {
		return efWinProcRow{}, err
	}
	start, err := StartTicks(pid)
	if err != nil {
		return efWinProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	parent, err := processParentPIDPlatform(pid)
	if err != nil || parent < 0 {
		return efWinProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return efWinProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	rss, _, _, memErr := memWinQueryMemory(h)
	var ct, et, kt, ut windows.Filetime
	timeErr := windows.GetProcessTimes(h, &ct, &et, &kt, &ut)
	_ = windows.CloseHandle(h)
	if memErr != nil || timeErr != nil || rss < 0 {
		return efWinProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	kernelTicks := (uint64(kt.HighDateTime) << 32) | uint64(kt.LowDateTime)
	userTicks := (uint64(ut.HighDateTime) << 32) | uint64(ut.LowDateTime)
	cpuSec := float64(kernelTicks+userTicks) / 1e7
	if math.IsNaN(cpuSec) || math.IsInf(cpuSec, 0) || cpuSec < 0 {
		return efWinProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	kidsMap, err := listDirectChildrenPlatform(pid)
	if err != nil {
		return efWinProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	kids := make([]int, 0, len(kidsMap))
	for k := range kidsMap {
		kids = append(kids, k)
	}
	slices.Sort(kids)
	start2, errS2 := StartTicks(pid)
	parent2, errP2 := processParentPIDPlatform(pid)
	if errS2 != nil || errP2 != nil || start2 != start || parent2 != parent {
		return efWinProcRow{}, preflightErr("engine_fit_process_tree_changed")
	}
	if err := efWinCheckDeadline(deadline); err != nil {
		return efWinProcRow{}, err
	}
	return efWinProcRow{start: start, parent: parent, rss: rss, cpu: cpuSec, children: kids}, nil
}

func engineFitResourceSnapshotPlatform(binding map[string]any) map[string]any {
	deadline := time.Now().Add(10 * time.Second)
	readMem := func() (int64, error) {
		if err := efWinCheckDeadline(deadline); err != nil {
			return 0, err
		}
		_, avail, _, ok := readWindowsMemory()
		if !ok || avail < 0 {
			return 0, preflightErr("system_memory_unavailable")
		}
		if err := efWinCheckDeadline(deadline); err != nil {
			return 0, err
		}
		return avail, nil
	}
	readTree := func() (int64, float64, int, map[string]any, error) {
		rootPID, okP := strictInt(binding["pid"])
		rootTicks, okT := strictInt(binding["start_ticks"])
		if !okP || rootPID < 1 || !okT || rootTicks < 1 {
			return 0, 0, 0, nil, preflightErr("engine_fit_service_identity_changed")
		}
		rows := map[int]efWinProcRow{}
		pending := [][2]int{{int(rootPID), -1}}
		for len(pending) > 0 {
			cur := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			pid, parent := cur[0], cur[1]
			if _, exists := rows[pid]; exists || len(rows) >= 256 {
				return 0, 0, 0, nil, preflightErr("engine_fit_process_tree_changed")
			}
			row, err := efWinReadProcRow(pid, deadline)
			if err != nil {
				return 0, 0, 0, nil, err
			}
			if (parent < 0 && row.start != rootTicks) || (parent >= 0 && row.parent != parent) {
				return 0, 0, 0, nil, preflightErr("engine_fit_service_identity_changed")
			}
			rows[pid] = row
			for _, child := range row.children {
				pending = append(pending, [2]int{child, pid})
			}
		}
		var totalRSS int64
		var totalCPU float64
		for pid, row := range rows {
			after, err := efWinReadProcRow(pid, deadline)
			if err != nil {
				return 0, 0, 0, nil, err
			}
			if after.start != row.start || after.parent != row.parent || !slices.Equal(after.children, row.children) {
				return 0, 0, 0, nil, preflightErr("engine_fit_process_tree_changed")
			}
			if after.cpu < row.cpu {
				return 0, 0, 0, nil, preflightErr("engine_fit_process_counter_unavailable")
			}
			totalRSS += row.rss
			totalCPU += row.cpu
		}
		return totalRSS, totalCPU, len(rows), nil, nil
	}
	return EngineFitBuildResourceSnapshot(EngineFitWindowsScope(), readMem, readTree)
}

func efWinReadNvidiaTemp(ctx context.Context, exe string) (string, error) {
	qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(qCtx, exe, "--query-gpu=index,temperature.gpu", "--format=csv,noheader,nounits")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", preflightErr("nvidia_temperature_query_unreadable")
	}
	if err := cmd.Start(); err != nil {
		return "", preflightErr("nvidia_temperature_query_unreadable")
	}
	var buf bytes.Buffer
	_, rErr := io.Copy(&buf, io.LimitReader(stdout, efWinTempOutputLimit+1))
	wErr := cmd.Wait()
	if errors.Is(qCtx.Err(), context.DeadlineExceeded) {
		return "", preflightErr("nvidia_temperature_query_timeout")
	}
	if rErr != nil {
		return "", preflightErr("nvidia_temperature_query_unreadable")
	}
	if buf.Len() > efWinTempOutputLimit {
		return "", preflightErr("nvidia_temperature_output_too_large")
	}
	if wErr != nil {
		return "", preflightErr("nvidia_temperature_query_failed")
	}
	raw := buf.Bytes()
	for _, b := range raw {
		if b > 127 {
			return "", preflightErr("nvidia_temperature_query_unavailable")
		}
	}
	return string(raw), nil
}

func engineFitCollectTemperaturesPlatform(ctx context.Context) []map[string]any {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now().UnixNano()
	var readings []efWinTempReading
	exe, err := exec.LookPath("nvidia-smi")
	if err != nil {
		readings = []efWinTempReading{{source: "nvidia-smi:unavailable", reason: "nvidia_temperature_tool_unavailable"}}
	} else if raw, qErr := efWinReadNvidiaTemp(ctx, exe); qErr != nil {
		reason := "nvidia_temperature_query_unavailable"
		if pe, ok := qErr.(*evidence.PreflightError); ok && pe.Code != "" {
			reason = pe.Code
		}
		readings = []efWinTempReading{{source: "nvidia-smi:unavailable", reason: reason}}
	} else if parsed, pErr := efParseWindowsNvidiaTempCSV(raw); pErr != nil {
		readings = []efWinTempReading{{source: "nvidia-smi:unavailable", reason: "nvidia_temperature_query_unavailable"}}
	} else {
		readings = parsed
	}
	finished := time.Now().UnixNano()
	if finished < started {
		finished = started
	}
	out := make([]map[string]any, 0, len(readings))
	for _, r := range readings {
		out = append(out, SensorSample(
			"windows-nvidia-temperature.v1", "engine_fit", nil, "temperature", r.source,
			"celsius", "gpu_temperature_reported", r.value, r.value, r.reason, started, finished,
		))
	}
	return out
}
