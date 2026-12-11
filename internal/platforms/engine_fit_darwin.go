//go:build darwin

package platforms

import (
	"context"
	"fmt"
	"math"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"syscall"
	"time"
)

var (
	efDarwinUUIDRe = regexp.MustCompile(`"IOPlatformUUID"\s*=\s*"([0-9A-Fa-f-]+)"`)
	efMacOSScope   = map[string]any{
		"processes":        "bound_pid_and_observed_live_descendants_via_psutil_Process_children",
		"rss":              "psutil:Process.memory_info:rss_bytes; summed_shared_pages_may_be_counted_more_than_once",
		"cpu":              "psutil:Process.cpu_times:user+system_seconds; cumulative_live_processes_excludes_exited_children",
		"memory_available": "psutil:virtual_memory:available_bytes; host_not_model_attribution",
		"process_start":    "psutil:macos:raw_kernel_starttime:microseconds",
	}
)

func engineFitMachineIdentityPlatform() (string, string, error) {
	if id := efDarwinIOKitPlatformUUID(); id != "" {
		if canon, ok := efCanonicalNonZeroUUID(id); ok {
			return canon, "IOPlatformExpertDevice:IOPlatformUUID", nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err == nil {
		if m := efDarwinUUIDRe.FindSubmatch(out); len(m) == 2 {
			if canon, ok := efCanonicalNonZeroUUID(string(m[1])); ok {
				return canon, "IOPlatformExpertDevice:IOPlatformUUID", nil
			}
		}
	}
	return "", "", preflightErr("engine_fit_host_identity_unavailable")
}

func efDarwinIOKitPlatformUUID() string {
	fn, err := loadDarwinCFIOKit()
	if err != nil {
		return ""
	}
	matching := fn.ioServiceMatching("IOPlatformExpertDevice")
	if matching == 0 {
		return ""
	}
	var iter uint32
	if fn.ioServiceGetMatchingServices(0, matching, &iter) != 0 {
		return ""
	}
	defer func() {
		if iter != 0 {
			fn.ioObjectRelease(iter)
		}
	}()
	for {
		entry := fn.ioIteratorNext(iter)
		if entry == 0 {
			return ""
		}
		val := asString(ioSearchProperty(fn, entry, "IOPlatformUUID"))
		fn.ioObjectRelease(entry)
		if val != "" {
			return val
		}
	}
}

func engineFitHostHardwarePlatform() (string, int64, int64, error) {
	cpuModel, okCPU := cachedSysctlStringDarwin("machdep.cpu.brand_string")
	logicalCPUs, okCores := cachedSysctlIntDarwin("hw.logicalcpu")
	memTotal, okMem := cachedSysctlIntDarwin("hw.memsize")
	if !okCPU || !okCores || !okMem || cpuModel == "" || logicalCPUs <= 0 || memTotal <= 0 {
		return "", 0, 0, preflightErr("engine_fit_host_hardware_unavailable")
	}
	return cpuModel, logicalCPUs, memTotal, nil
}

func efDarwinStampFromInfo(info os.FileInfo) (efFileStamp, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return efFileStamp{}, preflightErr("engine_fit_model_unreadable")
	}
	return efFileStamp{
		Dev:     uint64(uint32(st.Dev)),
		InoLo:   st.Ino,
		Mode:    uint32(st.Mode),
		Size:    st.Size,
		MtimeNS: st.Mtimespec.Nano(),
		CtimeNS: st.Ctimespec.Nano(),
		IsReg:   info.Mode().IsRegular(),
		IsDir:   info.IsDir(),
	}, nil
}

func engineFitPathStamp(p string, lstat bool) (efFileStamp, error) {
	var (
		info os.FileInfo
		err  error
	)
	if lstat {
		info, err = os.Lstat(p)
	} else {
		info, err = os.Stat(p)
	}
	if err != nil {
		return efFileStamp{}, err
	}
	return efDarwinStampFromInfo(info)
}

func engineFitStableFileDigestPlatform(p string) (string, int64, error) {
	before, err := engineFitPathStamp(p, false)
	if err != nil {
		return "", 0, err
	}
	link, err := engineFitPathStamp(p, true)
	if err != nil {
		return "", 0, err
	}
	if !before.IsReg {
		return "", 0, preflightErr("engine_fit_not_regular_file")
	}
	fd, err := syscall.Open(p, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", 0, err
	}
	f := os.NewFile(uintptr(fd), p)
	defer f.Close()
	fi1, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	st1, err := efDarwinStampFromInfo(fi1)
	if err != nil || st1 != before {
		return "", 0, preflightErr("engine_fit_file_changed")
	}
	digest, err := EngineFitBoundedStreamSHA256(f, before.Size)
	if err != nil {
		return "", 0, err
	}
	fi2, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	st2, err := efDarwinStampFromInfo(fi2)
	if err != nil || st2 != before {
		return "", 0, preflightErr("engine_fit_file_changed")
	}
	afterStat, err1 := engineFitPathStamp(p, false)
	afterLink, err2 := engineFitPathStamp(p, true)
	if err1 != nil || err2 != nil || afterStat != before || afterLink != link {
		return "", 0, preflightErr("engine_fit_file_changed")
	}
	return digest, before.Size, nil
}

func efDarwinVerifyUniqueListener(pid int, address string, port int) (string, error) {
	targetAddr, err := netip.ParseAddr(address)
	if err != nil || targetAddr.Zone() != "" {
		return "", preflightErr("engine_fit_service_identity_unavailable")
	}
	allowed := map[int]struct{}{pid: {}}
	matched, ok := darwinNativeTCPListenerMatches(targetAddr, port, allowed)
	if !ok || len(matched) == 0 {
		lsofMatches, lsofErr := lsofTCPListenerMatches(targetAddr, port)
		if lsofErr != nil {
			return "", preflightErr("engine_fit_listener_identity_unavailable")
		}
		matched = lsofMatches
	}
	pidCount := 0
	for _, m := range matched {
		if m.HasPID && m.PID == pid {
			pidCount++
		}
	}
	if pidCount != 1 {
		return "", preflightErr("endpoint_pid_mismatch")
	}
	if len(matched) != 1 {
		return "", preflightErr("engine_fit_listener_ambiguous_or_changed")
	}
	return fmt.Sprintf("macos:tcp:%s:%d:pid:%d", address, port, pid), nil
}

func engineFitBindServicePlatform(engine, modelPath string, pid int, rawURL string) (map[string]any, error) {
	if (engine != "vllm" && engine != "llama-cpp" && engine != "mlx-lm") || pid < 1 {
		return nil, preflightErr("engine_fit_invalid_service")
	}
	origin, address, port, err := EngineFitServiceOrigin(rawURL)
	if err != nil {
		return nil, err
	}
	snap, err := InspectLiveProcess(pid)
	if err != nil {
		return nil, efToPreflight(err, "engine_fit_service_identity_unavailable")
	}
	if !snap.SameUser {
		return nil, preflightErr("engine_fit_service_user_mismatch")
	}
	rawArgv := efJoinRawArgv(snap.Argv)
	startup, source, extras, err := EngineFitStartupBinding(engine, snap.Argv, snap.Executable, snap.CWD)
	if err != nil {
		return nil, efToPreflight(err, "engine_fit_service_identity_unavailable")
	}
	model, err := EngineFitValidateModel(startup, modelPath, source)
	if err != nil {
		return nil, efToPreflight(err, "engine_fit_service_identity_unavailable")
	}
	modelDev, modelIno, okID := FileDeviceInode(model)
	if !okID {
		return nil, preflightErr("engine_fit_service_identity_unavailable")
	}
	exeBefore, err := engineFitPathStamp(snap.Executable, false)
	if err != nil {
		return nil, preflightErr("engine_fit_service_identity_unavailable")
	}
	exeDigest, _, err := EngineFitStableFileDigest(snap.Executable)
	if err != nil {
		return nil, efToPreflight(err, "engine_fit_service_identity_unavailable")
	}
	listenerID, err := efDarwinVerifyUniqueListener(pid, address, port)
	if err != nil {
		return nil, err
	}
	if engine == "mlx-lm" {
		s2, src2, ext2, rErr := EngineFitStartupBinding(engine, snap.Argv, snap.Executable, snap.CWD)
		if rErr != nil || s2 != startup || src2 != source || asString(ext2["entrypoint_sha256"]) != asString(extras["entrypoint_sha256"]) {
			return nil, preflightErr("engine_fit_service_identity_changed")
		}
	}
	afterSnap, err := InspectLiveProcess(pid)
	afterExe, exeErr := engineFitPathStamp(snap.Executable, false)
	afterDev, afterIno, okAfterID := FileDeviceInode(model)
	stStartup, sErr1 := os.Stat(startup)
	stModel, sErr2 := os.Stat(model)
	if err != nil || !afterSnap.SameUser || !sameLiveSnapshot(afterSnap, snap) ||
		exeErr != nil || afterExe != exeBefore ||
		!okAfterID || afterDev != modelDev || afterIno != modelIno ||
		sErr1 != nil || sErr2 != nil || !os.SameFile(stStartup, stModel) {
		return nil, preflightErr("engine_fit_service_identity_changed")
	}
	return EngineFitFormatServiceBinding(EngineFitServiceBindingInput{
		PID:              pid,
		StartTicks:       snap.StartTicks,
		Origin:           origin,
		Address:          address,
		Port:             port,
		ExecutableSHA256: exeDigest,
		RawArgv:          rawArgv,
		CWD:              snap.CWD,
		HasCWD:           true,
		Engine:           engine,
		ModelPath:        model,
		ModelDevice:      modelDev,
		ModelInode:       modelIno,
		ModelSource:      source,
		ListenerInode:    nil,
		ListenerIdentity: listenerID,
		ListenerSource:   "lsof:TCP:LISTEN:pid",
		Extras:           extras,
	}), nil
}

type efDarwinProcRow struct {
	start    int64
	parent   int
	rss      int64
	cpu      float64
	children []int
}

func efDarwinReadProcRow(pid int) (efDarwinProcRow, error) {
	info, start, _, err := darwinReadBSDInfo(pid)
	if err != nil {
		return efDarwinProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	rssU, err := ProcessRSS(pid)
	if err != nil || rssU > math.MaxInt64 {
		return efDarwinProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	cpuC, cpuReason := readNativeProcessCPU(pid, start)
	if cpuReason != "" || cpuC.userTicks < 0 || cpuC.systemTicks < 0 {
		return efDarwinProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	kidsMap, err := listDirectChildrenPlatform(pid)
	if err != nil {
		return efDarwinProcRow{}, preflightErr("engine_fit_process_tree_changed")
	}
	kids := make([]int, 0, len(kidsMap))
	for k := range kidsMap {
		kids = append(kids, k)
	}
	slices.Sort(kids)
	info2, start2, _, err2 := darwinReadBSDInfo(pid)
	if err2 != nil || start2 != start || info2.PPID != info.PPID {
		return efDarwinProcRow{}, preflightErr("engine_fit_process_tree_changed")
	}
	return efDarwinProcRow{
		start:    start,
		parent:   int(info.PPID),
		rss:      int64(rssU),
		cpu:      float64(cpuC.userTicks+cpuC.systemTicks) / 1e6,
		children: kids,
	}, nil
}

func engineFitResourceSnapshotPlatform(binding map[string]any) map[string]any {
	readMem := func() (int64, error) {
		avail, ok := VMAvailableBytes()
		if !ok || avail < 0 {
			return 0, preflightErr("system_memory_unavailable")
		}
		return avail, nil
	}
	readTree := func() (int64, float64, int, map[string]any, error) {
		rootPID, okP := strictInt(binding["pid"])
		rootTicks, okT := strictInt(binding["start_ticks"])
		if !okP || rootPID < 1 || !okT || rootTicks < 1 {
			return 0, 0, 0, nil, preflightErr("engine_fit_service_identity_changed")
		}
		rows := map[int]efDarwinProcRow{}
		pending := [][2]int{{int(rootPID), -1}}
		for len(pending) > 0 {
			cur := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			pid, parent := cur[0], cur[1]
			if _, exists := rows[pid]; exists || len(rows) >= 10000 {
				return 0, 0, 0, nil, preflightErr("engine_fit_process_tree_changed")
			}
			row, err := efDarwinReadProcRow(pid)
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
			after, err := efDarwinReadProcRow(pid)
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
	return EngineFitBuildResourceSnapshot(efMacOSScope, readMem, readTree)
}

func engineFitCollectTemperaturesPlatform(_ context.Context) []map[string]any {
	sensors := NewMacOSSensors()
	defer sensors.Close()
	raw := sensors.Collect("engine_fit", nil)
	out := make([]map[string]any, 0, len(raw))
	for _, s := range raw {
		if asString(s["metric_name"]) == "temperature" {
			out = append(out, s)
		}
	}
	return out
}
