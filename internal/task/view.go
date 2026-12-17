package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"biu/internal/worker"
)

const (
	viewJSONLimit = 8 << 20
	viewLogLimit  = 32 << 10
)

var ErrTaskViewBusy = errors.New("task state is being updated")

const nativeSessionUUID = `[\da-f]{8}-[\da-f]{4}-[\da-f]{4}-[\da-f]{4}-[\da-f]{12}`

var resumeMismatch = regexp.MustCompile(`(?i)(Codex resumed session )` + nativeSessionUUID + `(, expected )` + nativeSessionUUID)

type TaskView struct {
	home string
}

type TaskSummary struct {
	TaskID    string     `json:"task_id"`
	Goal      string     `json:"goal"`
	Status    string     `json:"status"`
	Mode      string     `json:"mode"`
	Worker    string     `json:"worker"`
	WorkDir   string     `json:"work_dir"`
	Round     int        `json:"round"`
	UpdatedAt time.Time  `json:"updated_at"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

type TaskList struct {
	Tasks   []TaskSummary `json:"tasks"`
	Skipped int           `json:"skipped"`
}

type TaskDetail struct {
	TaskSummary
	CurrentRound int            `json:"current_round"`
	Feedback     string         `json:"feedback,omitempty"`
	Repositories []string       `json:"repositories,omitempty"`
	Reason       string         `json:"reason,omitempty"`
	Result       *worker.Result `json:"result,omitempty"`
	Logs         []TaskLog      `json:"logs"`
}

type TaskLog struct {
	Name      string `json:"name"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

func OpenTaskView() (TaskView, error) {
	home, err := dataHome()
	return TaskView{home: home}, err
}

func (v TaskView) List() (TaskList, error) {
	list := TaskList{Tasks: []TaskSummary{}}
	root := filepath.Join(v.home, "tasks")
	if err := viewDirectory(root); errors.Is(err, os.ErrNotExist) {
		return list, nil
	} else if err != nil {
		return list, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return list, err
	}
	for _, entry := range entries {
		t, err := taskPath(v.home, entry.Name())
		if err != nil {
			continue
		}
		summary, err := v.summary(t)
		if errors.Is(err, ErrTaskViewBusy) {
			return TaskList{}, err
		}
		if err != nil {
			list.Skipped++
			continue
		}
		list.Tasks = append(list.Tasks, summary)
	}
	sort.Slice(list.Tasks, func(i, j int) bool {
		a, b := list.Tasks[i], list.Tasks[j]
		if activeViewStatus(a.Status) != activeViewStatus(b.Status) {
			return activeViewStatus(a.Status)
		}
		if a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.TaskID < b.TaskID
		}
		return a.UpdatedAt.After(b.UpdatedAt)
	})
	return list, nil
}

func activeViewStatus(status string) bool {
	return status == "running" || status == "stopping"
}

func (v TaskView) summary(t task) (TaskSummary, error) {
	s, updated, err := v.current(t)
	if err != nil {
		return TaskSummary{}, err
	}
	goal, firstInputTime, err := t.viewGoal(s.Mode == "")
	if err != nil {
		return TaskSummary{}, err
	}
	if len(goal) > 280 {
		if runes := []rune(goal); len(runes) > 280 {
			goal = string(runes[:280]) + "…"
		}
	}
	return t.viewSummary(s, updated, goal, firstInputTime), nil
}

func (v TaskView) Detail(id string, round int) (TaskDetail, error) {
	t, err := taskPath(v.home, id)
	if err != nil || round < 0 {
		return TaskDetail{}, os.ErrNotExist
	}
	s, updated, err := v.current(t)
	if err != nil {
		return TaskDetail{}, err
	}
	currentRound := s.round()
	if round > currentRound {
		return TaskDetail{}, os.ErrNotExist
	}
	if round != 0 && round != currentRound {
		path := t.roundStatePath(round)
		if err := viewDirectory(filepath.Dir(path)); err != nil {
			return TaskDetail{}, err
		}
		s, updated, err = t.viewState(path)
		if err != nil {
			return TaskDetail{}, err
		}
		if s.round() != round {
			return TaskDetail{}, errors.New("mismatched historical task round")
		}
	}
	goal, firstInputTime, err := t.viewGoal(s.Mode == "")
	if err != nil {
		return TaskDetail{}, err
	}
	logs := t.roundDir(s.round())
	if err := viewDirectory(string(logs)); err != nil {
		return TaskDetail{}, err
	}
	detail := TaskDetail{
		TaskSummary: t.viewSummary(s, updated, goal, firstInputTime), CurrentRound: currentRound,
		Repositories: s.Repositories, Reason: redactViewReason(s.Reason, s.SessionID), Result: s.Result, Logs: []TaskLog{},
	}
	if s.round() > 1 {
		var input struct {
			Feedback string `json:"feedback"`
		}
		if _, err := viewReadJSON(logs.path("worker.input.json"), &input); err != nil {
			return TaskDetail{}, err
		}
		detail.Feedback = input.Feedback
	}
	for _, name := range []string{"worker.events.jsonl", "worker.stdout.log", "worker.stdout.json", "worker.stderr.log"} {
		if log, err := logs.tailViewLog(name, s.SessionID); err == nil {
			detail.Logs = append(detail.Logs, log)
		}
	}
	return detail, nil
}

func (v TaskView) current(t task) (state, time.Time, error) {
	if err := viewDirectory(string(t)); err != nil {
		return state{}, time.Time{}, err
	}
	path := t.path("state.json")
	s, updated, err := t.viewState(path)
	if err != nil || s.Mode == "" || s.ended() {
		return s, updated, err
	}
	// A dispatch can publish running before the Worker acquires its lock.
	gate, err := lockExisting(filepath.Join(v.home, "start.lock"), lockNonblocking)
	if errors.Is(err, errLockBusy) {
		return s, updated, ErrTaskViewBusy
	}
	if errors.Is(err, os.ErrNotExist) {
		// Dispatch creates this gate before it publishes a task.
		s.applyWorkerStatus(false)
		return s, updated, nil
	}
	if err != nil {
		return s, updated, err
	}
	defer gate.Close()
	alive, err := t.probeWorker(lockExisting)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return s, updated, err
	}
	// The Worker publishes its final state before dropping the lock.
	s, updated, err = t.viewState(path)
	if err != nil || s.Mode == "" || s.ended() {
		return s, updated, err
	}
	if !alive || s.Status != "stopping" {
		s.applyWorkerStatus(alive)
	}
	return s, updated, nil
}

func (t task) viewState(path string) (state, time.Time, error) {
	var s state
	if runtime.GOOS == "windows" && path == t.path("state.json") {
		gate, err := lockExisting(t.path("state.lock"), lockNonblocking)
		if err == nil {
			defer gate.Close()
		} else if errors.Is(err, errLockBusy) {
			return s, time.Time{}, ErrTaskViewBusy
		} else if !errors.Is(err, os.ErrNotExist) {
			return s, time.Time{}, err
		}
	}
	updated, err := viewReadJSON(path, &s)
	if err == nil && (s.TaskID != t.id() || s.Status == "" || s.Round < 0) {
		err = errors.New("invalid task state")
	}
	return s, updated, err
}

func redactViewReason(reason, sessionID string) string {
	reason = resumeMismatch.ReplaceAllString(reason, `${1}[已隐藏]${2}[已隐藏]`)
	reason = worker.RedactDSHSessionIDs(reason)
	if sessionID != "" {
		reason = strings.ReplaceAll(reason, sessionID, "[已隐藏]")
	}
	return reason
}

func (t task) viewGoal(legacy bool) (string, time.Time, error) {
	var input struct {
		Goal string `json:"goal"`
	}
	modified, err := viewReadJSON(t.path("worker.input.json"), &input)
	if legacy && errors.Is(err, os.ErrNotExist) {
		path := t.path("requirements", "1.json")
		err = viewDirectory(filepath.Dir(path))
		if err == nil {
			modified, err = viewReadJSON(path, &input)
		}
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	}
	return input.Goal, modified, err
}

func (t task) viewSummary(s state, updated time.Time, goal string, firstInputTime time.Time) TaskSummary {
	round := s.round()
	summary := TaskSummary{TaskID: s.TaskID, Goal: goal, Status: s.Status, Mode: s.Mode,
		Worker: s.Worker, WorkDir: s.WorkDir, Round: round, UpdatedAt: updated}
	logs := t.roundDir(round)
	if round > 1 {
		if err := viewDirectory(string(logs)); err != nil {
			return summary
		}
		summary.StartedAt = viewFileTime(logs.path("worker.input.json"))
	} else if !firstInputTime.IsZero() {
		summary.StartedAt = &firstInputTime
	}
	summary.EndedAt = viewFileTime(logs.path("worker.exit.json"))
	return summary
}

func viewDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || resolved != path {
		return fmt.Errorf("refusing nonphysical task directory %s", path)
	}
	return nil
}

func viewReadJSON(path string, dest any) (time.Time, error) {
	f, err := openViewFile(path)
	if err != nil {
		return time.Time{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return time.Time{}, err
	}
	data, err := io.ReadAll(io.LimitReader(f, viewJSONLimit+1))
	if err != nil {
		return time.Time{}, err
	}
	if len(data) > viewJSONLimit {
		return time.Time{}, errors.New("task JSON exceeds the view size limit")
	}
	return info.ModTime().UTC(), json.Unmarshal(data, dest)
}

func viewFileTime(path string) *time.Time {
	f, err := openViewFile(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil {
		modified := info.ModTime().UTC()
		return &modified
	}
	return nil
}

func (t task) tailViewLog(name, sessionID string) (TaskLog, error) {
	log := TaskLog{Name: name}
	f, err := openViewFile(t.path(name))
	if err != nil {
		return log, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return log, err
	}
	start := max(info.Size()-viewLogLimit, 0)
	data, err := io.ReadAll(io.NewSectionReader(f, start, info.Size()-start))
	if err != nil {
		return log, err
	}
	log.Truncated = start > 0
	log.Text = strings.ToValidUTF8(string(data), "�")
	log.Text = worker.RedactDSHSessionIDs(log.Text)
	if sessionID != "" {
		log.Text = strings.ReplaceAll(log.Text, sessionID, "[已隐藏]")
	}
	if name == "worker.events.jsonl" {
		lines := strings.Split(log.Text, "\n")
		if log.Truncated {
			lines = lines[1:]
		}
		var events strings.Builder
		for _, line := range lines {
			if strings.TrimSpace(line) == "" {
				continue
			}
			dec := json.NewDecoder(strings.NewReader(line))
			dec.UseNumber()
			var event any
			if !json.Valid([]byte(line)) || dec.Decode(&event) != nil {
				log.Truncated = true
				continue
			}
			redactEvent(event)
			data, _ := json.Marshal(event)
			events.Write(data)
			events.WriteByte('\n')
		}
		log.Text = events.String()
	}
	return log, nil
}

func redactEvent(event any) {
	switch value := event.(type) {
	case map[string]any:
		for key, child := range value {
			switch strings.ToLower(key) {
			case "session_id", "sessionid", "thread_id":
				delete(value, key)
			default:
				redactEvent(child)
			}
		}
	case []any:
		for _, child := range value {
			redactEvent(child)
		}
	}
}
