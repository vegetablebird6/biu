package fsutil

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func Canonical(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil && runtime.GOOS == "darwin" {
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() {
			return resolved, err
		}
		// APFS can resolve differently cased spellings to the same directory.
		cmd := exec.Command("/bin/pwd", "-P")
		// Keep inherited loader settings from affecting this path check.
		cmd.Env = []string{}
		cmd.Dir = resolved
		out, err := cmd.Output()
		return strings.TrimSuffix(string(out), "\n"), err
	}
	if !errors.Is(err, os.ErrNotExist) || path == filepath.Dir(path) {
		return resolved, err
	}
	parent, err := Canonical(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}

// Windows path spellings that differ only in case are treated as conflicting.
// Authorization checks compare canonical paths directly.
func Same(first, second string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(first, second)
	}
	return first == second
}

func WorktreeRoot(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("task project directory is missing")
	}
	dir, err := Canonical(dir)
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

func Within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
