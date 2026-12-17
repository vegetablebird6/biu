package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

type task string

func (t task) path(parts ...string) string {
	return filepath.Join(append([]string{string(t)}, parts...)...)
}

func (t task) id() string {
	return filepath.Base(string(t))
}

func (t task) checkDirectory() error {
	if err := physicalDirectory(string(t)); err != nil {
		return fmt.Errorf("task %s: %w", t.id(), err)
	}
	return nil
}

func (t task) roundDir(round int) task {
	if round <= 1 {
		return t
	}
	return task(t.path("rounds", strconv.Itoa(round)))
}

func (t task) roundStatePath(round int) string {
	return t.path("rounds", strconv.Itoa(round), "state.json")
}

func worktreeRoot(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("task project directory is missing")
	}
	dir, err := canonicalPath(dir)
	if err != nil {
		return "", err
	}
	for root := dir; ; root = filepath.Dir(root) {
		// Linked worktrees and submodules have a .git file instead of a directory.
		info, err := os.Stat(filepath.Join(root, ".git"))
		if err == nil && (info.IsDir() || info.Mode().IsRegular()) {
			return root, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if root == filepath.Dir(root) {
			return dir, nil
		}
	}
}

func projectActivePath(home, root string) string {
	return filepath.Join(home, "projects", fmt.Sprintf("%x", sha256.Sum256([]byte(root))), "active")
}

func activeTaskID(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

func readJSON(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(data, '\n'))
}

func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".write-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (t task) workerAlive() (bool, error) {
	f, err := lock(t.path("worker.lock"), lockNonblocking)
	if errors.Is(err, errLockBusy) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, f.Close()
}

func (t task) readState() (state, error) {
	var s state
	if runtime.GOOS == "windows" {
		// MoveFileEx cannot replace the state file while an internal reader has it open.
		f, err := lock(t.path("state.lock"), 0)
		if err != nil {
			return s, err
		}
		defer f.Close()
	}
	err := readJSON(t.path("state.json"), &s)
	return s, err
}

func (t task) withClientState(fn func(*state) (bool, error)) error {
	// Do not observe a dispatch between publishing its state and launching the Worker.
	// Keep directory checks and lock access serialized with deletion.
	f, err := lock(t.path("..", "..", "start.lock"), 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := t.checkDirectory(); err != nil {
		return err
	}
	return t.withState(fn)
}

func (t task) withState(fn func(*state) (bool, error)) error {
	f, err := lock(t.path("state.lock"), 0)
	if err != nil {
		return err
	}
	defer f.Close()
	var s state
	path := t.path("state.json")
	if err := readJSON(path, &s); err != nil {
		return err
	}
	changed, err := fn(&s)
	if err != nil || !changed {
		return err
	}
	return writeJSON(path, s)
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// Starts are serialized through worker acknowledgement. Completed jobs need
// no active marker. A role whose exit could not be confirmed still reserves its scope.
func checkActiveScopes(home string, requested state) error {
	entries, err := os.ReadDir(filepath.Join(home, "tasks"))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "task-") {
			continue
		}
		t := task(filepath.Join(home, "tasks", entry.Name()))
		s, err := t.readState()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if s.RolePID == 0 {
			if s.ended() {
				continue
			}
			alive, err := t.workerAlive()
			if err != nil {
				return err
			}
			if !alive {
				continue
			}
		}
		if s.Mode == "" {
			// Honor a role launched by an older installation while it is still running.
			if err := readLegacyScope(t, &s); err != nil {
				return err
			}
		}
		if s.Mode == modeReadonly && requested.Mode == modeReadonly {
			continue
		}
		for _, active := range s.Repositories {
			for _, repo := range requested.Repositories {
				conflict, err := scopesOverlap(active, repo)
				if err != nil {
					return err
				}
				if conflict {
					return fmt.Errorf("active task %s overlaps %s (logs %s)", s.TaskID, repo, s.LogDir)
				}
			}
		}
	}
	return nil
}

func readLegacyScope(t task, s *state) error {
	s.Mode = modeWrite
	s.Repositories = []string{s.WorkDir}
	if s.WorkDir != "" {
		return nil
	}
	var old struct {
		Repositories []string `json:"repositories"`
	}
	if err := readJSON(t.path("requirements", "1.json"), &old); err != nil {
		return err
	}
	s.Mode = modeReadonly
	s.Repositories = old.Repositories
	return nil
}

func scopesOverlap(first, second string) (bool, error) {
	firstRoot, err := worktreeRoot(first)
	if err != nil {
		return false, err
	}
	secondRoot, err := worktreeRoot(second)
	if err != nil {
		return false, err
	}
	if samePath(firstRoot, secondRoot) {
		return true, nil
	}
	if !within(first, second) && !within(second, first) {
		return false, nil
	}
	// Nested projects may be independent worktrees. Check Git before allowing
	// overlap so a non-Git ancestor still reserves a scope that includes a worktree.
	return !independentWorktrees(first, second), nil
}

func independentWorktrees(first, second string) bool {
	gitRoot := func(dir string) string {
		out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
		if err != nil {
			return ""
		}
		root, _ := canonicalPath(strings.TrimSuffix(strings.TrimSuffix(string(out), "\n"), "\r"))
		return root
	}
	root := gitRoot(first)
	if root == "" {
		return false
	}
	other := gitRoot(second)
	return other != "" && !samePath(root, other)
}
