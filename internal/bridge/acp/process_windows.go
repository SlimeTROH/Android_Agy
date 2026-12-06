package acp

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var kernel32 = syscall.NewLazyDLL("kernel32.dll")
var createJobObject = kernel32.NewProc("CreateJobObjectW")
var setInformationJobObject = kernel32.NewProc("SetInformationJobObject")
var assignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
var createToolhelp32Snapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
var thread32First = kernel32.NewProc("Thread32First")
var thread32Next = kernel32.NewProc("Thread32Next")
var openThread = kernel32.NewProc("OpenThread")
var resumeThread = kernel32.NewProc("ResumeThread")

const (
	createSuspended = 0x00000004
	createNoWindow  = 0x08000000
)

type jobBasicLimits struct {
	perProcessUserTimeLimit int64
	perJobUserTimeLimit     int64
	limitFlags              uint32
	minWorkingSetSize       uintptr
	maxWorkingSetSize       uintptr
	activeProcessLimit      uint32
	affinity                uintptr
	priorityClass           uint32
	schedulingClass         uint32
}

type jobExtendedLimits struct {
	basicLimits      jobBasicLimits
	ioCounters       [6]uint64
	processMemory    uintptr
	jobMemory        uintptr
	peakProcessUsage uintptr
	peakJobUsage     uintptr
}

func platformCommand(path string, args ...string) (*exec.Cmd, error) {
	attributes := &syscall.SysProcAttr{HideWindow: true, CreationFlags: createSuspended | createNoWindow}
	shimDir := filepath.Dir(path)
	if strings.EqualFold(filepath.Base(path), "agy.cmd") && strings.EqualFold(filepath.Base(shimDir), "shim") {
		native := filepath.Join(shimDir, "..", "bin", "agy.exe")
		if info, err := os.Stat(native); err == nil && info.Mode().IsRegular() {
			path = native
		}
	}
	extension := strings.ToLower(filepath.Ext(path))
	if extension == ".cmd" || extension == ".bat" {
		if strings.ContainsAny(path, "\"%\r\n") {
			return nil, fmt.Errorf("%w: unsupported characters in agy script path", ErrUnavailable)
		}
		comspec := os.Getenv("ComSpec")
		if comspec == "" {
			comspec = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
		}
		cmd := exec.Command(comspec)
		// Arguments are fixed ACP subcommands, never user text or workspace paths.
		attributes.CmdLine = syscall.EscapeArg(comspec) + ` /d /v:off /s /c ""` + path + `" ` + strings.Join(args, " ") + `"`
		cmd.SysProcAttr = attributes
		return cmd, nil
	}
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = attributes
	return cmd, nil
}

func childTree(cmd *exec.Cmd) (func(), error) {
	const (
		jobObjectExtendedLimitInformation = 9
		jobObjectLimitKillOnJobClose      = 0x00002000
		processSetQuota                   = 0x0100
		processTerminate                  = 0x0001
	)
	job, _, createErr := createJobObject.Call(0, 0)
	if job == 0 {
		return nil, fmt.Errorf("create agy job object: %w", createErr)
	}
	closeJob := func() { syscall.CloseHandle(syscall.Handle(job)) }
	limits := jobExtendedLimits{basicLimits: jobBasicLimits{limitFlags: jobObjectLimitKillOnJobClose}}
	ok, _, setErr := setInformationJobObject.Call(job, jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits))
	if ok == 0 {
		closeJob()
		return nil, fmt.Errorf("configure agy job object: %w", setErr)
	}
	process, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		closeJob()
		return nil, fmt.Errorf("open agy process for job: %w", err)
	}
	defer syscall.CloseHandle(process)
	ok, _, assignErr := assignProcessToJobObject.Call(job, uintptr(process))
	if ok == 0 {
		closeJob()
		return nil, fmt.Errorf("assign agy process to job: %w", assignErr)
	}
	// The shell cannot start a descendant until the job owns its process tree.
	if err := resumeMainThread(uint32(cmd.Process.Pid)); err != nil {
		closeJob()
		return nil, err
	}
	return closeJob, nil
}

func resumeMainThread(pid uint32) error {
	const (
		snapThread          = 0x00000004
		threadSuspendResume = 0x00000002
	)
	var entry struct {
		size          uint32
		usage         uint32
		id            uint32
		processID     uint32
		basePriority  int32
		deltaPriority int32
		flags         uint32
	}
	entry.size = uint32(unsafe.Sizeof(entry))
	snapshot, _, snapshotErr := createToolhelp32Snapshot.Call(snapThread, 0)
	if snapshot == ^uintptr(0) {
		return fmt.Errorf("snapshot agy process threads: %w", snapshotErr)
	}
	defer syscall.CloseHandle(syscall.Handle(snapshot))
	ok, _, _ := thread32First.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	for ; ok != 0; ok, _, _ = thread32Next.Call(snapshot, uintptr(unsafe.Pointer(&entry))) {
		if entry.processID != pid {
			continue
		}
		thread, _, threadErr := openThread.Call(threadSuspendResume, 0, uintptr(entry.id))
		if thread == 0 {
			return fmt.Errorf("open agy main thread: %w", threadErr)
		}
		defer syscall.CloseHandle(syscall.Handle(thread))
		previous, _, resumeErr := resumeThread.Call(thread)
		if uint32(previous) == ^uint32(0) {
			return fmt.Errorf("resume agy main thread: %w", resumeErr)
		}
		return nil
	}
	return fmt.Errorf("could not find main thread of suspended agy process %d", pid)
}
