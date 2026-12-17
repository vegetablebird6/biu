//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

const lockNonblocking = syscall.LOCK_NB
const errLockBusy = syscall.EWOULDBLOCK

type fileLock = os.File

func lock(path string, flags int) (*fileLock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|flags)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
