//go:build !windows

package integration

import (
	"os"
	"os/exec"
	"syscall"
	"testing"

	"biu/internal/fsutil"
	"biu/internal/process"
)

func TestInterruptedStopDoesNotSignalReusedGroup(t *testing.T) {
	f := newFixture(t, buildCLI(t), "pass")
	cmd := exec.Command("/bin/sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	const id = "task-123"
	record := f.dir(id)
	if err := os.MkdirAll(string(record), 0700); err != nil {
		t.Fatal(err)
	}
	s := taskStatus{Status: "running", RolePID: cmd.Process.Pid}
	if err := fsutil.WriteJSON(record.path("state.json"), s); err != nil {
		t.Fatal(err)
	}
	f.reject("", "cannot safely identify", "stop", id)
	if other, err := process.Inspect(cmd.Process.Pid); err != nil || !other.Live {
		t.Fatalf("other process after stop: %+v, %v", other, err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	f.reject("", "confirm their exit", "stop", id)
	if err := fsutil.ReadJSON(record.path("state.json"), &s); err != nil || s.Status == "stopped" {
		t.Fatalf("interrupted state should remain unresolved: %+v, %v", s, err)
	}
}
