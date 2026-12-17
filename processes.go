//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

type processInfo struct {
	pid      int
	parent   int
	group    int
	session  int
	identity string
	live     bool
}

type roleProcesses struct {
	known map[int]string
}

func configureWorkerLaunch(cmd *exec.Cmd, log, ack *os.File) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdout, cmd.Stderr = log, log
	cmd.ExtraFiles = []*os.File{ack}
}

func workerStartupPipe() *os.File {
	return os.NewFile(3, "startup pipe")
}

func protectStartupPipe(ack *os.File) error {
	syscall.CloseOnExec(int(ack.Fd()))
	return nil
}

func runRoleHelper(_ []string) error {
	return errors.New(usage)
}

func startRole(cmd *exec.Cmd) (*exec.Cmd, roleProcesses, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, roleProcesses{}, err
	}
	return cmd, roleProcesses{known: make(map[int]string)}, nil
}

func (p roleProcesses) check() error {
	_, err := p.observe()
	return err
}

func (p roleProcesses) close() {}

func (p roleProcesses) observe() ([]processInfo, error) {
	workerPID := os.Getpid()
	children, err := childPIDs(workerPID)
	if err != nil {
		return nil, err
	}
	// Reparented processes can still leave this session and must be tracked while it is active.
	members, err := sessionPIDs(workerPID)
	if err != nil {
		return nil, err
	}
	type candidate struct{ pid, parent int }
	related := make([]candidate, 0, len(children)+len(members)+len(p.known))
	for _, pid := range children {
		related = append(related, candidate{pid: pid, parent: workerPID})
	}
	for pid := range p.known {
		related = append(related, candidate{pid: pid})
	}
	for _, pid := range members {
		related = append(related, candidate{pid: pid})
	}
	seen := make(map[int]bool, len(related))
	var live []processInfo
	for len(related) > 0 {
		next := related[0]
		related = related[1:]
		if seen[next.pid] {
			continue
		}
		process, err := readProcess(next.pid)
		if err != nil {
			return nil, err
		}
		if process.pid == 0 {
			delete(p.known, next.pid)
			continue
		}
		if process.session != workerPID &&
			(next.parent == 0 || process.parent != next.parent) &&
			p.known[process.pid] != process.identity {
			delete(p.known, next.pid)
			continue
		}
		seen[process.pid] = true
		children, err := childPIDs(process.pid)
		if err != nil {
			return nil, err
		}
		for _, pid := range children {
			related = append(related, candidate{pid: pid, parent: process.pid})
		}
		if process.live {
			live = append(live, process)
			p.known[process.pid] = process.identity
		}
	}
	return live, nil
}

func (p roleProcesses) terminate() error {
	for _, phase := range []struct {
		signal syscall.Signal
		wait   time.Duration
	}{{syscall.SIGTERM, 500 * time.Millisecond}, {syscall.SIGKILL, 2 * time.Second}} {
		deadline := time.Now().Add(phase.wait)
		signaled := make(map[int]string)
		for {
			live, err := p.observe()
			if err != nil {
				return fmt.Errorf("cannot confirm role descendants exited: %w", err)
			}
			if len(live) == 0 {
				return nil
			}
			// Send signals to descendants before the role leader can leave them orphaned.
			for i := len(live) - 1; i >= 0; i-- {
				process := live[i]
				if signaled[process.pid] == process.identity {
					continue
				}
				current, err := readProcess(process.pid)
				if err != nil {
					return err
				}
				if !current.live || current.identity != process.identity {
					continue
				}
				if err := syscall.Kill(process.pid, phase.signal); err != nil && !errors.Is(err, syscall.ESRCH) {
					return fmt.Errorf("signal role process %d: %w", process.pid, err)
				}
				signaled[process.pid] = process.identity
			}
			if time.Now().After(deadline) {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	return errors.New("role descendants are still running")
}
