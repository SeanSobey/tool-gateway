package runner

import (
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

const (
	createSuspended   = 0x00000004
	createNoWindow    = 0x08000000
	processSetQuota   = 0x0100
	processTerminate  = 0x0001
	processSuspResume = 0x0800

	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x2000
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	ntdll                        = syscall.NewLazyDLL("ntdll.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
	procNtResumeProcess          = ntdll.NewProc("NtResumeProcess")
)

type jobBasicLimit struct {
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

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobExtendedLimit struct {
	Basic                 jobBasicLimit
	IO                    ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// tree holds a backend and its descendants in a job object. The backend is
// started suspended and assigned to the job before it runs a single
// instruction, so nothing it starts can be outside the job. The job kills
// every process in it when its handle is closed.
type tree struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	job  syscall.Handle
	done bool
}

func (t *tree) prepare(cmd *exec.Cmd) {
	t.cmd = cmd
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createSuspended | createNoWindow,
		HideWindow:    true,
	}
}

func (t *tree) attach(cmd *exec.Cmd) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return errors.New("stopped before it started")
	}
	r, _, err := procCreateJobObjectW.Call(0, 0)
	if r == 0 {
		return err
	}
	job := syscall.Handle(r)
	info := jobExtendedLimit{}
	info.Basic.LimitFlags = jobObjectLimitKillOnJobClose
	r, _, err = procSetInformationJobObject.Call(uintptr(job), jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if r == 0 {
		syscall.CloseHandle(job)
		return err
	}
	h, err := syscall.OpenProcess(processSetQuota|processTerminate|processSuspResume, false, uint32(cmd.Process.Pid))
	if err != nil {
		syscall.CloseHandle(job)
		return err
	}
	defer syscall.CloseHandle(h)
	r, _, err = procAssignProcessToJobObject.Call(uintptr(job), uintptr(h))
	if r == 0 {
		syscall.CloseHandle(job)
		return err
	}
	t.job = job
	if st, _, _ := procNtResumeProcess.Call(uintptr(h)); st != 0 {
		return errors.New("resuming the backend failed")
	}
	return nil
}

// kill stops every process in the tree. Before the job exists it stops the
// backend itself.
func (t *tree) kill() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job != 0 {
		procTerminateJobObject.Call(uintptr(t.job), 1)
		return nil
	}
	t.done = true
	if t.cmd != nil && t.cmd.Process != nil {
		return t.cmd.Process.Kill()
	}
	return nil
}

// close stops anything left in the tree and releases the job.
func (t *tree) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.done = true
	if t.job != 0 {
		procTerminateJobObject.Call(uintptr(t.job), 1)
		syscall.CloseHandle(t.job)
		t.job = 0
	}
}
