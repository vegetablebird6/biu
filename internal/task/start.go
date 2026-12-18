package task

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"biu/internal/fsutil"
	"biu/internal/process"
	"biu/internal/worker"
)

func start(home string, in io.Reader, mode, source string) (task, error) {
	r, err := readRequest(in)
	if err != nil {
		return "", err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	cwd, err = fsutil.Canonical(cwd)
	if err != nil {
		return "", err
	}
	r.Repositories, err = repositoryScope(home, cwd, mode, r.Repositories)
	if err != nil {
		return "", err
	}
	taskDir := filepath.Join(home, "tasks")
	if err := os.MkdirAll(taskDir, 0700); err != nil {
		return "", err
	}
	if err := physicalDirectory(taskDir); err != nil {
		return "", err
	}
	gate, err := lock(filepath.Join(home, "start.lock"), 0)
	if err != nil {
		return "", err
	}
	defer gate.Close()

	s := state{Round: 1, Status: "running", Mode: mode, WorkDir: r.Repositories[0], Repositories: r.Repositories, ResumeFrom: source}
	cfg, err := loadConfig(home)
	if err != nil {
		return "", err
	}
	var previous task
	var prior state
	if source != "" {
		previous, prior, err = resumeSource(home, s, r.Worker)
		if err != nil {
			return "", err
		}
		r.Worker = prior.Worker
		s.ResumeRound = prior.round()
	}
	cfg, s.Worker, err = cfg.ForTask(r.Worker, mode)
	if err != nil {
		return "", err
	}
	selected := cfg.Workers[0]
	cmd := selected.CommandFor(mode)
	// Relative command paths are anchored at the caller's directory.
	argv, err := worker.ResolveCommand(cmd, cwd)
	if err != nil {
		return "", fmt.Errorf("resolve worker %q: %w", s.Worker, err)
	}
	if _, err := selected.SessionFor(argv[0]); err != nil {
		return "", fmt.Errorf("worker %q: %w", s.Worker, err)
	}
	if previous != "" {
		if err := checkResumeCommand(previous, prior.round(), selected, argv[0]); err != nil {
			return "", err
		}
		if !selected.ValidSessionID(prior.SessionID) {
			return "", fmt.Errorf("resume source %s session does not match the selected Worker protocol", prior.TaskID)
		}
	}
	if err := checkActiveScopes(home, s); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(taskDir, "task-")
	if err != nil {
		return "", err
	}
	var recorded bool
	defer func() {
		if !recorded {
			_ = os.RemoveAll(dir)
		}
	}()
	t := task(dir)
	s.TaskID, s.LogDir = t.id(), dir
	dispatch := workerDispatch{Worker: selected, Argv: argv, TimeoutSeconds: cfg.TimeoutSeconds, ResumeID: prior.SessionID}
	h := handoff{request: r, TaskID: s.TaskID, Round: s.Round, Mode: mode, ResumeFrom: source, ResumeRound: s.ResumeRound, Instructions: workerInstructions(mode, source != "")}
	h.Worker = s.Worker
	if err := fsutil.WriteJSON(t.path("worker.input.json"), h); err != nil {
		return "", err
	}
	if err := fsutil.WriteJSON(t.path("config.json"), dispatch); err != nil {
		return "", err
	}
	if err := fsutil.WriteJSON(t.path("state.json"), s); err != nil {
		return "", err
	}
	recorded = true
	if err := launch(t, home, s.Round); err != nil {
		return "", t.fail(s.Round, err)
	}
	return t, nil
}

func repositoryScope(home, cwd, mode string, repositories []string) ([]string, error) {
	if repositories == nil {
		repositories = []string{cwd}
	} else if len(repositories) == 0 {
		return nil, errors.New("repositories must contain at least one directory")
	}
	resolved := make([]string, 0, len(repositories))
	seen := make(map[string]bool)
	for _, repo := range repositories {
		if strings.TrimSpace(repo) == "" {
			return nil, errors.New("repositories must contain valid directories")
		}
		if !filepath.IsAbs(repo) {
			repo = filepath.Join(cwd, repo)
		}
		path, err := fsutil.Canonical(repo)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		root, err := fsutil.WorktreeRoot(path)
		if err != nil {
			return nil, err
		}
		key := path
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if !info.IsDir() || seen[key] || fsutil.Within(home, path) || fsutil.Within(root, home) {
			return nil, fmt.Errorf("invalid or duplicate repository %s", repo)
		}
		seen[key] = true
		resolved = append(resolved, path)
	}
	if mode == worker.ModeWrite && (len(resolved) != 1 || resolved[0] != cwd) {
		return nil, errors.New("write repositories must contain only the current directory")
	}
	return resolved, nil
}

func launch(t task, home string, round int) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	logPath := t.roundDir(round).path("worker.log")
	log, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	cmd := exec.Command(exe, "__worker", t.id())
	cmd.Env = append(cmd.Environ(), "BIU_HOME="+home)
	process.ConfigureWorkerLaunch(cmd, log, writer)
	err = cmd.Start()
	writer.Close()
	if err != nil {
		return err
	}
	defer cmd.Process.Release()
	ack, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	return process.StartupError(ack, fmt.Sprintf("worker exited before accepting the task; see %s", logPath))
}
