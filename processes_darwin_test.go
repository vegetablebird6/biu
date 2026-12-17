package main

import (
	"os"
	"os/exec"
	"testing"
)

func TestProcessFromSysctlMatchesLibproc(t *testing.T) {
	want, err := readProcess(os.Getpid())
	if err != nil || !want.live || want.identity == "" {
		t.Fatalf("read own process via libproc: %+v, %v", want, err)
	}
	fallback, err := processFromSysctl(os.Getpid())
	if err != nil || fallback != want {
		t.Fatalf("sysctl process = %+v, %v; libproc process = %+v", fallback, err, want)
	}

	child := exec.Command("/usr/bin/true")
	if err := child.Run(); err != nil {
		t.Fatal(err)
	}
	if exited, err := processFromSysctl(child.Process.Pid); err != nil || exited.pid != 0 {
		t.Fatalf("read reaped process via sysctl: %+v, %v", exited, err)
	}
}
