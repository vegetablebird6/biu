package main

import (
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
)

func TestParseProcStat(t *testing.T) {
	stat := "31 (thread ) name\nwith spaces) Z 30 29 28 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 12345 0 0"
	want := processInfo{pid: 31, parent: 30, group: 29, session: 28, identity: "12345"}
	if got, err := parseProcStat(31, stat); err != nil || got != want {
		t.Fatalf("parseProcStat = %+v, %v; want %+v", got, err, want)
	}
	if got, err := parseProcStat(31, "31 (truncated) S 30 29 28"); err == nil || got.pid != 0 {
		t.Fatalf("truncated proc stat accepted: %+v, %v", got, err)
	}
}

func TestLinuxProcessDiscovery(t *testing.T) {
	child := exec.Command("/bin/sleep", "60")
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	pid := child.Process.Pid
	info, err := readProcess(pid)
	if err != nil || !info.live || info.pid != pid || info.parent != os.Getpid() || info.group != pid || info.session != pid || info.identity == "" {
		t.Fatalf("readProcess(%d) = %+v, %v", pid, info, err)
	}
	children, err := childPIDs(os.Getpid())
	if err != nil || !slices.Contains(children, pid) {
		t.Fatalf("childPIDs = %v, %v; missing child %d", children, err, pid)
	}
	self, err := readProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	members, err := sessionPIDs(self.session)
	if err != nil || slices.Contains(members, pid) || (self.session != self.pid && !slices.Contains(members, self.pid)) {
		t.Fatalf("sessionPIDs(%d) = %v, %v; unrelated child %d or missing self %d", self.session, members, err, pid, self.pid)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err == nil {
		t.Fatal("killed child unexpectedly succeeded")
	}
	if exited, err := readProcess(pid); err != nil || exited.pid != 0 {
		t.Fatalf("read reaped process: %+v, %v", exited, err)
	}
}
