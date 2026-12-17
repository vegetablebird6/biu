package task

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"biu/internal/fsutil"
)

var (
	ErrInvalidTaskDeletion = errors.New("invalid task deletion")
	ErrTaskDeleteConflict  = errors.New("task is no longer eligible for deletion")
)

type TaskDeletion struct {
	Round     int
	Status    string
	UpdatedAt time.Time
}

func (v TaskView) Delete(id string, expected TaskDeletion) error {
	if expected.Round < 0 || expected.UpdatedAt.IsZero() {
		return ErrInvalidTaskDeletion
	}
	switch expected.Status {
	case "completed", "failed", "stopped", "blocked", "running", "stopping", "succeeded":
	default:
		return ErrInvalidTaskDeletion
	}
	return deleteTaskChecked(v.home, id, &expected)
}

func deleteTask(home, id string) error {
	return deleteTaskChecked(home, id, nil)
}

func deleteTaskChecked(home, id string, expected *TaskDeletion) error {
	t, err := taskPath(home, id)
	if err != nil {
		if expected != nil {
			return ErrInvalidTaskDeletion
		}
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
		if expected != nil {
			if _, err := os.Lstat(string(t)); errors.Is(err, os.ErrNotExist) {
				return os.ErrNotExist
			}
			return ErrTaskDeleteConflict
		}
		if _, err := os.Lstat(string(t)); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("cannot resume deletion: task path %s still exists or cannot be checked", t)
		}
		return purgeTask(removed, id)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := t.checkDirectory(); err != nil {
		return err
	}
	err = t.prepareDelete(home, removed, expected)
	if err == nil && runtime.GOOS == "windows" {
		// With start.lock held, status/stop/start cannot reopen the directory locks.
		err = os.Rename(string(t), removed)
	}
	if err != nil {
		return fmt.Errorf("delete task %s: %w", id, err)
	}
	return purgeTask(removed, id)
}

func (t task) prepareDelete(home, removed string, expected *TaskDeletion) error {
	gate, err := lock(t.path("state.lock"), 0)
	if err != nil {
		return err
	}
	defer gate.Close()
	path := t.path("state.json")
	read := func(dest any) (time.Time, error) {
		if expected != nil {
			return viewReadJSON(path, dest)
		}
		return time.Time{}, fsutil.ReadJSON(path, dest)
	}
	var s state
	updated, err := read(&s)
	if err != nil {
		return err
	}
	if expected != nil {
		if s.TaskID != t.id() || s.round() != expected.Round || !updated.Equal(expected.UpdatedAt) {
			return ErrTaskDeleteConflict
		}
		status := s.Status
		if s.Status == "running" && s.Mode != "" && expected.Status == "failed" {
			// The view reports an interrupted dispatch as failed. Confirm its exit below.
			status = "failed"
		}
		if status != expected.Status {
			return ErrTaskDeleteConflict
		}
		switch status {
		case "completed", "failed", "stopped", "blocked":
		default:
			return ErrTaskDeleteConflict
		}
	}
	worker, err := t.lockExitedWorker(&s)
	if err != nil {
		var unconfirmed workerExitUnconfirmed
		if expected != nil && errors.As(err, &unconfirmed) {
			return ErrTaskDeleteConflict
		}
		return err
	}
	defer worker.Close()
	if s.Mode == "" {
		var legacy struct {
			ProjectRoot string `json:"project_root"`
		}
		if _, err := read(&legacy); err != nil {
			return err
		}
		if legacy.ProjectRoot != "" {
			if err := unlinkActive(projectActivePath(home, legacy.ProjectRoot), t.id()); err != nil {
				return err
			}
		}
	}
	// Leave a retryable directory if removing any of the logs fails.
	if runtime.GOOS == "windows" {
		return nil
	}
	return os.Rename(string(t), removed)
}

type workerExitUnconfirmed string

func (e workerExitUnconfirmed) Error() string { return string(e) }

func (t task) lockExitedWorker(s *state) (*fileLock, error) {
	if s.TaskID != filepath.Base(string(t)) {
		return nil, fmt.Errorf("task directory %s contains state for %q", t, s.TaskID)
	}
	if s.RolePID != 0 {
		return nil, workerExitUnconfirmed(fmt.Sprintf("cannot confirm task %s role and descendants exited (last process group %d)", s.TaskID, s.RolePID))
	}
	// The worker takes this lock before the state lock. Never wait here.
	f, err := lock(t.path("worker.lock"), lockNonblocking)
	if errors.Is(err, errLockBusy) {
		return nil, workerExitUnconfirmed(fmt.Sprintf("task %s worker is still running or exiting", s.TaskID))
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
	actual, err := fsutil.Canonical(path)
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
