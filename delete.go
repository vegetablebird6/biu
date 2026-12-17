package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

func deleteTask(home, id string) error {
	t, err := taskPath(home, id)
	if err != nil {
		return err
	}
	gate, err := lock(filepath.Join(home, "start.lock"), 0)
	if err != nil {
		return err
	}
	defer gate.Close()
	root := filepath.Dir(string(t))
	if err := physicalDirectory(root); err != nil {
		return err
	}
	removed := filepath.Join(root, ".delete-"+id)
	if err := physicalDirectory(removed); err == nil {
		if _, err := os.Lstat(string(t)); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("cannot resume deletion: task path %s still exists or cannot be checked", t)
		}
		return purgeTask(removed, id)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := physicalDirectory(string(t)); err != nil {
		return fmt.Errorf("task %s: %w", id, err)
	}
	err = t.withState(func(s *state) (bool, error) {
		worker, err := t.lockExitedWorker(s)
		if err != nil {
			return false, err
		}
		defer worker.Close()
		if s.Mode == "" {
			var legacy struct {
				ProjectRoot string `json:"project_root"`
			}
			if err := readJSON(t.path("state.json"), &legacy); err != nil {
				return false, err
			}
			if legacy.ProjectRoot != "" {
				if err := unlinkActive(projectActivePath(home, legacy.ProjectRoot), id); err != nil {
					return false, err
				}
			}
		}
		// Leave a retryable directory if removing any of the logs fails.
		if runtime.GOOS == "windows" {
			return false, nil
		}
		return false, os.Rename(string(t), removed)
	})
	if err == nil && runtime.GOOS == "windows" {
		// With start.lock held, status/stop/start cannot reopen the directory locks.
		err = os.Rename(string(t), removed)
	}
	if err != nil {
		return fmt.Errorf("delete task %s: %w", id, err)
	}
	return purgeTask(removed, id)
}

func (t task) lockExitedWorker(s *state) (*fileLock, error) {
	if s.TaskID != filepath.Base(string(t)) {
		return nil, fmt.Errorf("task directory %s contains state for %q", t, s.TaskID)
	}
	if s.RolePID != 0 {
		return nil, fmt.Errorf("cannot confirm task %s role and descendants exited (last process group %d)", s.TaskID, s.RolePID)
	}
	// The worker takes this lock before the state lock. Never wait here.
	f, err := lock(t.path("worker.lock"), lockNonblocking)
	if errors.Is(err, errLockBusy) {
		return nil, fmt.Errorf("task %s worker is still running or exiting", s.TaskID)
	}
	if err != nil {
		return nil, err
	}
	// With start.lock held, a current task without a worker or role PID
	// cannot be dispatched anymore, even if it was interrupted before its first command.
	if !s.ended() && s.Mode == "" {
		f.Close()
		return nil, fmt.Errorf("task %s has not ended (%s)", s.TaskID, s.Status)
	}
	return f, nil
}

func unlinkActive(path, id string) error {
	if err := physicalDirectory(filepath.Dir(path)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	current, err := activeTaskID(path)
	if err != nil || current != id {
		return err
	}
	return os.Remove(path)
}

func physicalDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	actual, err := canonicalPath(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || actual != path {
		return fmt.Errorf("refusing noncanonical directory %s", path)
	}
	return nil
}

func purgeTask(path, id string) error {
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("remove logs: %w; retry with biu delete %s", err, id)
	}
	return nil
}
