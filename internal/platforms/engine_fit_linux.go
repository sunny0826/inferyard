//go:build linux

package platforms

import (
	"bytes"
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"inferyard/internal/evidence"
)

var efLinuxScope = map[string]any{
	"processes":        "bound_pid_and_observed_live_descendants_via_proc_task_children",
	"rss":              "/proc/PID/stat:rss_pages; summed_shared_pages_may_be_counted_more_than_once",
	"cpu":              "/proc/PID/stat:utime+stime; cumulative_live_processes_excludes_exited_children",
	"memory_available": "/proc/meminfo:MemAvailable; host_not_model_attribution",
}

func engineFitMachineIdentityPlatform() (string, string, error) {
	for _, path := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		val := strings.ToLower(strings.TrimSpace(string(raw)))
		if len(val) != 32 {
			continue
		}
		valid, nonZero := true, false
		for i := 0; i < len(val); i++ {
			c := val[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				valid = false
				break
			}
			if c != '0' {
				nonZero = true
			}
		}
		if valid && nonZero {
			return val, path, nil
		}
	}
	return "", "", preflightErr("engine_fit_host_identity_unavailable")
}

func engineFitHostHardwarePlatform() (string, int64, int64, error) {
	hw := hostSnapshotPlatform(context.Background())
	cpuModel := asString(hw["cpu_model"])
	logicalCPUs, okCores := strictInt(hw["logical_cpus"])
	memTotal, okMem := strictInt(hw["memory_total_bytes"])
	if cpuModel == "" || !okCores || logicalCPUs <= 0 || !okMem || memTotal <= 0 {
		return "", 0, 0, preflightErr("engine_fit_host_hardware_unavailable")
	}
	return cpuModel, logicalCPUs, memTotal, nil
}

func efLinuxStampFromInfo(info os.FileInfo) (efFileStamp, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return efFileStamp{}, preflightErr("engine_fit_model_unreadable")
	}
	return efFileStamp{
		Dev:     uint64(st.Dev),
		InoLo:   uint64(st.Ino),
		Mode:    uint32(st.Mode),
		Size:    st.Size,
		MtimeNS: st.Mtim.Nano(),
		CtimeNS: st.Ctim.Nano(),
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
	return efLinuxStampFromInfo(info)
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
	st1, err := efLinuxStampFromInfo(fi1)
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
	st2, err := efLinuxStampFromInfo(fi2)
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

func efLinuxRawArguments(procDir string) ([]byte, []string, error) {
	raw, err := os.ReadFile(filepath.Join(procDir, "cmdline"))
	if err != nil || len(raw) < 2 || raw[len(raw)-1] != 0 {
		return nil, nil, preflightErr("engine_fit_arguments_unavailable")
	}
	parts := bytes.Split(raw[:len(raw)-1], []byte{0})
	args := make([]string, len(parts))
	for i, part := range parts {
		args[i] = string(part)
	}
	return raw, args, nil
}

func efLinuxVerifyListener(procRoot string, pid int, address string, port int) (string, error) {
	targetAddr, err := netip.ParseAddr(address)
	if err != nil || targetAddr.Zone() != "" {
		return "", preflightErr("engine_fit_service_identity_unavailable")
	}
	netDir := filepath.Join(procRoot, strconv.Itoa(pid), "net")
	inodes, err := readLinuxMatchingListenInodes(netDir, targetAddr, port)
	if err != nil {
		return "", err
	}
	owned, err := linuxPIDOwnedSocketInodes(procRoot, pid)
	if err != nil {
		return "", preflightErr("engine_fit_listener_ambiguous_or_changed")
	}
	if len(inodes) == 0 {
		return "", preflightErr("endpoint_pid_mismatch")
	}
	matched := make([]string, 0, len(inodes))
	for ino := range inodes {
		if _, ok := owned[ino]; !ok {
			return "", preflightErr("engine_fit_listener_ambiguous_or_changed")
		}
		matched = append(matched, ino)
	}
	sort.Strings(matched)
	if _, err := verifyLinuxListenerFromProc(procRoot, targetAddr, port, pid, map[int]struct{}{pid: {}}); err != nil {
		return "", preflightErr("engine_fit_listener_ambiguous_or_changed")
	}
	return matched[0], nil
}

func engineFitBindServicePlatform(engine, modelPath string, pid int, rawURL string) (map[string]any, error) {
	if (engine != "vllm" && engine != "llama-cpp") || pid < 1 {
		return nil, preflightErr("engine_fit_invalid_service")
	}
	origin, address, port, err := EngineFitServiceOrigin(rawURL)
	if err != nil {
		return nil, err
	}
	procDir := filepath.Join("/proc", strconv.Itoa(pid))
	dirInfo, err := os.Stat(procDir)
	if err != nil {
		return nil, preflightErr("engine_fit_service_identity_unavailable")
	}
	st, ok := dirInfo.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Getuid() {
		return nil, preflightErr("engine_fit_service_user_mismatch")
	}
	ticks, err := StartTicks(pid)
	if err != nil {
		return nil, preflightErr("engine_fit_service_identity_unavailable")
	}
	rawArgv, args, err := efLinuxRawArguments(procDir)
	if err != nil {
		return nil, err
	}
	exePath, err := evidence.ResolvePathStrict(filepath.Join(procDir, "exe"))
	if err != nil {
		return nil, preflightErr("engine_fit_service_identity_unavailable")
	}
	cwdPath, err := evidence.ResolvePathStrict(filepath.Join(procDir, "cwd"))
	if err != nil {
		return nil, preflightErr("engine_fit_service_identity_unavailable")
	}
	startup, source, extras, err := EngineFitStartupBinding(engine, args, exePath, cwdPath)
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
	exeDigest, _, err := EngineFitStableFileDigest(filepath.Join(procDir, "exe"))
	if err != nil {
		return nil, efToPreflight(err, "engine_fit_service_identity_unavailable")
	}
	listenerInode, err := efLinuxVerifyListener("/proc", pid, address, port)
	if err != nil {
		return nil, err
	}
	afterTicks, tErr := StartTicks(pid)
	afterRaw, _, aErr := efLinuxRawArguments(procDir)
	if tErr != nil || aErr != nil || afterTicks != ticks || !bytes.Equal(afterRaw, rawArgv) {
		return nil, preflightErr("engine_fit_service_identity_changed")
	}
	return EngineFitFormatServiceBinding(EngineFitServiceBindingInput{
		PID:              pid,
		StartTicks:       ticks,
		Origin:           origin,
		Address:          address,
		Port:             port,
		ExecutableSHA256: exeDigest,
		RawArgv:          rawArgv,
		HasCWD:           false,
		Engine:           engine,
		ModelPath:        model,
		ModelDevice:      modelDev,
		ModelInode:       modelIno,
		ModelSource:      source,
		ListenerInode:    listenerInode,
		Extras:           extras,
	}), nil
}

type efLinuxProcRow struct {
	ppid   int
	start  int64
	user   int64
	system int64
	rss    int64
}

func efLinuxReadProcRow(procRoot string, pid int) (efLinuxProcRow, error) {
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return efLinuxProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	text := string(raw)
	idx := strings.LastIndexByte(text, ')')
	if idx < 0 || idx+1 >= len(text) {
		return efLinuxProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	fields := strings.Fields(text[idx+1:])
	if len(fields) <= 21 || fields[0] == "Z" || fields[0] == "X" || fields[0] == "x" {
		return efLinuxProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	ppid, e1 := strconv.Atoi(fields[1])
	start, e2 := strconv.ParseInt(fields[19], 10, 64)
	user, e3 := strconv.ParseInt(fields[11], 10, 64)
	sys, e4 := strconv.ParseInt(fields[12], 10, 64)
	rss, e5 := strconv.ParseInt(fields[21], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil ||
		ppid < 0 || start < 0 || user < 0 || sys < 0 || rss < 0 {
		return efLinuxProcRow{}, preflightErr("engine_fit_process_counter_unavailable")
	}
	return efLinuxProcRow{ppid: ppid, start: start, user: user, system: sys, rss: rss}, nil
}

func efLinuxTaskChildren(procRoot string, pid int) ([]int, error) {
	taskDir := filepath.Join(procRoot, strconv.Itoa(pid), "task")
	entries, err := os.ReadDir(taskDir)
	if err != nil || len(entries) == 0 {
		return nil, preflightErr("engine_fit_process_tree_unavailable")
	}
	seen := map[int]bool{}
	for _, ent := range entries {
		if !efAllASCIIDigits(ent.Name()) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(taskDir, ent.Name(), "children"))
		if err != nil {
			return nil, preflightErr("engine_fit_process_tree_unavailable")
		}
		for _, tok := range strings.Fields(string(raw)) {
			child, pErr := strconv.Atoi(tok)
			if pErr != nil || child < 1 {
				return nil, preflightErr("engine_fit_process_tree_unavailable")
			}
			seen[child] = true
		}
	}
	out := make([]int, 0, len(seen))
	for c := range seen {
		out = append(out, c)
	}
	slices.Sort(out)
	return out, nil
}

func engineFitResourceSnapshotPlatform(binding map[string]any) map[string]any {
	readMem := func() (int64, error) {
		return readProcMemAvailableFrom("/proc")
	}
	readTree := func() (int64, float64, int, map[string]any, error) {
		rootPID, okP := strictInt(binding["pid"])
		rootTicks, okT := strictInt(binding["start_ticks"])
		if !okP || rootPID < 1 || !okT || rootTicks < 1 {
			return 0, 0, 0, nil, preflightErr("engine_fit_service_identity_changed")
		}
		rows := map[int]efLinuxProcRow{}
		children := map[int][]int{}
		pending := [][2]int{{int(rootPID), -1}}
		for len(pending) > 0 {
			cur := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			pid, parent := cur[0], cur[1]
			if _, exists := rows[pid]; exists || len(rows) > 10000 {
				return 0, 0, 0, nil, preflightErr("engine_fit_process_tree_changed")
			}
			row, err := efLinuxReadProcRow("/proc", pid)
			if err != nil {
				return 0, 0, 0, nil, err
			}
			if (parent < 0 && row.start != rootTicks) || (parent >= 0 && row.ppid != parent) {
				return 0, 0, 0, nil, preflightErr("engine_fit_service_identity_changed")
			}
			kids, err := efLinuxTaskChildren("/proc", pid)
			if err != nil {
				return 0, 0, 0, nil, err
			}
			rows[pid] = row
			children[pid] = kids
			for _, child := range kids {
				pending = append(pending, [2]int{child, pid})
			}
		}
		var rssPages, cpuTicks int64
		for pid, row := range rows {
			after, err := efLinuxReadProcRow("/proc", pid)
			if err != nil {
				return 0, 0, 0, nil, err
			}
			afterKids, err := efLinuxTaskChildren("/proc", pid)
			if err != nil || after.start != row.start || after.ppid != row.ppid || !slices.Equal(afterKids, children[pid]) {
				return 0, 0, 0, nil, preflightErr("engine_fit_process_tree_changed")
			}
			rssPages += row.rss
			cpuTicks += row.user + row.system
		}
		clkTck, okHz := readNativeClockTicksPerSecond()
		pageSize, okPS := readNativePageSize()
		if !okHz || !okPS || clkTck <= 0 || pageSize <= 0 {
			return 0, 0, 0, nil, preflightErr("engine_fit_counter_scale_unavailable")
		}
		extra := map[string]any{
			"clock_ticks_per_second": clkTck,
			"page_size_bytes":        pageSize,
		}
		return rssPages * pageSize, float64(cpuTicks) / float64(clkTck), len(rows), extra, nil
	}
	return EngineFitBuildResourceSnapshot(efLinuxScope, readMem, readTree)
}

func engineFitCollectTemperaturesPlatform(_ context.Context) []map[string]any {
	sensors := NewLinuxSensors("/sys", 256)
	raw := sensors.Collect("engine_fit", nil)
	out := make([]map[string]any, 0, len(raw))
	for _, s := range raw {
		if asString(s["metric_name"]) == "temperature" {
			out = append(out, s)
		}
	}
	return out
}
