package process

import (
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
)

func TestParseProcStat(t *testing.T) {
	stat := "31 (thread ) name\nwith spaces) Z 30 29 28 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 12345 0 0"
	want := Info{PID: 31, parent: 30, Group: 29, Session: 28, Identity: "12345"}
	if got, err := parseProcStat(31, stat); err != nil || got != want {
		t.Fatalf("parseProcStat = %+v, %v; want %+v", got, err, want)
	}
	if got, err := parseProcStat(31, "31 (truncated) S 30 29 28"); err == nil || got.PID != 0 {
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
	info, err := Inspect(pid)
	if err != nil || !info.Live || info.PID != pid || info.parent != os.Getpid() || info.Group != pid || info.Session != pid || info.Identity == "" {
		t.Fatalf("readProcess(%d) = %+v, %v", pid, info, err)
	}
	children, err := childPIDs(os.Getpid())
	if err != nil || !slices.Contains(children, pid) {
		t.Fatalf("childPIDs = %v, %v; missing child %d", children, err, pid)
	}
	self, err := Inspect(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	members, err := sessionPIDs(self.Session)
	if err != nil || slices.Contains(members, pid) || (self.Session != self.PID && !slices.Contains(members, self.PID)) {
		t.Fatalf("sessionPIDs(%d) = %v, %v; unrelated child %d or missing self %d", self.Session, members, err, pid, self.PID)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err == nil {
		t.Fatal("killed child unexpectedly succeeded")
	}
	if exited, err := Inspect(pid); err != nil || exited.PID != 0 {
		t.Fatalf("read reaped process: %+v, %v", exited, err)
	}
}
