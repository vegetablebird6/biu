package task

import (
	"errors"
	"os"
	"path/filepath"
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
