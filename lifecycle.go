package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func parseRound(raw string) (int, error) {
	round, err := strconv.Atoi(raw)
	if err != nil || round <= 0 || strconv.Itoa(round) != raw {
		return 0, fmt.Errorf("invalid round %q: expected a positive integer", raw)
	}
	return round, nil
}

func completeTask(home, id string, round int) error {
	gate, err := lock(filepath.Join(home, "start.lock"), 0)
	if err != nil {
		return err
	}
	defer gate.Close()
	t, err := findTask(home, id)
	if err != nil {
		return err
	}
	return t.withState(func(s *state) (bool, error) {
		if err := checkTaskRound(t, *s, round); err != nil {
			return false, err
		}
		if s.Status != "succeeded" && s.Status != "completed" || s.Result == nil || s.Result.validate() != nil {
			return false, fmt.Errorf("task %s round %d cannot be completed without a successful Worker result (%s)", id, round, s.Status)
		}
		if s.RolePID != 0 {
			return false, fmt.Errorf("cannot confirm task %s role and descendants exited", id)
		}
		if s.Status == "completed" {
			return false, nil
		}
		s.Status = "completed"
		return true, nil
	})
}

func checkTaskRound(t task, s state, expected int) error {
	if s.TaskID != t.id() || s.Mode != modeReadonly && s.Mode != modeWrite {
		return fmt.Errorf("task %s does not have a current Worker round", t.id())
	}
	if s.round() != expected {
		return fmt.Errorf("task %s is at round %d, requested round %d", t.id(), s.round(), expected)
	}
	return nil
}

func readFeedback(in io.Reader) (string, error) {
	var input struct {
		Feedback string `json:"feedback"`
	}
	dec := json.NewDecoder(in)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil {
		return "", fmt.Errorf("invalid reopen input: %w", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return "", errors.New("invalid reopen input: expected exactly one JSON object")
	}
	if strings.TrimSpace(input.Feedback) == "" {
		return "", errors.New("feedback is required")
	}
	return input.Feedback, nil
}

func reopenTask(home, id string, round int, fresh bool, in io.Reader) (task, error) {
	feedback, err := readFeedback(in)
	if err != nil {
		return "", err
	}
	if round+1 <= round {
		return "", fmt.Errorf("task %s cannot exceed round %d", id, round)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	cwd, err = canonicalPath(cwd)
	if err != nil {
		return "", err
	}
	gate, err := lock(filepath.Join(home, "start.lock"), 0)
	if err != nil {
		return "", err
	}
	defer gate.Close()
	t, err := findTask(home, id)
	if err != nil {
		return "", err
	}
	prior, err := t.readState()
	if err != nil {
		return "", err
	}
	if err := checkTaskRound(t, prior, round); err != nil {
		return "", err
	}
	if cwd != prior.WorkDir {
		return "", fmt.Errorf("reopen task %s from its original working directory %s", id, prior.WorkDir)
	}
	currentScope, err := repositoryScope(home, cwd, prior.Mode, prior.Repositories)
	if err != nil {
		return "", err
	}
	if !slices.Equal(currentScope, prior.Repositories) || len(currentScope) == 0 || currentScope[0] != prior.WorkDir {
		return "", fmt.Errorf("task %s repository scope changed", id)
	}

	cfg, err := loadConfig(home)
	if err != nil {
		return "", err
	}
	cfg, _, err = cfg.forTask(prior.Worker)
	if err != nil {
		return "", err
	}
	worker := cfg.Workers[0]
	argv, err := resolveCommand(worker.commandFor(prior.Mode), cwd)
	if err != nil {
		return "", fmt.Errorf("resolve worker %q: %w", worker.Name, err)
	}
	resumable, err := worker.sessionFor(argv[0])
	if err != nil {
		return "", fmt.Errorf("worker %q: %w", worker.Name, err)
	}
	logs := t.roundDir(round)
	if err := physicalDirectory(string(logs)); err != nil {
		return "", err
	}
	var previousJob workerDispatch
	if err := readJSON(logs.path("config.json"), &previousJob); err != nil {
		return "", err
	}
	if worker.Name != previousJob.Worker.Name || !slices.Equal(worker.Command, previousJob.Worker.Command) ||
		!slices.Equal(argv, previousJob.Argv) {
		return "", fmt.Errorf("task %s Worker configuration or executable has changed", id)
	}
	if (previousJob.Worker.SupportsResume || validCodexSessionID(prior.SessionID)) && !worker.SupportsResume && !fresh {
		return "", fmt.Errorf("task %s Worker no longer supports resume; reopen with --fresh to run without extending the native session", id)
	}
	if err := checkActiveScopes(home, prior); err != nil {
		return "", err
	}

	next := state{TaskID: id, Round: round + 1, Status: "running", Mode: prior.Mode, Worker: worker.Name,
		WorkDir: cwd, Repositories: prior.Repositories, LogDir: string(t.roundDir(round + 1))}
	job := workerDispatch{Worker: worker, Argv: argv, TimeoutSeconds: cfg.TimeoutSeconds}
	var prepared bool
	err = t.withState(func(s *state) (bool, error) {
		if err := checkTaskRound(t, *s, round); err != nil {
			return false, err
		}
		workerLock, err := t.lockExitedWorker(s)
		if err != nil {
			return false, err
		}
		defer workerLock.Close()
		prior := *s
		if !prior.ended() {
			prior.Status, prior.Reason = "failed", "background worker exited before finishing"
		}
		switch prior.Status {
		case "succeeded", "completed":
		case "failed", "stopped":
			if !fresh {
				return false, fmt.Errorf("reopening task %s in state %s requires --fresh", id, prior.Status)
			}
		default:
			return false, fmt.Errorf("cannot reopen task %s in state %s", id, prior.Status)
		}
		if !fresh && resumable && prior.SessionID != "" {
			if !validCodexSessionID(prior.SessionID) {
				return false, fmt.Errorf("task %s round %d has an invalid native session ID", id, round)
			}
			if _, err := os.Lstat(logs.path("session-successor")); errors.Is(err, os.ErrNotExist) {
				next.ResumeFrom, next.ResumeRound, job.ResumeID = id, round, prior.SessionID
			} else if err != nil {
				return false, err
			}
		}
		goal, err := t.reopenGoal(prior)
		if err != nil {
			return false, err
		}
		h := handoff{request: request{Goal: goal, Worker: worker.Name, Repositories: next.Repositories},
			TaskID: id, Round: next.Round, Feedback: feedback, Mode: next.Mode,
			ResumeFrom: next.ResumeFrom, ResumeRound: next.ResumeRound,
			Instructions: workerInstructions(next.Mode, true) + "按 feedback 的本轮授权返工。历史反馈和摘要供定位。"}
		if err := t.prepareReopen(prior, job, h); err != nil {
			return false, err
		}
		prepared = true
		*s = next
		return true, nil
	})
	if err != nil {
		if prepared {
			err = errors.Join(err, os.RemoveAll(next.LogDir))
		}
		return "", err
	}
	if err := launch(t, home, next.Round); err != nil {
		return "", t.fail(next.Round, err)
	}
	return t, nil
}

func (t task) reopenGoal(prior state) (string, error) {
	var goal strings.Builder
	for round := 1; round <= prior.round(); round++ {
		logs := t.roundDir(round)
		if err := physicalDirectory(string(logs)); err != nil {
			return "", err
		}
		var input handoff
		if err := readJSON(logs.path("worker.input.json"), &input); err != nil {
			return "", err
		}
		if input.TaskID != t.id() || input.Mode != prior.Mode || input.Round != round && (input.Round != 0 || round != 1) {
			return "", fmt.Errorf("task %s round %d input does not match its task and mode", t.id(), round)
		}
		if round == 1 {
			if strings.TrimSpace(input.Goal) == "" {
				return "", fmt.Errorf("task %s has no original goal", t.id())
			}
			goal.WriteString(input.Goal)
		} else {
			fmt.Fprintf(&goal, "\n\n第 %d 轮反馈\n%s", round, input.Feedback)
		}
	}
	latest := prior
	for round := prior.round() - 1; latest.Result == nil && round >= 1; round-- {
		latest = state{}
		if err := readJSON(t.roundStatePath(round), &latest); err != nil {
			return "", err
		}
	}
	if latest.Result != nil {
		fmt.Fprintf(&goal, "\n\n第 %d 轮交付摘要\n%s", latest.round(), latest.Result.Summary)
	}
	if prior.Reason != "" {
		fmt.Fprintf(&goal, "\n\n上一轮结束原因\n%s", prior.Reason)
	}
	return goal.String(), nil
}

func (t task) prepareReopen(prior state, job workerDispatch, h handoff) error {
	for _, dir := range []string{t.path("rounds"), filepath.Dir(t.roundStatePath(prior.round()))} {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := physicalDirectory(dir); err != nil {
			return err
		}
	}
	logs := t.roundDir(h.Round)
	if err := physicalDirectory(string(logs)); err == nil {
		// The current round is still prior. The next directory was never published.
		archive, err := os.MkdirTemp(t.path("rounds"), fmt.Sprintf(".interrupted-%d-", h.Round))
		if err != nil {
			return err
		}
		if err := os.Rename(string(logs), filepath.Join(archive, "logs")); err != nil {
			return errors.Join(err, os.Remove(archive))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Mkdir(string(logs), 0700); err != nil {
		return err
	}
	ready := false
	defer func() {
		if !ready {
			_ = os.RemoveAll(string(logs))
		}
	}()
	if err := writeJSON(logs.path("worker.input.json"), h); err != nil {
		return err
	}
	if err := writeJSON(logs.path("config.json"), job); err != nil {
		return err
	}
	prior.Round = prior.round()
	if err := writeJSON(t.roundStatePath(prior.Round), prior); err != nil {
		return err
	}
	ready = true
	return nil
}
