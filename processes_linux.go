package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func childPIDs(parent int) ([]int, error) {
	tasks := filepath.Join("/proc", strconv.Itoa(parent), "task")
	threads, err := os.ReadDir(tasks)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list threads of process %d: %w", parent, err)
	}
	var children []int
	for _, thread := range threads {
		// POSIX children may be created by any thread in the process.
		dir := filepath.Join(tasks, thread.Name())
		list, err := os.ReadFile(filepath.Join(dir, "children"))
		if errors.Is(err, os.ErrNotExist) {
			if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
				continue
			}
			// Kernels built without CONFIG_PROC_CHILDREN do not export this file.
			return processChildrenFromStat(parent)
		}
		if err != nil {
			return nil, fmt.Errorf("list children of process %d: %w", parent, err)
		}
		for _, child := range strings.Fields(string(list)) {
			pid, err := strconv.Atoi(child)
			if err != nil || pid <= 0 {
				return nil, fmt.Errorf("invalid child PID %q for process %d", child, parent)
			}
			children = append(children, pid)
		}
	}
	return children, nil
}

func processChildrenFromStat(parent int) ([]int, error) {
	pids, err := procPIDs()
	if err != nil {
		return nil, err
	}
	var children []int
	for _, pid := range pids {
		info, err := readProcess(pid)
		if errors.Is(err, os.ErrPermission) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.parent == parent {
			children = append(children, pid)
		}
	}
	return children, nil
}

func sessionPIDs(session int) ([]int, error) {
	pids, err := procPIDs()
	if err != nil {
		return nil, err
	}
	var members []int
	for _, pid := range pids {
		if pid == session {
			continue
		}
		// Only processes in this session need their identities read from procfs.
		id, err := unix.Getsid(pid)
		if errors.Is(err, unix.ESRCH) || errors.Is(err, os.ErrPermission) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read session of process %d: %w", pid, err)
		}
		if id == session {
			members = append(members, pid)
		}
	}
	return members, nil
}

func procPIDs() ([]int, error) {
	dir, err := os.Open("/proc")
	if err != nil {
		return nil, fmt.Errorf("open procfs: %w", err)
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, fmt.Errorf("list procfs processes: %w", err)
	}
	pids := make([]int, 0, len(names))
	for _, name := range names {
		if pid, err := strconv.Atoi(name); err == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

func readProcess(pid int) (processInfo, error) {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH) {
		return processInfo{}, nil
	}
	if err != nil {
		return processInfo{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	return parseProcStat(pid, string(stat))
}

func parseProcStat(pid int, stat string) (processInfo, error) {
	// The process name is parenthesized and can contain whitespace and closing parentheses.
	end := strings.LastIndexByte(stat, ')')
	if end >= 0 {
		fields := strings.Fields(stat[end+1:])
		if len(fields) >= 20 && len(fields[0]) == 1 {
			parent, parentErr := strconv.Atoi(fields[1])
			group, groupErr := strconv.Atoi(fields[2])
			session, sessionErr := strconv.Atoi(fields[3])
			start, startErr := strconv.ParseUint(fields[19], 10, 64)
			if err := errors.Join(parentErr, groupErr, sessionErr, startErr); err == nil {
				return processInfo{pid: pid, parent: parent, group: group, session: session,
					identity: strconv.FormatUint(start, 10), live: fields[0] != "Z" && fields[0] != "X" && fields[0] != "x"}, nil
			}
		}
	}
	return processInfo{}, fmt.Errorf("invalid procfs stat for process %d", pid)
}
