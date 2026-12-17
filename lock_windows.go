package main

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

const lockNonblocking = windows.LOCKFILE_FAIL_IMMEDIATELY
const errLockBusy = windows.ERROR_LOCK_VIOLATION

type fileLock struct {
	handle windows.Handle
}

func (l *fileLock) Close() error {
	var offset windows.Overlapped
	return errors.Join(windows.UnlockFileEx(l.handle, 0, 1, 0, &offset), windows.CloseHandle(l.handle))
}

func lock(path string, flags int) (*fileLock, error) {
	fail := func(err error) (*fileLock, error) {
		return nil, &os.PathError{Op: "lock", Path: path, Err: err}
	}
	name := path
	if !strings.HasPrefix(name, `\\?\`) {
		if strings.HasPrefix(name, `\\`) {
			name = `\\?\UNC\` + name[2:]
		} else {
			name = `\\?\` + name
		}
	}
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return fail(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return fail(err)
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(h, &info)
	if err == nil && (info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || info.NumberOfLinks != 1) {
		err = errors.New("refusing a non-regular or linked lock file")
	}
	if err == nil {
		var offset windows.Overlapped
		err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|uint32(flags), 0, 1, 0, &offset)
	}
	if err != nil {
		windows.CloseHandle(h)
		return fail(err)
	}
	return &fileLock{handle: h}, nil
}
