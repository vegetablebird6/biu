//go:build !windows

package webapi

import (
	"os/exec"
	"runtime"
)

func openBrowser(address string) error {
	program := "xdg-open"
	if runtime.GOOS == "darwin" {
		program = "/usr/bin/open"
	}
	return exec.Command(program, address).Run()
}
