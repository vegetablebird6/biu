package task

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"biu/internal/fsutil"
	"biu/internal/worker"
)

func TestTaskViewDelete(t *testing.T) {
	t.Setenv("BIU_HOME", t.TempDir())
	view, err := OpenTaskView()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	output := filepath.Join(work, "result.txt")
	if err := os.WriteFile(output, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	create := func(t *testing.T, id string, s state) (task, TaskDeletion) {
		t.Helper()
		dir, err := taskPath(view.home, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(string(dir), 0700); err != nil {
			t.Fatal(err)
		}
		s.TaskID, s.WorkDir = id, work
		record := struct {
			state
			ProjectRoot string `json:"project_root"`
		}{s, work}
		if err := fsutil.WriteJSON(dir.path("state.json"), record); err != nil {
			t.Fatal(err)
		}
		if err := fsutil.WriteJSON(dir.path("worker.input.json"), request{Goal: "keep business files"}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir.path("test.log"), []byte("task log"), 0600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(dir.path("state.json"))
		if err != nil {
			t.Fatal(err)
		}
		return dir, TaskDeletion{Round: s.round(), Status: s.Status, UpdatedAt: info.ModTime()}
	}

	t.Run("legacy active marker", func(t *testing.T) {
		active := projectActivePath(view.home, work)
		if err := os.MkdirAll(filepath.Dir(active), 0700); err != nil {
			t.Fatal(err)
		}
		for _, round := range []int{0, 1, 3} {
			id := "task-" + strconv.Itoa(10+round)
			dir, snapshot := create(t, id, state{Round: round, Status: "completed"})
			marker := id
			if round == 3 {
				marker = "task-99"
			}
			if err := os.WriteFile(active, []byte(marker), 0600); err != nil {
				t.Fatal(err)
			}
			if err := view.Delete(id, snapshot); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(string(dir)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("deleted task directory: %v", err)
			}
			data, err := os.ReadFile(active)
			if (marker == id && !errors.Is(err, os.ErrNotExist)) || (marker != id && (err != nil || string(data) != marker)) {
				t.Fatalf("active marker %q: got %q, err = %v", marker, data, err)
			}
		}
	})

	t.Run("active and pending tasks", func(t *testing.T) {
		for i, status := range []string{"running", "stopping", "succeeded"} {
			id := "task-" + strconv.Itoa(20+i)
			_, snapshot := create(t, id, state{Status: status, Mode: worker.ModeWrite})
			if err := view.Delete(id, snapshot); !errors.Is(err, ErrTaskDeleteConflict) {
				t.Fatalf("%s task deletion = %v", status, err)
			}
		}
		_, snapshot := create(t, "task-24", state{Status: "blocked", Mode: worker.ModeWrite, RolePID: 1})
		if err := view.Delete("task-24", snapshot); !errors.Is(err, ErrTaskDeleteConflict) {
			t.Fatalf("unconfirmed role deletion = %v", err)
		}
	})

	t.Run("interrupted task", func(t *testing.T) {
		const id = "task-30"
		dir, _ := create(t, id, state{Status: "running", Mode: worker.ModeWrite})
		detail, err := view.Detail(id, 0)
		if err != nil || detail.Status != "failed" {
			t.Fatalf("interrupted detail = %+v, err = %v", detail, err)
		}
		snapshot := TaskDeletion{Round: detail.Round, Status: detail.Status, UpdatedAt: detail.UpdatedAt}
		live, err := lock(dir.path("worker.lock"), 0)
		if err != nil {
			t.Fatal(err)
		}
		deleteErr := view.Delete(id, snapshot)
		if err := live.Close(); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(deleteErr, ErrTaskDeleteConflict) {
			t.Fatalf("active Worker deletion = %v", deleteErr)
		}
		if err := view.Delete(id, snapshot); err != nil {
			t.Fatalf("interrupted task deletion = %v", err)
		}
	})

	t.Run("stale snapshot", func(t *testing.T) {
		const id = "task-40"
		dir, snapshot := create(t, id, state{Status: "failed", Mode: worker.ModeWrite, Round: 1})
		gate, err := lock(filepath.Join(view.home, "start.lock"), 0)
		if err != nil {
			t.Fatal(err)
		}
		result := make(chan error, 1)
		go func() { result <- view.Delete(id, snapshot) }()
		writeErr := fsutil.WriteJSON(dir.path("state.json"), state{TaskID: id, Status: "failed", Mode: worker.ModeWrite, Round: 2})
		if err := gate.Close(); err != nil {
			t.Fatal(err)
		}
		if writeErr != nil {
			t.Fatal(writeErr)
		}
		if err := <-result; !errors.Is(err, ErrTaskDeleteConflict) {
			t.Fatalf("stale deletion returned %v", err)
		}
		if _, err := os.Stat(dir.path("test.log")); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(dir.path("state.json"))
		if err != nil {
			t.Fatal(err)
		}
		conflicts := []TaskDeletion{
			{Round: 1, Status: "failed", UpdatedAt: info.ModTime()},
			{Round: 2, Status: "failed", UpdatedAt: info.ModTime().Add(-time.Hour)},
			{Round: 2, Status: "stopped", UpdatedAt: info.ModTime()},
		}
		for _, expected := range conflicts {
			if err := view.Delete(id, expected); !errors.Is(err, ErrTaskDeleteConflict) {
				t.Fatalf("stale snapshot %+v returned %v", expected, err)
			}
		}
	})

	t.Run("staged cleanup stays with CLI", func(t *testing.T) {
		const id = "task-50"
		pending := filepath.Join(view.home, "tasks", ".delete-"+id)
		if err := os.Mkdir(pending, 0700); err != nil {
			t.Fatal(err)
		}
		snapshot := TaskDeletion{Status: "completed", UpdatedAt: time.Now()}
		if err := view.Delete(id, snapshot); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("hidden task returned %v", err)
		}
		if _, err := os.Stat(pending); err != nil {
			t.Fatal(err)
		}
		if err := deleteTask(view.home, id); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(pending); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("CLI did not clear hidden task: %v", err)
		}
	})
	if data, err := os.ReadFile(output); err != nil || string(data) != "keep" {
		t.Fatalf("business file changed: %q, %v", data, err)
	}
}
