//go:build windows

package platforms

import (
	"errors"
	"io"
	"math"
	"os"
	"sort"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type memWinSnapEntry struct {
	ppid int
	name string
}

func memPlatformSupported() bool { return true }

func memPlatformIsWindows() bool { return true }

func memFallbackHost(childPID int, rowCount int) map[string]any {
	return map[string]any{
		"total_pids":       rowCount,
		"caller_owner":     nil,
		"caller_session":   nil,
		"collector_pid":    childPID,
		"system_root":      nil,
		"memory_total":     memReading(nil, memWindowsMemTotalSource, "deadline"),
		"memory_available": memReading(nil, memWindowsMemAvailSource, "deadline"),
	}
}

func memRunPlatformWorker(w io.Writer, maxProcesses int) int {
	pids, snapMap, err := memWinListPIDs()
	if err != nil {
		_ = memEmitLine(w, "error", nil)
		return 1
	}
	if err := memEmitLine(w, "host", memWinBuildHost(pids)); err != nil {
		return 1
	}
	limit := len(pids)
	var trunc any
	if limit > maxProcesses {
		limit = maxProcesses
		trunc = "process_limit"
	}
	for _, pid := range pids[:limit] {
		if err := memEmitLine(w, "process", memWinObservePID(pid, snapMap[pid])); err != nil {
			return 1
		}
	}
	if err := memEmitLine(w, "done", trunc); err != nil {
		return 1
	}
	return 0
}

func memWinListPIDs() ([]int, map[int]memWinSnapEntry, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, nil, err
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil, nil, err
	}
	entries := make(map[int]memWinSnapEntry)
	for {
		pid := int(entry.ProcessID)
		if _, exists := entries[pid]; !exists {
			entries[pid] = memWinSnapEntry{
				ppid: int(entry.ParentProcessID),
				name: windows.UTF16ToString(entry.ExeFile[:]),
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	pids := make([]int, 0, len(entries))
	for pid := range entries {
		pids = append(pids, pid)
	}
	sort.Ints(pids)
	return pids, entries, nil
}

func memWinBuildHost(pids []int) map[string]any {
	total := memReading(nil, memWindowsMemTotalSource, "host_memory_unavailable")
	avail := memReading(nil, memWindowsMemAvailSource, "host_memory_unavailable")
	var st memWinMemoryStatusEx
	st.Length = uint32(unsafe.Sizeof(st))
	r1, _, _ := memWinGlobalMemStatusEx.Call(uintptr(unsafe.Pointer(&st)))
	if r1 != 0 && st.TotalPhys <= math.MaxInt64 && st.AvailPhys <= math.MaxInt64 {
		total = memReading(int64(st.TotalPhys), memWindowsMemTotalSource, nil)
		avail = memReading(int64(st.AvailPhys), memWindowsMemAvailSource, nil)
	}
	var callerOwner any
	var callerSession any
	if owner, sess, err := memWinOwnerSession(os.Getppid()); err == nil {
		callerOwner = owner
		callerSession = sess
	}
	var sysRoot any
	if raw := os.Getenv("SystemRoot"); raw != "" {
		sysRoot = raw
	}
	return map[string]any{
		"total_pids":       len(pids),
		"memory_total":     total,
		"memory_available": avail,
		"caller_owner":     callerOwner,
		"caller_session":   callerSession,
		"collector_pid":    os.Getpid(),
		"system_root":      sysRoot,
	}
}

func memWinErrorReason(pid int, err error) string {
	if pid == 0 || pid == 4 {
		return "system_identity_unavailable"
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case windows.ERROR_ACCESS_DENIED:
			return "access_denied"
		case windows.ERROR_INVALID_PARAMETER:
			return "process_exited"
		}
	}
	return "identity_or_query_unavailable"
}

func memWinObservePID(pid int, snap memWinSnapEntry) map[string]any {
	row := map[string]any{
		"pid": pid, "start_identity": nil, "parent_pid": 0,
		"parent_start_identity": nil, "parent_identity_missing_reason": nil,
		"name": "unavailable", "owner": nil, "session": nil,
		"ownership_missing_reason": "ownership_or_session_unavailable",
		"executable": nil, "image": nil,
		"rss":            memReading(nil, memWindowsRSSSource, "unavailable"),
		"private_commit": memReading(nil, memWindowsPrivateSource, "unavailable"),
		"missing_reason": nil,
	}
	finalize := func(reason string) map[string]any {
		row["missing_reason"] = reason
		row["start_identity"] = nil
		row["parent_start_identity"] = nil
		row["image"] = nil
		row["parent_identity_missing_reason"] = nil
		row["owner"] = nil
		row["session"] = nil
		row["rss"] = memReading(nil, memWindowsRSSSource, reason)
		row["private_commit"] = memReading(nil, memWindowsPrivateSource, reason)
		row["ownership_missing_reason"] = "ownership_or_session_unavailable"
		return row
	}
	startID, err := memWinProcessStart(pid)
	if err != nil {
		return finalize(memWinErrorReason(pid, err))
	}
	h, err := windows.OpenProcess(memWinProcessQueryLimitedInf, false, uint32(pid))
	if err != nil {
		return finalize(memWinErrorReason(pid, err))
	}
	defer windows.CloseHandle(h)

	row["start_identity"] = startID
	name := snap.name
	if name == "" {
		name = "unavailable"
	}
	runes := []rune(name)
	if len(runes) > 128 {
		name = string(runes[:128])
	}
	row["name"] = name
	ppid := memWinQueryPPID(h, snap.ppid)
	row["parent_pid"] = ppid
	row["parent_start_identity"], row["parent_identity_missing_reason"] = memParentIdentity(ppid, memWinProcessStart)

	if owner, sess, oErr := memWinOwnerSession(pid); oErr == nil {
		row["owner"] = owner
		row["session"] = sess
		row["ownership_missing_reason"] = nil
	}
	if exe := memWinQueryExe(h); exe != "" {
		row["executable"] = exe
		row["image"] = memWinExecutableIdentity(exe)
	}
	rss, priv, hasPriv, mErr := memWinQueryMemory(h)
	if mErr != nil {
		return finalize(memWinErrorReason(pid, mErr))
	}
	row["rss"] = memReading(rss, memWindowsRSSSource, nil)
	if hasPriv {
		row["private_commit"] = memReading(priv, memWindowsPrivateSource, nil)
	} else {
		row["private_commit"] = memReading(nil, memWindowsPrivateSource, "private_commit_unavailable")
	}

	finalPPID := memWinQueryPPID(h, ppid)
	memReconcileParent(row, finalPPID, memWinProcessStart, true)
	if origOwner, ok := row["owner"].(string); ok {
		origSess, _ := memStrictInt(row["session"])
		if curOwner, curSess, oErr := memWinOwnerSession(pid); oErr != nil {
			row["owner"] = nil
			row["session"] = nil
			row["ownership_missing_reason"] = "ownership_or_session_unavailable"
		} else if curOwner != origOwner || int64(curSess) != origSess {
			return finalize("identity_changed")
		}
	}
	afterStart, sErr := memWinProcessStart(pid)
	if sErr != nil {
		return finalize(memWinErrorReason(pid, sErr))
	}
	if afterStart != startID {
		return finalize("identity_changed")
	}
	return row
}
