package webapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"biu/internal/fsutil"
	"biu/internal/task"
)

func TestDeleteAPI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BIU_HOME", home)
	view, err := task.OpenTaskView()
	if err != nil {
		t.Fatal(err)
	}
	newTask := func(id, status string) string {
		t.Helper()
		dir := filepath.Join(home, "tasks", id)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "state.json")
		if err := fsutil.WriteJSON(path, map[string]any{"task_id": id, "status": status, "round": 0}); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		query := url.Values{
			"round":      {"0"},
			"status":     {status},
			"updated_at": {info.ModTime().In(time.FixedZone("fixture", 8*60*60)).Format(time.RFC3339Nano)},
		}
		return "/api/tasks/" + id + "?" + query.Encode()
	}
	completed := newTask("task-1", "completed")
	succeeded := newTask("task-2", "succeeded")
	failed := newTask("task-3", "failed")
	if err := os.WriteFile(filepath.Join(home, "tasks", ".delete-task-3"), []byte("collision"), 0600); err != nil {
		t.Fatal(err)
	}
	a := api{host: "127.0.0.1:42424", origin: defaultOrigin, token: "expected", tasks: view}
	for _, test := range []struct {
		name, method, path, origin, token, requested string
		status                                       int
	}{
		{name: "no origin", method: "DELETE", path: completed, token: a.token, status: 403},
		{name: "other origin", method: "DELETE", path: completed, origin: "http://127.0.0.1:9000", token: a.token, status: 403},
		{name: "missing token", method: "DELETE", path: completed, origin: a.origin, status: 401},
		{name: "wrong token", method: "DELETE", path: completed, origin: a.origin, token: "wrong", status: 401},
		{name: "no bulk delete", method: "DELETE", path: "/api/tasks", origin: a.origin, token: a.token, status: 405},
		{name: "missing snapshot", method: "DELETE", path: "/api/tasks/task-1", origin: a.origin, token: a.token, status: 400},
		{name: "duplicate round", method: "DELETE", path: completed + "&round=0", origin: a.origin, token: a.token, status: 400},
		{name: "invalid time", method: "DELETE", path: "/api/tasks/task-1?round=0&status=completed&updated_at=bad", origin: a.origin, token: a.token, status: 400},
		{name: "invalid status", method: "DELETE", path: strings.Replace(completed, "status=completed", "status=bad", 1), origin: a.origin, token: a.token, status: 400},
		{name: "invalid ID", method: "DELETE", path: strings.Replace(completed, "task-1", "..%2ftask-1", 1), origin: a.origin, token: a.token, status: 400},
		{name: "status updated", method: "DELETE", path: strings.Replace(completed, "status=completed", "status=failed", 1), origin: a.origin, token: a.token, status: 409},
		{name: "pending acceptance", method: "DELETE", path: succeeded, origin: a.origin, token: a.token, status: 409},
		{name: "cleanup failure", method: "DELETE", path: failed, origin: a.origin, token: a.token, status: 500},
		{name: "foreign preflight", method: "OPTIONS", path: completed, origin: "http://localhost:5173", requested: "DELETE", status: 403},
		{name: "no bulk preflight", method: "OPTIONS", path: "/api/tasks", origin: a.origin, requested: "DELETE", status: 403},
		{name: "delete preflight", method: "OPTIONS", path: completed, origin: a.origin, requested: "DELETE", status: 204},
		{name: "delete", method: "DELETE", path: completed, origin: a.origin, token: a.token, status: 204},
		{name: "deleted task", method: "DELETE", path: completed, origin: a.origin, token: a.token, status: 404},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(test.method, "http://"+a.host+test.path, nil)
			if test.origin != "" {
				r.Header.Set("Origin", test.origin)
			}
			if test.token != "" {
				r.Header.Set("Authorization", "Bearer "+test.token)
			}
			if test.requested != "" {
				r.Header.Set("Access-Control-Request-Method", test.requested)
				r.Header.Set("Access-Control-Request-Headers", "authorization")
			}
			w := httptest.NewRecorder()
			a.ServeHTTP(w, r)
			if w.Code != test.status || (w.Code == http.StatusNoContent && w.Body.Len() != 0) {
				t.Fatalf("delete response = %d %q", w.Code, w.Body)
			}
			if strings.Contains(w.Body.String(), home) {
				t.Fatalf("response exposed the data directory: %s", w.Body)
			}
			if test.requested == "DELETE" && w.Code == http.StatusNoContent &&
				(w.Header().Get("Access-Control-Allow-Methods") != "DELETE" || w.Header().Get("Access-Control-Allow-Headers") != "Authorization") {
				t.Fatalf("invalid preflight headers: %v", w.Header())
			}
		})
	}
	for _, id := range []string{"task-2", "task-3"} {
		if _, err := os.Stat(filepath.Join(home, "tasks", id, "state.json")); err != nil {
			t.Fatalf("unselected task %s changed: %v", id, err)
		}
	}

	path := newTask("task-4", "stopped")
	a.origin = "http://" + a.host
	a.assets = map[string]webAsset{}
	r := httptest.NewRequest(http.MethodDelete, a.origin+path, nil)
	r.Header.Set("Origin", a.origin)
	r.Header.Set("Authorization", "Bearer "+a.token)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("same-origin deletion = %d %q, headers = %v", w.Code, w.Body, w.Header())
	}
	if _, err := os.Stat(filepath.Join(home, "tasks", "task-4")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("same-origin deletion did not remove selected task: %v", err)
	}
}
