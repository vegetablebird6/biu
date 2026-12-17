package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type roleProcesses struct {
	job windows.Handle
}

func configureWorkerLaunch(cmd *exec.Cmd, log, ack *os.File) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
	cmd.Stdout, cmd.Stderr = ack, log
}

func workerStartupPipe() *os.File {
	return os.Stdout
}

func protectStartupPipe(ack *os.File) error {
	return windows.SetHandleInformation(windows.Handle(ack.Fd()), windows.HANDLE_FLAG_INHERIT, 0)
}

// The helper waits on a pipe before it can launch the CLI. If this process
// exits before assigning the Job and granting permission, the pipe closes.
func startRole(role *exec.Cmd) (*exec.Cmd, roleProcesses, error) {
	if role.Err != nil {
		return nil, roleProcesses{}, role.Err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, roleProcesses{}, fmt.Errorf("create Worker job: %w", err)
	}
	processes := roleProcesses{job: job}
	cmd, err := launchRoleHelper(role, job)
	if cmd == nil {
		processes.close()
		return nil, roleProcesses{}, err
	}
	return cmd, processes, err
}

func launchRoleHelper(role *exec.Cmd, job windows.Handle) (*exec.Cmd, error) {
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, fmt.Errorf("configure Worker job: %w", err)
	}
	gate, release, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer gate.Close()
	defer release.Close()
	reply, ack, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer reply.Close()
	defer ack.Close()
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "__role", strconv.FormatUint(uint64(gate.Fd()), 10), strconv.FormatUint(uint64(ack.Fd()), 10))
	cmd.Args = append(cmd.Args, role.Path)
	cmd.Args = append(cmd.Args, role.Args[1:]...)
	cmd.Env, cmd.Dir, cmd.WaitDelay = role.Env, role.Dir, role.WaitDelay
	cmd.Stdin, cmd.Stdout, cmd.Stderr = role.Stdin, role.Stdout, role.Stderr
	// The other pipe ends stay in this process so the helper can observe EOF.
	cmd.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{
		syscall.Handle(gate.Fd()), syscall.Handle(ack.Fd()),
	}}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	gate.Close()
	ack.Close()
	if err := assignRoleJob(job, uint32(cmd.Process.Pid)); err != nil {
		release.Close()
		_ = cmd.Wait()
		return nil, err
	}
	_, err = release.Write([]byte{1})
	release.Close()
	if err != nil {
		return cmd, err
	}
	response, err := io.ReadAll(reply)
	if err != nil {
		return cmd, err
	}
	return cmd, startupError(response, "Worker launcher exited before accepting the task")
}

func assignRoleJob(job windows.Handle, pid uint32) error {
	// The gate is still closed, and cmd owns a process handle until Wait.
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return fmt.Errorf("open Worker launcher for job assignment: %w", err)
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return fmt.Errorf("assign Worker launcher to job: %w", err)
	}
	return nil
}

func runRoleHelper(args []string) error {
	if len(args) < 3 {
		return errors.New("Worker launcher requires two inherited pipe handles and a command")
	}
	openPipe := func(raw, name string) (*os.File, error) {
		handle, err := strconv.ParseUint(raw, 10, strconv.IntSize)
		if err != nil {
			return nil, err
		}
		kind, err := windows.GetFileType(windows.Handle(handle))
		if err != nil || kind != windows.FILE_TYPE_PIPE {
			return nil, fmt.Errorf("invalid Worker launcher %s pipe", name)
		}
		if err := windows.SetHandleInformation(windows.Handle(handle), windows.HANDLE_FLAG_INHERIT, 0); err != nil {
			return nil, err
		}
		return os.NewFile(uintptr(handle), name), nil
	}
	gate, err := openPipe(args[0], "gate")
	if err != nil {
		return err
	}
	ack, err := openPipe(args[1], "acknowledgement")
	if err != nil {
		gate.Close()
		return err
	}
	defer ack.Close()
	var allowed [1]byte
	_, err = io.ReadFull(gate, allowed[:])
	gate.Close()
	if err != nil || allowed[0] != 1 {
		return errors.New("Worker launcher was not assigned a job")
	}
	cmd := exec.Command(args[2], args[3:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "biu:", err)
		fmt.Fprint(ack, err)
		os.Exit(1)
	}
	fmt.Fprint(ack, "ok")
	ack.Close()
	err = cmd.Wait()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		os.Exit(exit.ExitCode())
	}
	return err
}

func (p roleProcesses) active() (uint32, error) {
	// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION from winnt.h.
	var accounting struct {
		TotalUserTime, TotalKernelTime, ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime int64
		TotalPageFaultCount, TotalProcesses, ActiveProcesses, TotalTerminatedProcesses     uint32
	}
	err := windows.QueryInformationJobObject(p.job, windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&accounting)), uint32(unsafe.Sizeof(accounting)), nil)
	return accounting.ActiveProcesses, err
}

func (p roleProcesses) check() error {
	_, err := p.active()
	return err
}

func (p roleProcesses) close() {
	_ = windows.CloseHandle(p.job)
}

func (p roleProcesses) terminate() error {
	deadline := time.Now().Add(2 * time.Second)
	for terminated := false; ; {
		active, err := p.active()
		if err != nil {
			return fmt.Errorf("cannot confirm role descendants exited: %w", err)
		}
		if active == 0 {
			return nil
		}
		if !terminated {
			if err := windows.TerminateJobObject(p.job, 1); err != nil {
				return fmt.Errorf("terminate Worker job: %w", err)
			}
			terminated = true
		}
		if time.Now().After(deadline) {
			return errors.New("role descendants are still running")
		}
		time.Sleep(25 * time.Millisecond)
	}
}
