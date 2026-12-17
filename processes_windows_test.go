package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWindowsLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "worker.lock")
	first, err := lock(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if first != nil {
			first.Close()
		}
	})
	if next, err := lock(path, lockNonblocking); !errors.Is(err, errLockBusy) {
		if next != nil {
			next.Close()
		}
		t.Fatalf("nonblocking lock while held: %v", err)
	}
	acquired := make(chan error, 1)
	go func() {
		second, err := lock(path, 0)
		if err == nil {
			err = second.Close()
		}
		acquired <- err
	}()
	select {
	case err := <-acquired:
		t.Fatalf("blocking lock returned while held: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	first = nil
	select {
	case err := <-acquired:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("closing the lock did not unblock the waiter")
	}
	linked := filepath.Join(dir, "linked.lock")
	if err := os.Link(path, linked); err != nil {
		t.Fatal(err)
	}
	if f, err := lock(linked, lockNonblocking); err == nil {
		f.Close()
		t.Fatal("locked a hard link")
	}
	t.Run("dangling symlink", func(t *testing.T) {
		missing := filepath.Join(dir, "missing")
		link := filepath.Join(dir, "symlink.lock")
		if err := os.Symlink(missing, link); err != nil {
			t.Skipf("Windows environment does not allow creating the symlink: %v", err)
		}
		if f, err := lock(link, lockNonblocking); err == nil {
			f.Close()
			t.Fatal("locked a dangling symlink")
		}
		if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("dangling symlink target was opened: %v", err)
		}
	})
}

func TestWindowsCommandAndScope(t *testing.T) {
	root, err := canonicalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "Project")
	standalone := filepath.Join(project, "Native tools")
	shims := filepath.Join(root, "Shims")
	if err := os.MkdirAll(standalone, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(shims, 0700); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(standalone, "BiuTestWorker.exe")
	shim := filepath.Join(shims, "BiuTestWorker.cmd")
	for _, path := range []string{program, shim} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", strings.Join([]string{shims, standalone}, string(os.PathListSeparator)))
	t.Setenv("PATHEXT", ".CMD;.EXE")
	for _, name := range []string{"BiuTestWorker", "Native tools/BiuTestWorker.exe"} {
		argv, err := resolveCommand([]string{name}, project)
		if err != nil || !samePath(argv[0], program) {
			t.Fatalf("resolve %s: %v (%v)", name, argv, err)
		}
	}
	if _, err := resolveCommand([]string{shim}, project); err == nil {
		t.Fatal("accepted a shell shim as a native Worker")
	}
	if _, err := repositoryScope(filepath.Join(root, "data"), project, modeReadonly, []string{project, filepath.Join(root, "PROJECT")}); err == nil || !strings.Contains(err.Error(), "duplicate repository") {
		t.Fatalf("repository scope with a differently cased duplicate: %v", err)
	}
}

func TestWindowsStartupFailure(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "biu.exe")
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go.exe"), "build", "-o", binary, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build biu: %v\n%s", err, out)
	}
	home := filepath.Join(root, "data")
	project := filepath.Join(root, "workspace")
	for _, dir := range []string{home, project} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	invalid := filepath.Join(project, "not-a-program.exe")
	if err := os.WriteFile(invalid, []byte("invalid executable"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BIU_HOME", home)
	t.Setenv("BIU_CONFIG", "")
	if err := writeJSON(filepath.Join(home, "config.json"), config{DefaultWorker: "fixture", Workers: []workerConfig{{Name: "fixture", Command: []string{invalid}}}}); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := portableCommand(t, project, portableRequest("launch fails"), binary, "run", "--write")
	if err == nil || out != "" || !strings.Contains(stderr, "start worker") {
		t.Fatalf("startup acknowledgement: out=%q stderr=%q err=%v", out, stderr, err)
	}
	entries, err := os.ReadDir(filepath.Join(home, "tasks"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected one failed task: %v (%v)", entries, err)
	}
	entry := task(filepath.Join(home, "tasks", entries[0].Name()))
	current, err := entry.readState()
	if err != nil || current.Status != "failed" || current.RolePID != 0 || !strings.Contains(current.Reason, filepath.Base(invalid)) {
		t.Fatalf("task state: %+v (%v)", current, err)
	}
	assertPortableFile(t, entry.path("worker.stderr.log"), filepath.Base(invalid))
	assertPortableFile(t, entry.path("worker.exit.json"), `"exit_code": -1`)
}
