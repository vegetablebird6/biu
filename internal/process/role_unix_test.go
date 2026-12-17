//go:build !windows

package process

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
)

func TestRoleProcessesKeepDetachedChild(t *testing.T) {
	if slices.Contains(os.Args, "detached-child-helper") {
		child := exec.Command("/bin/sleep", "20")
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Start(); err != nil {
			panic(err)
		}
		fmt.Println(child.Process.Pid)
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			panic(err)
		}
		os.Exit(0)
	}
	parent := exec.Command(os.Args[0], "-test.run=^TestRoleProcessesKeepDetachedChild$", "--", "detached-child-helper")
	stdin, err := parent.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if parent.ProcessState == nil {
			_ = stdin.Close()
			_ = parent.Wait()
		}
	}()
	var child int
	if _, err := fmt.Fscan(bufio.NewReader(stdout), &child); err != nil {
		t.Fatal(err)
	}
	p := Role{known: make(map[int]string)}
	if _, err := p.observe(); err != nil || p.known[child] == "" {
		t.Fatalf("did not observe the child while its parent was alive: %v", err)
	}
	identity := p.known[child]
	defer func() {
		if info, err := Inspect(child); err == nil && info.Live && info.Identity == identity {
			_ = syscall.Kill(child, syscall.SIGKILL)
		}
	}()
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := parent.Wait(); err != nil {
		t.Fatal(err)
	}
	if live, err := p.observe(); err != nil || !slices.ContainsFunc(live, func(info Info) bool {
		return info.PID == child && info.parent != parent.Process.Pid && info.Session == child
	}) {
		t.Fatalf("lost the detached child after its parent exited: %+v, %v", live, err)
	}
	p.known[child] = "different process start"
	if live, err := p.observe(); err != nil || slices.ContainsFunc(live, func(info Info) bool {
		return info.PID == child
	}) {
		t.Fatalf("tracked a PID with a different start identity: %+v, %v", live, err)
	}
	p.known[child] = identity
	if err := p.Terminate(); err != nil {
		t.Fatal(err)
	}
	if info, err := Inspect(child); err != nil || (info.Live && info.Identity == identity) {
		t.Fatalf("detached child after cleanup: %+v, %v", info, err)
	}
}
