package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"biu/internal/fsutil"
	"biu/internal/worker"
)

// Keep a managed terminal alive until the single dispatch finishes.
func (t task) waitForDispatch(round int) error {
	for {
		current, workerAlive, err := t.inspectRound(round)
		if err != nil {
			return err
		}
		if current.round() > round {
			current = state{}
			if err := fsutil.ReadJSON(t.roundStatePath(round), &current); err != nil {
				return err
			}
		} else if current.round() == round && current.ended() && workerAlive {
			// The supervisor still cleans scratch after publishing the result.
			time.Sleep(25 * time.Millisecond)
			continue
		}
		switch current.Status {
		case "succeeded", "completed":
			return nil
		case "running":
			time.Sleep(100 * time.Millisecond)
		default:
			return fmt.Errorf("task %s: %s: %s (logs %s)", current.TaskID, current.Status, current.Reason, current.LogDir)
		}
	}
}

func (t task) current() (state, error) {
	current, _, err := t.inspectRound(0)
	return current, err
}

func (t task) inspectRound(waitRound int) (state, bool, error) {
	var current state
	var workerAlive bool
	err := t.withClientState(func(s *state) (bool, error) {
		if s.Mode != "" && (!s.ended() || waitRound != 0 && s.round() == waitRound) {
			var err error
			workerAlive, err = t.workerAlive()
			if err != nil {
				return false, err
			}
			s.applyWorkerStatus(workerAlive)
		}
		current = *s
		return false, nil
	})
	return current, workerAlive, err
}

func (s *state) applyWorkerStatus(alive bool) {
	if s.ended() {
		return
	}
	if alive {
		s.Status = "running"
	} else {
		s.Status = "failed"
		s.Reason = "background worker exited before finishing"
	}
}

func (t task) status() error {
	current, err := t.current()
	if err != nil {
		return err
	}
	current.Round = current.round()
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	response := struct {
		state
		ResumeTask string `json:"resume_task,omitempty"`
	}{state: current}
	if current.TaskID == t.id() && (current.Status == "succeeded" || current.Status == "completed") && current.RolePID == 0 && worker.ValidSessionID(current.SessionID) {
		if _, err := os.Lstat(t.roundDir(current.Round).path("session-successor")); errors.Is(err, os.ErrNotExist) {
			response.ResumeTask = current.TaskID
		}
	}
	return out.Encode(response)
}

func (t task) stop() error {
	round := -1
	for {
		var stopped bool
		err := t.withClientState(func(s *state) (bool, error) {
			if round == -1 {
				round = s.round()
			} else if s.round() != round {
				return false, fmt.Errorf("task %s moved to round %d while stopping round %d", s.TaskID, s.round(), round)
			}
			if s.Status == "stopped" {
				stopped = true
				return false, nil
			}
			if s.ended() {
				if s.RolePID > 0 {
					return false, fmt.Errorf("cannot confirm task stopped: %s", s.Reason)
				}
				return false, fmt.Errorf("cannot stop a task in state %s", s.Status)
			}
			alive, err := t.workerAlive()
			if err != nil {
				return false, err
			}
			if !alive {
				if s.RolePID > 0 {
					return false, fmt.Errorf("worker is interrupted; cannot safely identify role descendants or confirm their exit (last process group %d)", s.RolePID)
				}
				s.Status = "stopped"
				stopped = true
				return true, nil
			}
			if s.Status == "stopping" {
				return false, nil
			}
			s.Status = "stopping"
			return true, nil
		})
		if err != nil {
			return err
		}
		if stopped {
			fmt.Println("stopped")
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}
