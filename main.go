package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "biu:", err)
		os.Exit(1)
	}
}

const usage = "biu [--wait] run (--readonly|--write) [--resume task-ID] | [--wait] reopen task-ID ROUND [--fresh] | complete task-ID ROUND | status/stop/delete task-ID"

func run(args []string) error {
	if len(args) == 1 && args[0] == "--help" {
		fmt.Println(usage)
		return nil
	}
	if len(args) > 0 && args[0] == "__role" {
		return runRoleHelper(args[1:])
	}
	home, err := dataHome()
	if err != nil {
		return err
	}
	if len(args) == 1 && args[0] == "router-rules" {
		return writeRouterRules(os.Stdout, home)
	}
	if len(args) == 2 && args[0] == "__worker" {
		t, err := findTask(home, args[1])
		if err != nil {
			return err
		}
		return runWorker(t, home, workerStartupPipe())
	}
	wait := len(args) > 0 && args[0] == "--wait"
	if wait {
		args = args[1:]
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "run" {
		var option, source string
		switch {
		case len(args) == 2:
			option = args[1]
		case len(args) == 4 && args[2] == "--resume":
			option, source = args[1], args[3]
		case len(args) == 4 && args[1] == "--resume":
			option, source = args[3], args[2]
		default:
			return errors.New(usage)
		}
		var mode string
		switch option {
		case "--readonly":
			mode = modeReadonly
		case "--write":
			mode = modeWrite
		default:
			return errors.New(usage)
		}
		if len(args) == 4 {
			if _, err := taskPath(home, source); err != nil {
				return err
			}
		}
		t, err := start(home, os.Stdin, mode, source)
		if err != nil {
			return err
		}
		fmt.Println(t.id())
		if wait {
			return t.waitForDispatch(1)
		}
		return nil
	}
	if args[0] == "complete" || args[0] == "reopen" {
		fresh := args[0] == "reopen" && len(args) == 4 && args[3] == "--fresh"
		if len(args) != 3 && !fresh || wait && args[0] == "complete" {
			return errors.New(usage)
		}
		round, err := parseRound(args[2])
		if err != nil {
			return err
		}
		if args[0] == "complete" {
			if err := completeTask(home, args[1], round); err != nil {
				return err
			}
			fmt.Println("completed")
			return nil
		}
		t, err := reopenTask(home, args[1], round, fresh, os.Stdin)
		if err != nil {
			return err
		}
		fmt.Println(t.id())
		if wait {
			return t.waitForDispatch(round + 1)
		}
		return nil
	}
	if wait || len(args) != 2 {
		return errors.New(usage)
	}
	switch args[0] {
	case "delete":
		if err := deleteTask(home, args[1]); err != nil {
			return err
		}
		fmt.Println("deleted")
		return nil
	case "status", "stop":
		t, err := taskPath(home, args[1])
		if err != nil {
			return err
		}
		if args[0] == "status" {
			return t.status()
		}
		return t.stop()
	default:
		return errors.New(usage)
	}
}

func dataHome() (string, error) {
	home := os.Getenv("BIU_HOME")
	if home == "" {
		return defaultDataHome()
	}
	return absoluteDirectory(home)
}

func defaultDataHome() (string, error) {
	base, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return absoluteDirectory(filepath.Join(base, ".biu"))
}

func absoluteDirectory(home string) (string, error) {
	home, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	return canonicalPath(home)
}

func canonicalPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil && runtime.GOOS == "darwin" {
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() {
			return resolved, err
		}
		// APFS can resolve differently cased spellings to the same directory.
		cmd := exec.Command("/bin/pwd", "-P")
		cmd.Dir = resolved
		out, err := cmd.Output()
		return strings.TrimSuffix(string(out), "\n"), err
	}
	if !errors.Is(err, os.ErrNotExist) || path == filepath.Dir(path) {
		return resolved, err
	}
	parent, err := canonicalPath(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}

// Windows path spellings that differ only in case are treated as conflicting.
// Authorization checks compare canonical paths directly.
func samePath(first, second string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(first, second)
	}
	return first == second
}

func taskPath(home, id string) (task, error) {
	digits, ok := strings.CutPrefix(id, "task-")
	if !ok || digits == "" || strings.ContainsFunc(digits, func(r rune) bool { return r < '0' || r > '9' }) {
		return "", fmt.Errorf("invalid task id %q", id)
	}
	return task(filepath.Join(home, "tasks", id)), nil
}

func findTask(home, id string) (task, error) {
	t, err := taskPath(home, id)
	if err != nil {
		return "", err
	}
	if err := t.checkDirectory(); err != nil {
		return "", err
	}
	return t, nil
}

func newRequestDecoder(in io.Reader) *json.Decoder {
	// Windows PowerShell may prefix a UTF-8 pipeline value with a BOM.
	const bom = "\ufeff"
	input := bufio.NewReader(in)
	if prefix, _ := input.Peek(len(bom)); string(prefix) == bom {
		_, _ = input.Discard(len(bom))
	}
	dec := json.NewDecoder(input)
	dec.DisallowUnknownFields()
	return dec
}

func readRequest(in io.Reader) (request, error) {
	var r request
	dec := newRequestDecoder(in)
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("invalid run input: %w", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return r, errors.New("invalid run input: expected exactly one JSON object")
	}
	if strings.TrimSpace(r.Goal) == "" {
		return r, errors.New("goal is required")
	}
	return r, nil
}

func loadConfig(home string) (config, error) {
	path := os.Getenv("BIU_CONFIG")
	explicit := path != ""
	if !explicit {
		path = filepath.Join(home, "config.json")
	}
	cfg, err := readUserConfig(path)
	if !explicit && errors.Is(err, os.ErrNotExist) {
		defaultHome, e := defaultDataHome()
		if e != nil {
			return cfg, e
		}
		if !samePath(defaultHome, home) {
			cfg, err = readUserConfig(filepath.Join(defaultHome, "config.json"))
		}
	}
	if err == nil && (cfg.TimeoutSeconds < 0 || cfg.TimeoutSeconds > 7*24*3600) {
		err = errors.New("timeout_seconds must be within 0..604800")
	}
	return cfg, err
}

func readUserConfig(path string) (config, error) {
	var cfg config
	file, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer file.Close()
	dec := json.NewDecoder(file)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		switch err.Error() {
		case `json: unknown field "session"`, `json: unknown field "write_session"`, `json: unknown field "resume"`:
			return cfg, fmt.Errorf("read %s: %w; remove session, write_session, or resume from the configuration. Set supports_resume to true only for a compatible Worker command", path, err)
		}
		return cfg, fmt.Errorf("read %s: %w", path, err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return cfg, fmt.Errorf("read %s: expected exactly one JSON object", path)
	}
	return cfg, nil
}

func resolveCommand(argv []string, project string) ([]string, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return nil, errors.New("worker command is missing in config")
	}
	argv = append([]string(nil), argv...)
	program := argv[0]
	if runtime.GOOS == "windows" {
		if filepath.VolumeName(program) != "" && !filepath.IsAbs(program) {
			return nil, fmt.Errorf("Windows worker command must not use a drive-relative path: %s", program)
		}
		switch strings.ToLower(filepath.Ext(program)) {
		case ".exe":
		case ".cmd", ".bat":
			return nil, fmt.Errorf("Windows worker command requires a native .exe: %s", program)
		default:
			program += ".exe"
		}
	}
	hasSeparator := strings.ContainsRune(program, os.PathSeparator) || runtime.GOOS == "windows" && strings.ContainsRune(program, '/')
	if hasSeparator && !filepath.IsAbs(program) {
		program = filepath.Join(project, program)
	}
	path, err := exec.LookPath(program)
	if err != nil {
		return nil, err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	argv[0], err = canonicalPath(path)
	if err == nil && runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(argv[0]), ".exe") {
		return nil, fmt.Errorf("Windows worker command requires a native .exe: %s", argv[0])
	}
	return argv, err
}

func start(home string, in io.Reader, mode, source string) (task, error) {
	r, err := readRequest(in)
	if err != nil {
		return "", err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	cwd, err = canonicalPath(cwd)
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
	cfg, s.Worker, err = cfg.forTask(r.Worker)
	if err != nil {
		return "", err
	}
	selected := cfg.Workers[0]
	cmd := selected.commandFor(mode)
	// Relative command paths are anchored at the caller's directory.
	argv, err := resolveCommand(cmd, cwd)
	if err != nil {
		return "", fmt.Errorf("resolve worker %q: %w", s.Worker, err)
	}
	if _, err := selected.sessionFor(argv[0]); err != nil {
		return "", fmt.Errorf("worker %q: %w", s.Worker, err)
	}
	if previous != "" {
		if err := checkResumeCommand(previous, prior.round(), selected, argv[0]); err != nil {
			return "", err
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
	if err := writeJSON(t.path("worker.input.json"), h); err != nil {
		return "", err
	}
	if err := writeJSON(t.path("config.json"), dispatch); err != nil {
		return "", err
	}
	if err := writeJSON(t.path("state.json"), s); err != nil {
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
		path, err := canonicalPath(repo)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		root, err := worktreeRoot(path)
		if err != nil {
			return nil, err
		}
		key := path
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if !info.IsDir() || seen[key] || within(home, path) || within(root, home) {
			return nil, fmt.Errorf("invalid or duplicate repository %s", repo)
		}
		seen[key] = true
		resolved = append(resolved, path)
	}
	if mode == modeWrite && (len(resolved) != 1 || resolved[0] != cwd) {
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
	configureWorkerLaunch(cmd, log, writer)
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
	return startupError(ack, fmt.Sprintf("worker exited before accepting the task; see %s", logPath))
}

func startupError(ack []byte, noAck string) error {
	if string(ack) == "ok" {
		return nil
	}
	if len(ack) > 0 {
		return errors.New(string(ack))
	}
	return errors.New(noAck)
}

// Keep a managed terminal alive until the single dispatch finishes.
func (t task) waitForDispatch(round int) error {
	for {
		current, workerAlive, err := t.inspectRound(round)
		if err != nil {
			return err
		}
		if current.round() > round {
			current = state{}
			if err := readJSON(t.roundStatePath(round), &current); err != nil {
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
			if !s.ended() {
				if !workerAlive {
					s.Status = "failed"
					s.Reason = "background worker exited before finishing"
				} else {
					s.Status = "running"
				}
			}
		}
		current = *s
		return false, nil
	})
	return current, workerAlive, err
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
	if current.TaskID == t.id() && (current.Status == "succeeded" || current.Status == "completed") && current.RolePID == 0 && validCodexSessionID(current.SessionID) {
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
