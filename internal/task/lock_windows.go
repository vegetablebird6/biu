package task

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
	return lockFile(path, windows.LOCKFILE_EXCLUSIVE_LOCK|flags, windows.OPEN_ALWAYS, windows.GENERIC_READ|windows.GENERIC_WRITE)
}

func lockExisting(path string, flags int) (*fileLock, error) {
	return lockFile(path, flags, windows.OPEN_EXISTING, windows.GENERIC_READ)
}

func lockFile(path string, flags int, disposition, access uint32) (*fileLock, error) {
	fail := func(err error) (*fileLock, error) {
		return nil, &os.PathError{Op: "lock", Path: path, Err: err}
	}
	p, err := windowsFilePath(path)
	if err != nil {
		return fail(err)
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE)
	if disposition == windows.OPEN_EXISTING {
		// Dashboard reads should not prevent renaming a finished task directory.
		share |= windows.FILE_SHARE_DELETE
	}
	h, err := windows.CreateFile(p, access, share, nil, disposition, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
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
		err = windows.LockFileEx(h, uint32(flags), 0, 1, 0, &offset)
	}
	if err != nil {
		windows.CloseHandle(h)
		return fail(err)
	}
	return &fileLock{handle: h}, nil
}

func windowsFilePath(path string) (*uint16, error) {
	if !strings.HasPrefix(path, `\\?\`) {
		if strings.HasPrefix(path, `\\`) {
			path = `\\?\UNC\` + path[2:]
		} else {
			path = `\\?\` + path
		}
	}
	return windows.UTF16PtrFromString(path)
}
