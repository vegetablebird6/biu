package task

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"biu/internal/fsutil"
	"biu/internal/worker"
)

// The start gate serializes source checks, claiming a successor and deletes.
func resumeSource(home string, current state, requested string) (task, state, error) {
	source, err := findTask(home, current.ResumeFrom)
	if err != nil {
		return "", state{}, fmt.Errorf("resume source: %w", err)
	}
	s, err := source.readState()
	if err != nil {
		return "", s, err
	}
	if s.TaskID != current.ResumeFrom || (s.Status != "succeeded" && s.Status != "completed") || s.RolePID != 0 {
		return "", s, fmt.Errorf("resume source %s has not succeeded", current.ResumeFrom)
	}
	if s.Mode != current.Mode {
		return "", s, fmt.Errorf("resume source %s mode is %s, requested %s", s.TaskID, s.Mode, current.Mode)
	}
	if s.WorkDir != current.WorkDir || !slices.Equal(s.Repositories, current.Repositories) {
		return "", s, fmt.Errorf("resume source %s scope differs from the requested directories", s.TaskID)
	}
	if requested != "" && s.Worker != requested {
		return "", s, fmt.Errorf("resume source %s uses worker %q, requested %q", s.TaskID, s.Worker, requested)
	}
	if !worker.ValidSessionID(s.SessionID) {
		return "", s, fmt.Errorf("resume source %s has no supported native session", s.TaskID)
	}
	logs := source.roundDir(s.round())
	if err := physicalDirectory(string(logs)); err != nil {
		return "", s, err
	}
	if successor, err := os.ReadFile(logs.path("session-successor")); err == nil {
		return "", s, fmt.Errorf("resume source %s already used by %s", s.TaskID, successor)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", s, err
	}
	return source, s, nil
}

func checkResumeCommand(source task, round int, selected worker.Definition, executable string) error {
	var prior workerDispatch
	if err := fsutil.ReadJSON(source.roundDir(round).path("config.json"), &prior); err != nil {
		return err
	}
	resumable, err := selected.SessionFor(executable)
	if err != nil || !resumable || selected.Name != prior.Worker.Name ||
		!slices.Equal(selected.Command, prior.Worker.Command) {
		return fmt.Errorf("resume source %s worker configuration has changed", source.id())
	}
	if len(prior.Argv) == 0 || prior.Argv[0] != executable {
		return fmt.Errorf("resume source %s worker executable has changed", source.id())
	}
	return nil
}
