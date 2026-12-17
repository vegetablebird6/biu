//go:build !windows

package process

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

type Info struct {
	PID      int
	parent   int
	Group    int
	Session  int
	Identity string
	Live     bool
}

type Role struct {
	known map[int]string
}

func ConfigureWorkerLaunch(cmd *exec.Cmd, log, ack *os.File) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdout, cmd.Stderr = log, log
	cmd.ExtraFiles = []*os.File{ack}
}

func WorkerStartupPipe() *os.File {
	return os.NewFile(3, "startup pipe")
}

func ProtectStartupPipe(ack *os.File) error {
	syscall.CloseOnExec(int(ack.Fd()))
	return nil
}

func RunRoleHelper(_ []string, usage string) error {
	return errors.New(usage)
}

func StartRole(cmd *exec.Cmd) (*exec.Cmd, Role, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, Role{}, err
	}
	return cmd, Role{known: make(map[int]string)}, nil
}

func (p Role) Check() error {
	_, err := p.observe()
	return err
}

func (p Role) Close() {}

func (p Role) observe() ([]Info, error) {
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
	var live []Info
	for len(related) > 0 {
		next := related[0]
		related = related[1:]
		if seen[next.pid] {
			continue
		}
		process, err := Inspect(next.pid)
		if err != nil {
			return nil, err
		}
		if process.PID == 0 {
			delete(p.known, next.pid)
			continue
		}
		if process.Session != workerPID &&
			(next.parent == 0 || process.parent != next.parent) &&
			p.known[process.PID] != process.Identity {
			delete(p.known, next.pid)
			continue
		}
		seen[process.PID] = true
		children, err := childPIDs(process.PID)
		if err != nil {
			return nil, err
		}
		for _, pid := range children {
			related = append(related, candidate{pid: pid, parent: process.PID})
		}
		if process.Live {
			live = append(live, process)
			p.known[process.PID] = process.Identity
		}
	}
	return live, nil
}

func (p Role) Terminate() error {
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
				if signaled[process.PID] == process.Identity {
					continue
				}
				current, err := Inspect(process.PID)
				if err != nil {
					return err
				}
				if !current.Live || current.Identity != process.Identity {
					continue
				}
				if err := syscall.Kill(process.PID, phase.signal); err != nil && !errors.Is(err, syscall.ESRCH) {
					return fmt.Errorf("signal role process %d: %w", process.PID, err)
				}
				signaled[process.PID] = process.Identity
			}
			if time.Now().After(deadline) {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	return errors.New("role descendants are still running")
}
