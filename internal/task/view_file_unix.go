//go:build !windows

package task

import (
	"errors"
	"os"
	"syscall"
)

func openViewFile(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	var info syscall.Stat_t
	if err = syscall.Fstat(fd, &info); err == nil && (info.Mode&syscall.S_IFMT != syscall.S_IFREG || info.Nlink != 1) {
		err = errors.New("refusing a non-regular or linked task file")
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
