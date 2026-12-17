package webapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"biu/internal/task"
)

func TestAPIBoundary(t *testing.T) {
	t.Setenv("BIU_HOME", t.TempDir())
	view, err := task.OpenTaskView()
	if err != nil {
		t.Fatal(err)
	}
	a := api{host: "127.0.0.1:42424", origin: defaultOrigin, token: "expected", tasks: view}
	for _, test := range []struct {
		name, method, path, host, origin, token, preflightMethod, preflightHeaders string
		status                                                                     int
		cors                                                                       bool
	}{
		{name: "authorized", method: "GET", path: "/api/tasks", origin: a.origin, token: a.token, status: 200, cors: true},
		{name: "CLI", method: "GET", path: "/api/tasks", token: a.token, status: 200},
		{name: "wrong host", method: "GET", path: "/api/tasks", host: "example.org", origin: a.origin, token: a.token, status: 421},
		{name: "wrong origin", method: "GET", path: "/api/tasks", origin: "http://127.0.0.1:9999", token: a.token, status: 403},
		{name: "missing token", method: "GET", path: "/api/tasks", origin: a.origin, status: 401, cors: true},
		{name: "wrong token", method: "GET", path: "/api/tasks", token: "wrong", status: 401},
		{name: "query token", method: "GET", path: "/api/tasks?token=expected", status: 401},
		{name: "method", method: "POST", path: "/api/tasks", token: a.token, status: 405},
		{name: "preflight", method: "OPTIONS", path: "/api/tasks", origin: a.origin, preflightMethod: "GET", preflightHeaders: "authorization", status: 204, cors: true},
		{name: "other preflight origin", method: "OPTIONS", path: "/api/tasks", origin: "http://localhost:5173", preflightMethod: "GET", preflightHeaders: "authorization", status: 403},
		{name: "other preflight method", method: "OPTIONS", path: "/api/tasks", origin: a.origin, preflightMethod: "POST", preflightHeaders: "authorization", status: 403, cors: true},
		{name: "extra preflight header", method: "OPTIONS", path: "/api/tasks", origin: a.origin, preflightMethod: "GET", preflightHeaders: "authorization, x-test", status: 403, cors: true},
		{name: "invalid round", method: "GET", path: "/api/tasks/task-1?round=0", token: a.token, status: 400},
		{name: "path traversal", method: "GET", path: "/api/tasks/%2e%2e%2fconfig.json", token: a.token, status: 404},
		{name: "no frontend", method: "GET", path: "/", status: 404},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(test.method, "http://"+a.host+test.path, nil)
			if test.host != "" {
				r.Host = test.host
			}
			if test.origin != "" {
				r.Header.Set("Origin", test.origin)
			}
			if test.token != "" {
				r.Header.Set("Authorization", "Bearer "+test.token)
			}
			if test.preflightMethod != "" {
				r.Header.Set("Access-Control-Request-Method", test.preflightMethod)
				r.Header.Set("Access-Control-Request-Headers", test.preflightHeaders)
			}
			w := httptest.NewRecorder()
			a.ServeHTTP(w, r)
			if w.Code != test.status {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body)
			}
			if got := w.Header().Get("Access-Control-Allow-Origin"); test.cors && got != a.origin || !test.cors && got != "" {
				t.Fatalf("Access-Control-Allow-Origin = %q", got)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("missing Cache-Control: no-store")
			}
			if w.Code == http.StatusNoContent && (w.Header().Get("Access-Control-Allow-Headers") != "Authorization" ||
				w.Header().Get("Access-Control-Allow-Methods") != "GET") {
				t.Fatal("preflight omitted allowed headers or methods")
			}
			if w.Code == http.StatusOK && w.Body.String() != "{\"tasks\":[],\"skipped\":0}\n" {
				t.Fatalf("empty list = %s", w.Body)
			}
		})
	}
}

func TestValidOrigin(t *testing.T) {
	for _, origin := range []string{"http://127.0.0.1:1", defaultOrigin, "http://127.0.0.1:65535"} {
		if !validOrigin(origin) {
			t.Errorf("valid origin %q rejected", origin)
		}
	}
	for _, origin := range []string{"", "null", "https://127.0.0.1:5173", "http://127.0.0.1:05173", "http://localhost:5173", "http://127.0.0.1", "http://127.0.0.1:5173/", "http://127.0.0.1:0", "http://127.0.0.1:65536", "http://127.0.0.1:5173.evil", "http://127.0.0.1:5173?anything", "http://127.0.0.1:5173@evil"} {
		if validOrigin(origin) {
			t.Errorf("invalid origin %q accepted", origin)
		}
	}
}
