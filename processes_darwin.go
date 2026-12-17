package main

/*
#include <errno.h>
#include <libproc.h>
#include <sys/proc.h>
#include <unistd.h>

static int list_processes(uint32_t filter, uint32_t value, void *buffer, int size) {
	errno = 0;
	return proc_listpids(filter, value, buffer, size);
}
*/
import "C"

import (
	"errors"
	"fmt"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func listPIDs(filter C.uint32_t, value int) ([]C.pid_t, error) {
	for size := 128; ; size *= 2 {
		pids := make([]C.pid_t, size)
		bytes := C.int(len(pids)) * C.int(unsafe.Sizeof(pids[0]))
		n, err := C.list_processes(filter, C.uint32_t(value), unsafe.Pointer(&pids[0]), bytes)
		if n <= 0 && err != nil {
			return nil, err
		}
		if n < bytes {
			return pids[:n/C.int(unsafe.Sizeof(pids[0]))], nil
		}
	}
}

func childPIDs(parent int) ([]int, error) {
	pids, err := listPIDs(C.PROC_PPID_ONLY, parent)
	if err != nil {
		return nil, fmt.Errorf("list children of process %d: %w", parent, err)
	}
	children := make([]int, 0, len(pids))
	for _, pid := range pids {
		if pid > 0 {
			children = append(children, int(pid))
		}
	}
	return children, nil
}

func sessionPIDs(session int) ([]int, error) {
	pids, err := listPIDs(C.PROC_UID_ONLY, int(C.geteuid()))
	if err != nil {
		return nil, fmt.Errorf("list owned processes: %w", err)
	}
	var members []int
	// Unrelated processes only need a session check, which is safe to skip if the PID has exited.
	for _, pid := range pids {
		if pid > 0 && int(pid) != session && int(C.getsid(pid)) == session {
			members = append(members, int(pid))
		}
	}
	return members, nil
}

func readProcess(pid int) (processInfo, error) {
	var info C.struct_proc_bsdinfo
	size := C.int(unsafe.Sizeof(info))
	n, err := C.proc_pidinfo(C.pid_t(pid), C.PROC_PIDTBSDINFO, 0, unsafe.Pointer(&info), size)
	if n != size {
		if errors.Is(err, syscall.ESRCH) {
			return processInfo{}, nil
		}
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			// proc_pidinfo can deny access to a process during exec. KERN_PROC_PID
			// independently exposes the fields required to identify the process.
			return processFromSysctl(pid)
		}
		if err == nil {
			err = syscall.EIO
		}
		return processInfo{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	return darwinProcess(pid, int(info.pbi_ppid), int(info.pbi_pgid), uint64(info.pbi_start_tvsec),
		uint64(info.pbi_start_tvusec), info.pbi_status != C.SZOMB)
}

func processFromSysctl(pid int) (processInfo, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.pid", pid)
	if errors.Is(err, syscall.ESRCH) {
		return processInfo{}, nil
	}
	if err != nil {
		return processInfo{}, fmt.Errorf("read process %d via sysctl: %w", pid, err)
	}
	if len(procs) == 0 {
		// An empty result may also occur while exec replaces a process record.
		if _, err := unix.Getsid(pid); errors.Is(err, syscall.ESRCH) {
			return processInfo{}, nil
		}
		return processInfo{}, fmt.Errorf("sysctl could not identify process %d", pid)
	}
	p := procs[0]
	if len(procs) != 1 || int(p.Proc.P_pid) != pid || p.Proc.P_starttime.Sec <= 0 {
		return processInfo{}, fmt.Errorf("invalid sysctl identity for process %d", pid)
	}
	return darwinProcess(pid, int(p.Eproc.Ppid), int(p.Eproc.Pgid), uint64(p.Proc.P_starttime.Sec),
		uint64(p.Proc.P_starttime.Usec), p.Proc.P_stat != C.SZOMB)
}

func darwinProcess(pid, parent, group int, start, micros uint64, live bool) (processInfo, error) {
	session, err := C.getsid(C.pid_t(pid))
	if session < 0 {
		if errors.Is(err, syscall.ESRCH) {
			return processInfo{}, nil
		}
		return processInfo{}, fmt.Errorf("read session of process %d: %w", pid, err)
	}
	return processInfo{pid: pid, parent: parent, group: group, session: int(session),
		identity: strconv.FormatUint(start, 10) + "." + strconv.FormatUint(micros, 10), live: live}, nil
}
