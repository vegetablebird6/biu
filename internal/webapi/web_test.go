package webapi

import (
	"net/http/httptest"
	"strings"
	"testing"

	"biu/internal/task"
)

func TestWebAssets(t *testing.T) {
	assets, err := readWebAssets()
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 3 {
		t.Fatalf("want 3 embedded assets, got %d", len(assets))
	}
	page := string(assets["/"].data)
	if !strings.Contains(page, `src="/app.js"`) || !strings.Contains(page, `href="/style.css"`) {
		t.Fatal("embedded page does not reference both assets")
	}
}

func TestWebSameOrigin(t *testing.T) {
	t.Setenv("BIU_HOME", t.TempDir())
	view, err := task.OpenTaskView()
	if err != nil {
		t.Fatal(err)
	}
	assets, err := readWebAssets()
	if err != nil {
		t.Fatal(err)
	}
	a := api{host: "127.0.0.1:42424", origin: "http://127.0.0.1:42424", token: "expected", tasks: view, assets: assets}
	for _, test := range []struct {
		name, method, path, host, origin, token, body, contentType string
		status                                                     int
	}{
		{name: "root", method: "GET", path: "/", status: 200, body: string(assets["/"].data), contentType: "text/html; charset=utf-8"},
		{name: "javascript", method: "GET", path: "/app.js", status: 200, body: string(assets["/app.js"].data), contentType: "text/javascript; charset=utf-8"},
		{name: "css", method: "GET", path: "/style.css", status: 200, body: string(assets["/style.css"].data), contentType: "text/css; charset=utf-8"},
		{name: "head", method: "HEAD", path: "/", status: 200, contentType: "text/html; charset=utf-8"},
		{name: "asset methods", method: "POST", path: "/app.js", status: 405},
		{name: "no raw archive", method: "GET", path: "/console.zip", status: 404},
		{name: "no directory listing", method: "GET", path: "/web/", status: 404},
		{name: "no non-asset", method: "GET", path: "/extra.txt", status: 404},
		{name: "no traversal", method: "GET", path: "/%2e%2e/biu", status: 404},
		{name: "wrong host", method: "GET", path: "/", host: "example.org", status: 421},
		{name: "foreign origin asset", method: "GET", path: "/", origin: defaultOrigin, status: 403},
		{name: "foreign origin API", method: "GET", path: "/api/tasks", origin: defaultOrigin, token: a.token, status: 403},
		{name: "authorization required", method: "GET", path: "/api/tasks", status: 401},
		{name: "same-origin API", method: "GET", path: "/api/tasks", origin: a.origin, token: a.token, status: 200, body: "{\"tasks\":[],\"skipped\":0}\n"},
		{name: "same-origin preflight", method: "OPTIONS", path: "/api/tasks", origin: a.origin, status: 405},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(test.method, a.origin+test.path, nil)
			if test.host != "" {
				r.Host = test.host
			}
			if test.origin != "" {
				r.Header.Set("Origin", test.origin)
			}
			if test.token != "" {
				r.Header.Set("Authorization", "Bearer "+test.token)
			}
			w := httptest.NewRecorder()
			a.ServeHTTP(w, r)
			if w.Code != test.status || w.Code == 200 && w.Body.String() != test.body {
				t.Fatalf("status = %d, body matches = %t", w.Code, w.Body.String() == test.body)
			}
			if test.contentType != "" && w.Header().Get("Content-Type") != test.contentType {
				t.Fatalf("Content-Type = %q, want %q", w.Header().Get("Content-Type"), test.contentType)
			}
			if headers := w.Header(); headers.Get("Cache-Control") != "no-store" || headers.Get("Cross-Origin-Resource-Policy") != "same-origin" ||
				headers.Get("Access-Control-Allow-Origin") != "" || !strings.Contains(headers.Get("Content-Security-Policy"), "connect-src 'self'") {
				t.Fatalf("unexpected headers: %v", headers)
			}
		})
	}
}
