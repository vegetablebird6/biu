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
	"fmt"
	"strconv"
	"syscall"
	"unsafe"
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
		if err == syscall.ESRCH {
			return processInfo{}, nil
		}
		return processInfo{}, fmt.Errorf("read process %d: %v", pid, err)
	}
	return processInfo{
		pid:      pid,
		parent:   int(info.pbi_ppid),
		group:    int(info.pbi_pgid),
		session:  int(C.getsid(C.pid_t(pid))),
		identity: strconv.FormatUint(uint64(info.pbi_start_tvsec), 10) + "." + strconv.FormatUint(uint64(info.pbi_start_tvusec), 10),
		live:     info.pbi_status != C.SZOMB,
	}, nil
}
