package webapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"biu/internal/task"
)

type api struct {
	host   string
	origin string
	token  string
	tasks  task.TaskView
	assets map[string]webAsset
}

func (a api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	headers := w.Header()
	headers.Set("Cache-Control", "no-store")
	headers.Set("X-Content-Type-Options", "nosniff")
	headers.Set("X-Frame-Options", "DENY")
	headers.Set("Referrer-Policy", "no-referrer")
	headers.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	if a.assets != nil {
		headers.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		headers.Set("Cross-Origin-Resource-Policy", "same-origin")
	}
	headers.Set("Vary", "Origin, Access-Control-Request-Method, Access-Control-Request-Headers")
	if r.Host != a.host {
		writeError(w, http.StatusMisdirectedRequest, "invalid host")
		return
	}
	origins := r.Header.Values("Origin")
	allowedOrigin := len(origins) == 1 && origins[0] == a.origin
	if len(origins) != 0 && !allowedOrigin {
		writeError(w, http.StatusForbidden, "origin not allowed")
		return
	}
	if allowedOrigin && a.assets == nil {
		headers.Set("Access-Control-Allow-Origin", a.origin)
	}
	id, detailRoute := strings.CutPrefix(r.URL.Path, "/api/tasks/")
	if r.URL.Path != "/api/tasks" && !detailRoute {
		if asset, ok := a.assets[r.URL.Path]; ok {
			serveAsset(w, r, asset)
			return
		}
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method == http.MethodOptions && a.assets == nil {
		method := r.Header.Values("Access-Control-Request-Method")
		requested := r.Header.Values("Access-Control-Request-Headers")
		if !allowedOrigin || len(method) != 1 || (method[0] != http.MethodGet && !(detailRoute && method[0] == http.MethodDelete)) ||
			len(requested) != 1 || !strings.EqualFold(strings.TrimSpace(requested[0]), "Authorization") {
			writeError(w, http.StatusForbidden, "preflight not allowed")
			return
		}
		headers.Set("Access-Control-Allow-Methods", method[0])
		headers.Set("Access-Control-Allow-Headers", "Authorization")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	deleting := detailRoute && r.Method == http.MethodDelete
	if r.Method != http.MethodGet && !deleting {
		allow := "GET"
		if detailRoute {
			allow += ", DELETE"
		}
		if a.assets == nil {
			allow += ", OPTIONS"
		}
		headers.Set("Allow", allow)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if deleting && !allowedOrigin {
		writeError(w, http.StatusForbidden, "origin not allowed")
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+a.token)) != 1 {
		headers.Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "authorization required")
		return
	}
	if deleting {
		a.serveDelete(w, r, id)
		return
	}
	a.serveAPI(w, r)
}

func (a api) serveDelete(w http.ResponseWriter, r *http.Request, id string) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) != 3 || len(query["round"]) != 1 || len(query["status"]) != 1 || len(query["updated_at"]) != 1 {
		writeError(w, http.StatusBadRequest, "invalid deletion snapshot")
		return
	}
	round, roundErr := strconv.Atoi(query.Get("round"))
	updated, timeErr := time.Parse(time.RFC3339, query.Get("updated_at"))
	if roundErr != nil || strconv.Itoa(round) != query.Get("round") || timeErr != nil {
		writeError(w, http.StatusBadRequest, "invalid deletion snapshot")
		return
	}
	err = a.tasks.Delete(id, task.TaskDeletion{Round: round, Status: query.Get("status"), UpdatedAt: updated})
	switch {
	case errors.Is(err, task.ErrInvalidTaskDeletion):
		writeError(w, http.StatusBadRequest, "invalid deletion snapshot")
	case errors.Is(err, os.ErrNotExist):
		writeError(w, http.StatusNotFound, "task not found")
	case errors.Is(err, task.ErrTaskDeleteConflict):
		writeError(w, http.StatusConflict, "task changed or cannot be deleted")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not delete task")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a api) serveAPI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/tasks" {
		list, err := a.tasks.List()
		if errors.Is(err, task.ErrTaskViewBusy) {
			writeError(w, http.StatusServiceUnavailable, "task state is being updated")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not read the task directory")
			return
		}
		writeJSON(w, http.StatusOK, list)
		return
	}
	id, ok := strings.CutPrefix(r.URL.Path, "/api/tasks/")
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) > 0 && (len(query) != 1 || len(query["round"]) != 1) {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var round int
	if values := query["round"]; len(values) == 1 {
		round, err = strconv.Atoi(values[0])
		if err != nil || round < 1 || strconv.Itoa(round) != values[0] {
			writeError(w, http.StatusBadRequest, "round must be a positive integer")
			return
		}
	}
	detail, err := a.tasks.Detail(id, round)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusNotFound, "task or round not found")
	} else if errors.Is(err, task.ErrTaskViewBusy) {
		writeError(w, http.StatusServiceUnavailable, "task state is being updated")
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read task details")
	} else {
		writeJSON(w, http.StatusOK, detail)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
