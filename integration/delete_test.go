//go:build !windows

package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"biu/internal/fsutil"
)

func testDeleteTask(t *testing.T, binary string) {
	f := newFixture(t, binary, "hold")
	id := f.start(initialGoal, "--write")
	running := f.waitFor(id, "running")
	f.reject("", "cannot confirm task "+id+" role and descendants exited", "delete", id)
	if s := f.state(id); s.Status != "running" {
		t.Fatalf("delete changed the live task: %+v", s)
	}
	if input := f.input(running); input.TaskID != id || input.Goal != "make answer.txt correct and test it" {
		t.Fatalf("delete changed the live task handoff: %+v", input)
	}
	writeTestFile(filepath.Join(f.control, "release"), "")
	s := f.waitFor(id, "succeeded")
	work := filepath.Join(f.project, "answer.txt")
	if err := os.Symlink(work, f.dir(id).path("work-link")); err != nil {
		t.Fatal(err)
	}
	workerLock, err := os.OpenFile(f.dir(id).path("worker.lock"), os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer workerLock.Close()
	if err := syscall.Flock(int(workerLock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	f.reject("", "worker is still running or exiting", "delete", id)
	assertFile(t, filepath.Join(s.LogDir, "worker.stdout.json"), workerDelivery+"\n")
	if err := workerLock.Close(); err != nil {
		t.Fatal(err)
	}
	statePath := f.dir(id).path("state.json")
	original, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var exited map[string]any
	if err := json.Unmarshal(original, &exited); err != nil {
		t.Fatal(err)
	}
	exited["role_pid"] = 1
	if err := fsutil.WriteJSON(statePath, exited); err != nil {
		t.Fatal(err)
	}
	f.reject("", "cannot confirm task "+id+" role and descendants exited", "delete", id)
	if err := os.WriteFile(statePath, original, 0600); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(s.LogDir, "worker.stdout.json"), workerDelivery+"\n")
	if got := f.command("", "delete", id); got != "deleted" {
		t.Fatalf("delete returned %q", got)
	}
	assertAbsent(t, string(f.dir(id)))
	f.reject("", "no such file", "status", id)
	assertFile(t, work, "fixed")
	f.command(initialGoal, "--wait", "run", "--write")
}

func testDeleteInterruptedTask(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	const id = "task-201"
	dir := f.dir(id)
	if err := os.MkdirAll(string(dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := fsutil.WriteJSON(dir.path("state.json"), taskStatus{
		TaskID: id, Mode: "write", Status: "running", WorkDir: f.project, LogDir: string(dir),
	}); err != nil {
		t.Fatal(err)
	}
	writeTestFile(filepath.Join(f.project, "answer.txt"), "keep this")
	writeTestFile(dir.path("worker.stderr.log"), "interrupted task log")
	if s := f.state(id); s.Status != "failed" || !strings.Contains(s.Reason, "worker exited before finishing") {
		t.Fatalf("interrupted task without a live Worker: %+v", s)
	}
	assertFile(t, dir.path("worker.stderr.log"), "interrupted task log")
	if got := f.command("", "delete", id); got != "deleted" {
		t.Fatalf("delete returned %q for an interrupted task with no recorded process", got)
	}
	assertAbsent(t, string(dir))
	assertFile(t, filepath.Join(f.project, "answer.txt"), "keep this")
}

func testDeleteConcurrent(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	id := f.command(initialGoal, "--wait", "run", "--write")
	type result struct {
		out string
		err error
	}
	launch := func(input string, args ...string) <-chan result {
		ch := make(chan result, 1)
		go func() {
			out, err := f.run(input, args...)
			ch <- result{strings.TrimSpace(out), err}
		}()
		return ch
	}
	deletion := launch("", "delete", id)
	status := launch("", "status", id)
	dispatch := launch(initialGoal, "--wait", "run", "--write")
	if r := <-deletion; r.err != nil || r.out != "deleted" {
		t.Fatalf("delete failed: %+v", r)
	}
	if r := <-status; r.err == nil {
		var s taskStatus
		if err := json.Unmarshal([]byte(r.out), &s); err != nil || s.TaskID != id || s.Status != "succeeded" {
			t.Fatalf("status returned a partial state: %+v (%v)", r, err)
		}
	} else if !strings.Contains(r.out, "no such file") {
		t.Fatalf("unexpected status failure: %+v", r)
	}
	next := <-dispatch
	if next.err != nil || next.out == id {
		t.Fatalf("run did not dispatch a new task: %+v", next)
	}
	assertAbsent(t, string(f.dir(id)))
	f.waitFor(next.out, "succeeded")
}

func testDeletePaths(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	root := filepath.Join(f.home, "tasks")
	f.reject("", "invalid task id", "delete", "task-name/../../project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	const id = "task-101"
	target := filepath.Join(f.project, "state.json")
	if err := fsutil.WriteJSON(target, taskStatus{TaskID: id, Status: "succeeded"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.project, string(f.dir(id))); err != nil {
		t.Fatal(err)
	}
	f.reject("", "noncanonical directory", "delete", id)
	f.reject("", "noncanonical directory", "status", id)
	f.reject("", "noncanonical directory", "stop", id)
	assertAbsent(t, filepath.Join(f.project, "state.lock"))
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
	const linkedLock = "task-102"
	if err := os.Mkdir(string(f.dir(linkedLock)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := fsutil.WriteJSON(f.dir(linkedLock).path("state.json"), taskStatus{TaskID: linkedLock, Status: "succeeded"}); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(f.project, "should-not-be-created")
	if err := os.Symlink(missing, f.dir(linkedLock).path("worker.lock")); err != nil {
		t.Fatal(err)
	}
	f.reject("", "worker.lock", "delete", linkedLock)
	assertAbsent(t, missing)
	if s := f.state(linkedLock); s.Status != "succeeded" {
		t.Fatal(s)
	}
	const retry = "task-103"
	pending := filepath.Join(root, ".delete-"+retry)
	if err := os.Mkdir(pending, 0700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(filepath.Join(pending, "remaining.log"), "left after an interrupted delete")
	f.reject("", "no such file", "status", retry)
	f.command("", "delete", retry)
	assertAbsent(t, pending)
}
