package task

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"biu/internal/fsutil"
	"biu/internal/process"
	"biu/internal/worker"
)

var errStopping = errors.New("task is stopping")

type workerDispatch struct {
	Worker         worker.Definition `json:"worker"`
	Argv           []string          `json:"argv"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty"`
	ResumeID       string            `json:"resume_id,omitempty"`
}

type roleOutput struct {
	raw       []byte
	sessionID string
}

func workerInstructions(mode string, resume bool) string {
	text := "你是本轮 Worker。只按本轮授权完成 goal 中的实际工作，不得自行扩大授权、调用 biu 派工或替 Router 作最终交付决定。"
	if mode == worker.ModeReadonly {
		text += "只在 repositories 列出的目录内取证，以第一项作为工作目录。不得写入仓库或改动 Git 状态。"
	} else {
		text += "只在当前开发目录修改并自测，保留已有无关改动。在 evidence 中列出本轮实际改动的全部文件及可定位的改动依据，无改动时明确说明，并区分用户已有改动。"
	}
	if resume {
		text += "本轮完整要求优先于先前会话中的要求，先前授权不会扩展本轮权限。"
	}
	return text + "最终只输出 JSON。summary 为非空结论，evidence 为非空字符串数组，列出可定位的文件与观察，或实际执行的命令与结果。区分实测和推断，在可选的 untested 字符串数组中写清未测项。"
}

func runWorker(t task, home string, ack *os.File) error {
	if ack == nil {
		return errors.New("worker startup pipe is missing")
	}
	defer ack.Close()
	if info, err := ack.Stat(); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		return errors.New("worker startup pipe is missing")
	}
	if err := process.ProtectStartupPipe(ack); err != nil {
		fmt.Fprint(ack, err)
		return err
	}
	workerLock, err := lock(t.path("worker.lock"), lockNonblocking)
	if err != nil {
		fmt.Fprint(ack, err)
		return err
	}
	defer workerLock.Close()

	var h handoff
	var job workerDispatch
	s, err := t.readState()
	if err != nil {
		fmt.Fprint(ack, err)
		return err
	}
	if s.Status != "running" || s.Mode == "" || s.RolePID != 0 {
		err := fmt.Errorf("cannot launch task %s in state %s", s.TaskID, s.Status)
		fmt.Fprint(ack, err)
		return err
	}
	logs := t.roundDir(s.round())
	err = fsutil.ReadJSON(logs.path("worker.input.json"), &h)
	if err == nil && (h.TaskID != t.id() || h.Mode != s.Mode || h.Round != s.round() && (h.Round != 0 || s.round() != 1) ||
		h.ResumeFrom != s.ResumeFrom || h.ResumeRound != s.ResumeRound || !slices.Equal(h.Repositories, s.Repositories)) {
		err = fmt.Errorf("task %s round %d does not match its Worker input", t.id(), s.round())
	}
	if err == nil {
		err = fsutil.ReadJSON(logs.path("config.json"), &job)
	}
	if err == nil {
		err = t.dispatch(job, s, h, home, ack)
	}
	if err != nil {
		fmt.Fprint(ack, err)
		return t.fail(s.round(), err)
	}
	return nil
}

func (t task) fail(round int, cause error) error {
	err := t.withState(func(s *state) (bool, error) {
		if s.round() != round || s.ended() {
			return false, nil
		}
		if s.RolePID == 0 && (s.Status == "stopping" || errors.Is(cause, errStopping)) {
			s.Status, s.Reason = "stopped", ""
		} else {
			s.Status, s.Reason = "failed", cause.Error()
		}
		return true, nil
	})
	return fmt.Errorf("task %s: %w (logs %s)", t.id(), errors.Join(cause, err), t.roundDir(round))
}

func (t task) dispatch(job workerDispatch, s state, h handoff, home string, ack *os.File) error {
	if len(job.Argv) == 0 || job.Worker.Name != s.Worker {
		return fmt.Errorf("task config must contain the selected worker %q", s.Worker)
	}
	argv := job.Argv
	isDSH := job.Worker.IsDSH()
	resumable, err := job.Worker.SessionFor(argv[0])
	if err != nil {
		return err
	}
	if job.ResumeID != "" && (!resumable || !job.Worker.ValidSessionID(job.ResumeID)) {
		return errors.New("resume session does not match the selected Worker protocol")
	}
	logs := t.roundDir(s.round())
	record := map[string]any{
		"argv": argv, "cwd": s.WorkDir, "mode": s.Mode, "worker": s.Worker,
		"repositories": s.Repositories, "session_mode": "one-shot",
	}
	if s.ResumeFrom != "" {
		record["resume_from"] = s.ResumeFrom
		record["resume_from_round"] = s.ResumeRound
	}
	record["round"] = s.round()
	commandFile := logs.path("worker.command.json")
	if err := fsutil.WriteJSON(commandFile, record); err != nil {
		return err
	}
	current, err := filepath.EvalSymlinks(s.WorkDir)
	if err != nil {
		return fmt.Errorf("resolve work directory: %w", err)
	}
	if current != s.WorkDir {
		return fmt.Errorf("work directory changed: %s now resolves to %s", s.WorkDir, current)
	}
	scratch, err := workerScratch(home)
	if err != nil {
		return fmt.Errorf("prepare worker temporary directory: %w", err)
	}
	defer os.RemoveAll(scratch)
	record["scratch_dir"] = scratch

	var session *worker.Turn
	if resumable {
		session = &worker.Turn{
			ResumeID: job.ResumeID,
			Events:   logs.path("worker.events.jsonl"),
			DSH:      isDSH,
		}
		if !session.DSH {
			session.LastMessage = filepath.Join(scratch, "codex-last-message")
		}
		record["session_mode"] = "fresh"
		if job.ResumeID != "" {
			record["session_mode"] = "resume"
			record["requested_session_id"] = job.ResumeID
		}
	}
	var roleEnv, unsetEnv []string
	if s.Mode == worker.ModeReadonly {
		plan, err := job.Worker.ProtectReadOnly(argv, s.Repositories, scratch, session)
		if err != nil {
			return fmt.Errorf("protect read-only repositories: %w (command %s)", err, commandFile)
		}
		argv = plan.Argv
		roleEnv, unsetEnv = plan.Env, plan.UnsetEnv
		if plan.Trae {
			h.Instructions += "如果 goal 给出具体文件，第一步用 TRAE 内置 Read 打开它的完整绝对路径。若只给了相对路径，从 repositories 中对应的目录解析。Glob 无匹配不能证明文件不存在。无法读取目标时，在 summary 或 untested 写清已尝试的路径和证据缺口，不向相邻项目猜测。"
			if err := fsutil.WriteJSON(logs.path("worker.input.json"), h); err != nil {
				return err
			}
		}
		record["read_only_guard"] = plan.Guard
	} else {
		if isDSH {
			roleEnv, err = worker.DSHWriteEnvironment(argv, s.Repositories)
			if err != nil {
				return err
			}
		}
		if session != nil {
			argv = session.Command(argv)
		}
	}
	record["launch_argv"] = argv
	if err := fsutil.WriteJSON(commandFile, record); err != nil {
		return err
	}
	output, err := t.runRole(argv, s.WorkDir, scratch, logs, h, ack, job.TimeoutSeconds, session, roleEnv, unsetEnv)
	if err != nil {
		return err
	}
	result, err := worker.ParseResult(output.raw)
	if err != nil {
		return err
	}
	return t.withState(func(s *state) (bool, error) {
		if s.Status == "stopping" {
			s.Status = "stopped"
		} else {
			s.Status, s.SessionID, s.Result = "succeeded", output.sessionID, &result
		}
		return true, nil
	})
}

func workerScratch(home string) (string, error) {
	dir := filepath.Join(home, "tmp")
	resolved, err := fsutil.Canonical(dir)
	if err != nil {
		return "", err
	}
	if resolved != dir {
		return "", fmt.Errorf("%s resolves to %s", dir, resolved)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return os.MkdirTemp(dir, "worker-")
}

func (t task) runRole(argv []string, cwd, scratch string, logs task, h handoff, ack *os.File, timeout int, session *worker.Turn, roleEnv, unsetEnv []string) (roleOutput, error) {
	input, err := os.ReadFile(logs.path("worker.input.json"))
	if err != nil {
		return roleOutput{}, err
	}
	stdoutPath := logs.path("worker.stdout.json")
	streamPath := stdoutPath
	if session != nil {
		streamPath = session.Events
	}
	stdout, err := os.OpenFile(streamPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return roleOutput{}, err
	}
	defer func() {
		if stdout != nil {
			stdout.Close()
		}
	}()
	stderrPath := logs.path("worker.stderr.log")
	stderr, err := os.OpenFile(stderrPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return roleOutput{}, err
	}
	defer stderr.Close()

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = append(cmd.Environ(), "TMPDIR="+scratch)
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "TEMP="+scratch, "TMP="+scratch)
	}
	if len(unsetEnv) != 0 {
		cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
			name, _, _ := strings.Cut(entry, "=")
			if runtime.GOOS == "windows" {
				return slices.ContainsFunc(unsetEnv, func(key string) bool { return strings.EqualFold(name, key) })
			}
			return slices.Contains(unsetEnv, name)
		})
	}
	cmd.Env = append(cmd.Env, roleEnv...)
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = time.Second

	var started *exec.Cmd
	var processes process.Role
	var startupErr error
	err = t.withState(func(s *state) (bool, error) {
		if s.Status != "running" || s.RolePID != 0 {
			return false, errStopping
		}
		if h.ResumeFrom != "" {
			// The launcher holds start.lock until it receives acknowledgement.
			source := task(filepath.Join(filepath.Dir(string(t)), h.ResumeFrom))
			path := source.roundDir(h.ResumeRound).path("session-successor")
			if err := fsutil.WriteAtomic(path, []byte(h.TaskID)); err != nil {
				return false, fmt.Errorf("record session successor: %w", err)
			}
		}
		started, processes, startupErr = process.StartRole(cmd)
		if startupErr != nil {
			startupErr = fmt.Errorf("start worker: %w", startupErr)
		}
		if started == nil {
			return false, startupErr
		}
		s.RolePID = started.Process.Pid
		return true, nil
	})
	exitPath := logs.path("worker.exit.json")
	if started == nil {
		return roleOutput{}, errors.Join(err, fsutil.WriteJSON(exitPath, map[string]any{"exit_code": -1, "error": err.Error()}))
	}
	cmd = started
	defer processes.Close()
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	if launchErr := errors.Join(err, startupErr); launchErr != nil {
		stopErr := processes.Terminate()
		if stopErr == nil {
			<-wait
			if startupErr != nil {
				stopErr = t.clearRolePID()
			}
		} else {
			_ = cmd.Process.Kill()
		}
		launchErr = errors.Join(launchErr, stopErr)
		return roleOutput{}, errors.Join(launchErr, fsutil.WriteJSON(exitPath, map[string]any{"exit_code": -1, "error": launchErr.Error()}))
	}

	fmt.Fprint(ack, "ok")
	ack.Close()
	if timeout == 0 {
		timeout = 1800
	}
	roleErr, groupErr := t.waitRole(wait, processes, time.Duration(timeout)*time.Second)
	exitRecord := map[string]any{"pid": cmd.Process.Pid}
	if groupErr != nil {
		_ = cmd.Process.Kill()
		err := errors.Join(roleErr, groupErr)
		exitRecord["error"] = err.Error()
		return roleOutput{}, errors.Join(err, fsutil.WriteJSON(exitPath, exitRecord))
	}
	exitCode := -1
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}
	exitRecord["exit_code"] = exitCode
	clearErr := t.clearRolePID()
	// Windows cannot replace the one-shot output while the writer is open.
	closeErr := stdout.Close()
	stdout = nil
	var output roleOutput
	var readErr error
	if session == nil {
		output.raw, readErr = os.ReadFile(stdoutPath)
	} else {
		output.raw, output.sessionID, readErr = session.Collect(roleErr == nil, stdoutPath, exitRecord)
	}
	if err := errors.Join(roleErr, closeErr, readErr); err != nil {
		exitRecord["error"] = err.Error()
		roleErr = fmt.Errorf("worker: %w; see %s", err, stderrPath)
	}
	logErr := fsutil.WriteJSON(exitPath, exitRecord)
	if err := errors.Join(roleErr, clearErr, logErr); err != nil {
		return roleOutput{}, err
	}
	if payload := worker.FencedJSON(output.raw); payload != nil {
		if err := fsutil.WriteAtomic(logs.path("worker.stdout.log"), output.raw); err != nil {
			return roleOutput{}, err
		}
		if err := fsutil.WriteAtomic(stdoutPath, payload); err != nil {
			return roleOutput{}, err
		}
		output.raw = payload
	}
	return output, nil
}

func (t task) clearRolePID() error {
	return t.withState(func(s *state) (bool, error) {
		s.RolePID = 0
		return true, nil
	})
}

func (t task) waitRole(wait <-chan error, processes process.Role, timeout time.Duration) (error, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(35 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.C:
			err := processes.Terminate()
			if err == nil {
				<-wait
			}
			return fmt.Errorf("worker timed out after %s", timeout), err
		case err := <-wait:
			return err, processes.Terminate()
		case <-ticker.C:
			s, stateErr := t.readState()
			if stateErr == nil && s.Status != "stopping" {
				if stateErr = processes.Check(); stateErr == nil {
					continue
				}
			}
			groupErr := processes.Terminate()
			if groupErr != nil {
				return stateErr, groupErr
			}
			<-wait
			if stateErr == nil {
				stateErr = errStopping
			}
			return stateErr, nil
		}
	}
}
