package task

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"biu/internal/fsutil"
	"biu/internal/worker"
)

func TestTaskViewRedactsDSHSessionIDs(t *testing.T) {
	logs := task(t.TempDir())
	const nativeID = "session-381b8467-e63d-443d-b0af-faf021f75915"
	const errorMessage = "cannot adopt session " + nativeID
	for name, content := range map[string]string{
		"worker.events.jsonl": `{"type":"error","sessionId":"` + nativeID + `","nested":{"sessionId":"malformed-id"},"message":"` + errorMessage + `"}` + "\n",
		"worker.stderr.log":   errorMessage,
	} {
		writeTestFile(logs.path(name), content)
		log, err := logs.tailViewLog(name, "")
		if err != nil || strings.Contains(log.Text, nativeID) || strings.Contains(log.Text, "sessionId") ||
			strings.Contains(log.Text, "malformed-id") || !strings.Contains(log.Text, "cannot adopt session") {
			t.Fatalf("redacted %s = %+v, %v", name, log, err)
		}
	}
	if reason := redactViewReason(errorMessage, ""); reason != "cannot adopt session [已隐藏]" {
		t.Fatalf("redacted reason = %q", reason)
	}
}

func TestTaskView(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BIU_HOME", home)
	view, err := OpenTaskView()
	if err != nil {
		t.Fatal(err)
	}
	if list, err := view.List(); err != nil || list.Tasks == nil || len(list.Tasks) != 0 {
		t.Fatalf("empty list = %+v, err = %v", list, err)
	}
	writeJSON := func(path string, value any) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := fsutil.WriteJSON(path, value); err != nil {
			t.Fatal(err)
		}
	}
	writeText := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	newTask := func(id, status string, updated time.Time) task {
		t.Helper()
		dir := task(filepath.Join(home, "tasks", id))
		writeJSON(dir.path("state.json"), state{TaskID: id, Round: 1, Status: status, Mode: worker.ModeWrite})
		writeJSON(dir.path("worker.input.json"), handoff{request: request{Goal: "initial " + id}})
		if err := os.Chtimes(dir.path("state.json"), updated, updated); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	now := time.Now().Truncate(time.Second)
	running := newTask("task-20", "running", now.Add(-time.Hour))
	startPath := filepath.Join(home, "start.lock")
	if detail, err := view.Detail(running.id(), 0); err != nil || detail.Status != "failed" {
		t.Fatalf("missing start lock returned status %q, err = %v", detail.Status, err)
	}
	if _, err := os.Lstat(startPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("inspection created %s: %v", startPath, err)
	}
	gate, err := lock(startPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.Close(); err != nil {
		t.Fatal(err)
	}
	alive, err := lock(running.path("worker.lock"), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer alive.Close()
	interrupted := newTask("task-21", "running", now.Add(-time.Minute))
	finished := newTask("task-22", "succeeded", now)
	writeJSON(finished.roundStatePath(1), state{TaskID: finished.id(), Round: 1, Status: "succeeded", Mode: worker.ModeWrite,
		Result: &worker.Result{Summary: "first result", Evidence: []string{"first evidence"}}})
	writeJSON(finished.roundDir(2).path("worker.input.json"), handoff{Feedback: "second feedback"})
	const secret = "not-for-the-dashboard"
	writeJSON(finished.path("state.json"), state{TaskID: finished.id(), Round: 2, Status: "failed", Mode: worker.ModeWrite,
		Reason: "second failure", SessionID: secret, LogDir: home})
	writeJSON(finished.roundDir(2).path("worker.exit.json"), map[string]string{"session_id": secret})
	writeJSON(finished.roundDir(2).path("config.json"), map[string]string{"token": secret})
	writeText(finished.path("worker.stdout.json"), "first stdout")
	writeText(finished.roundDir(2).path("worker.events.jsonl"), `{"type":"thread.started","thread_id":"native-thread","nested":{"session_id":"nested-session"}}`+"\n")
	writeText(finished.roundDir(2).path("worker.stderr.log"), strings.Repeat("x", viewLogLimit)+" tail "+secret)
	if err := os.Link(finished.roundDir(2).path("config.json"), finished.roundDir(2).path("worker.stdout.log")); err != nil {
		t.Fatal(err)
	}
	corrupt := newTask("task-23", "failed", now)
	writeText(corrupt.path("state.json"), "{")

	list, err := view.List()
	if err != nil || len(list.Tasks) != 3 || list.Skipped != 1 {
		t.Fatalf("list: %+v, err = %v", list, err)
	}
	if list.Tasks[0].TaskID != running.id() || list.Tasks[0].Status != "running" ||
		list.Tasks[1].TaskID != finished.id() || list.Tasks[2].TaskID != interrupted.id() || list.Tasks[2].Status != "failed" {
		t.Fatalf("unexpected order or status: %+v", list.Tasks)
	}
	for _, path := range []string{interrupted.path("state.lock"), interrupted.path("worker.lock")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("inspection changed %s: %v", path, err)
		}
	}
	latest, err := view.Detail(finished.id(), 0)
	if err != nil || latest.Round != 2 || latest.CurrentRound != 2 || latest.Feedback != "second feedback" || latest.Goal != "initial task-22" ||
		latest.UpdatedAt.IsZero() || latest.StartedAt == nil || latest.EndedAt == nil || latest.Reason != "second failure" {
		t.Fatalf("latest: %+v, err = %v", latest, err)
	}
	if len(latest.Logs) != 2 || latest.Logs[0].Name != "worker.events.jsonl" || strings.Contains(latest.Logs[0].Text, "native-thread") ||
		strings.Contains(latest.Logs[0].Text, "nested-session") || latest.Logs[1].Name != "worker.stderr.log" || !latest.Logs[1].Truncated ||
		strings.Contains(latest.Logs[1].Text, secret) || !strings.Contains(latest.Logs[1].Text, "tail") {
		t.Fatalf("unexpected latest log metadata or content")
	}
	first, err := view.Detail(finished.id(), 1)
	if err != nil || first.Round != 1 || first.CurrentRound != 2 || first.Feedback != "" || first.Result == nil || first.Result.Summary != "first result" ||
		len(first.Logs) != 1 || first.Logs[0].Text != "first stdout" {
		t.Fatalf("first: %+v, err = %v", first, err)
	}
	if _, err := view.Detail(finished.id(), 3); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unknown round error = %v", err)
	}
	writeJSON(running.path("state.json"), state{TaskID: running.id(), Round: 1, Status: "stopping", Mode: worker.ModeWrite})
	if detail, err := view.Detail(running.id(), 0); err != nil || detail.Status != "stopping" {
		t.Fatalf("stopping status = %q, err = %v", detail.Status, err)
	}
	t.Run("concurrent snapshots", func(t *testing.T) {
		for _, path := range []string{startPath, interrupted.path("state.lock"), interrupted.path("worker.lock")} {
			writer, err := lock(path, 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			reader, err := lockExisting(path, lockNonblocking)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { reader.Close() })
			if writer, err := lock(path, lockNonblocking); !errors.Is(err, errLockBusy) {
				if writer != nil {
					writer.Close()
				}
				t.Fatalf("writer acquired lock held by a reader, err = %v", err)
			}
		}
		results := make(chan error, 2)
		go func() {
			list, err := view.List()
			if err == nil && (len(list.Tasks) != 3 || list.Skipped != 1 || list.Tasks[2].Status != "failed") {
				err = fmt.Errorf("unexpected list: %+v", list)
			}
			results <- err
		}()
		go func() {
			detail, err := view.Detail(interrupted.id(), 0)
			if err == nil && detail.Status != "failed" {
				err = fmt.Errorf("interrupted task status = %q", detail.Status)
			}
			results <- err
		}()
		for range 2 {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
	})
	starting, err := lock(startPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer starting.Close()
	if _, err := view.Detail(interrupted.id(), 0); !errors.Is(err, ErrTaskViewBusy) {
		t.Fatalf("busy dispatch returned a status for the interrupted task: %v", err)
	}
	if list, err := view.List(); !errors.Is(err, ErrTaskViewBusy) {
		t.Fatalf("list during dispatch = %+v, err = %v", list, err)
	}
	const mismatch = "Codex resumed session 00000000-0000-0000-0000-000000000001, expected 00000000-0000-0000-0000-000000000002\nother diagnostic"
	writeJSON(finished.path("state.json"), state{TaskID: finished.id(), Round: 2, Status: "failed", Mode: worker.ModeWrite, Reason: mismatch})
	detail, err := view.Detail(finished.id(), 0)
	if err != nil || detail.Reason != "Codex resumed session [已隐藏], expected [已隐藏]\nother diagnostic" {
		t.Fatalf("redacted reason = %q, err = %v", detail.Reason, err)
	}
}

func TestTaskViewRejectsSymlinks(t *testing.T) {
	home, outside := t.TempDir(), t.TempDir()
	t.Setenv("BIU_HOME", home)
	root := filepath.Join(home, "tasks")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "task-40")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if err := fsutil.WriteJSON(filepath.Join(outside, "state.json"), state{TaskID: "task-40", Status: "completed"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "task-41")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := fsutil.WriteJSON(filepath.Join(dir, "state.json"), state{TaskID: "task-41", Status: "completed"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "state.json"), filepath.Join(dir, "worker.stderr.log")); err != nil {
		t.Fatal(err)
	}
	view, err := OpenTaskView()
	if err != nil {
		t.Fatal(err)
	}
	list, err := view.List()
	if err != nil || len(list.Tasks) != 1 || list.Skipped != 1 {
		t.Fatalf("list: %+v, err = %v", list, err)
	}
	detail, err := view.Detail("task-41", 0)
	if err != nil || len(detail.Logs) != 0 {
		t.Fatalf("detail: %+v, err = %v", detail, err)
	}
}
