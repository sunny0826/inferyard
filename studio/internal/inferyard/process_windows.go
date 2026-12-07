//go:build windows

package inferyard

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

const (
	jobObjectExtendedLimitInfoClass = 9
	jobObjectLimitKillOnJobClose    = 0x00002000
	processSetQuota                 = 0x0100
	processTerminate                = 0x0001
)

var (
	workerKernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW           = workerKernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject    = workerKernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject   = workerKernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject         = workerKernel32.NewProc("TerminateJobObject")
)

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobObjectExtendedLimitInformation struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type processHandle struct {
	mu  sync.Mutex
	job syscall.Handle
}

func prepareProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func interruptProcess(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func killProcess(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func attachProcess(cmd *exec.Cmd) *processHandle {
	if cmd == nil || cmd.Process == nil {
		return &processHandle{}
	}
	job, _, _ := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return &processHandle{}
	}
	info := jobObjectExtendedLimitInformation{
		BasicLimitInformation: jobObjectBasicLimitInformation{
			LimitFlags: jobObjectLimitKillOnJobClose,
		},
	}
	ok, _, _ := procSetInformationJobObject.Call(
		job,
		jobObjectExtendedLimitInfoClass,
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if ok == 0 {
		_ = syscall.CloseHandle(syscall.Handle(job))
		return &processHandle{}
	}
	proc, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = syscall.CloseHandle(syscall.Handle(job))
		return &processHandle{}
	}
	assigned, _, _ := procAssignProcessToJobObject.Call(job, uintptr(proc))
	_ = syscall.CloseHandle(proc)
	if assigned == 0 {
		_ = syscall.CloseHandle(syscall.Handle(job))
		return &processHandle{}
	}
	return &processHandle{job: syscall.Handle(job)}
}

func (h *processHandle) kill(cmd *exec.Cmd) {
	if h != nil {
		h.mu.Lock()
		job := h.job
		h.job = 0
		h.mu.Unlock()
		if job != 0 {
			_, _, _ = procTerminateJobObject.Call(uintptr(job), 1)
			_ = syscall.CloseHandle(job)
		}
	}
	killProcess(cmd)
}

func (h *processHandle) close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	job := h.job
	h.job = 0
	h.mu.Unlock()
	if job != 0 {
		_ = syscall.CloseHandle(job)
	}
}
