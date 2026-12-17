//go:build !windows

package task

import (
	"errors"
	"os"
	"syscall"
)

const lockNonblocking = syscall.LOCK_NB
const errLockBusy = syscall.EWOULDBLOCK

type fileLock = os.File

func lock(path string, flags int) (*fileLock, error) {
	return lockFile(path, syscall.LOCK_EX|flags, os.O_CREATE|os.O_RDWR)
}

func lockExisting(path string, flags int) (*fileLock, error) {
	return lockFile(path, syscall.LOCK_SH|flags, os.O_RDONLY|syscall.O_NONBLOCK)
}

func lockFile(path string, flags, openFlags int) (*fileLock, error) {
	f, err := os.OpenFile(path, openFlags|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if openFlags&os.O_CREATE == 0 {
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			f.Close()
			return nil, errors.Join(err, errors.New("refusing a non-regular lock file"))
		}
	}
	for {
		err = syscall.Flock(int(f.Fd()), flags)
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
