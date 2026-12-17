package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const initialGoal = `{"goal":"make answer.txt correct and test it"}`
const workerDelivery = `{"summary":"wrote answer.txt","evidence":["read back expected contents"],"untested":[]}`

var testTaskID = regexp.MustCompile("^task-[0-9]+$")

func TestRun(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "biu")
	build := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}

	t.Run("installed router skill", func(t *testing.T) { testRouterEntrypoint(t, binary) })
	t.Run("worktree slots isolate active tasks", func(t *testing.T) { testWorktreeSlots(t, binary) })
	t.Run("readonly reads selected worktrees under write protection", func(t *testing.T) { testReadonlyHandoff(t, binary) })
	t.Run("readonly failure is recorded without retry", func(t *testing.T) { testReadonlyFailure(t, binary) })
	t.Run("readonly prevents overlapping writes", func(t *testing.T) { testReadonlyWriteConflict(t, binary) })
	t.Run("fenced delivery preserves raw output", func(t *testing.T) { testFencedWorkerOutput(t, binary) })
	t.Run("native sessions remain separate for implementation and review", func(t *testing.T) { testCodexSeparateSessions(t, binary) })
	t.Run("native Codex readonly protection", func(t *testing.T) { testCodexNativeReadonly(t, binary) })
	t.Run("native session failures are not retried", func(t *testing.T) { testCodexSessionFailure(t, binary) })
	t.Run("incompatible resume sources are rejected", func(t *testing.T) { testResumeRejections(t, binary) })
	t.Run("native resume source is claimed once", func(t *testing.T) { testConcurrentResume(t, binary) })
	t.Run("ended task evidence remains readable by ID", func(t *testing.T) { testArchivedEvidence(t, binary) })
	t.Run("delete only removes ended task records", func(t *testing.T) { testDeleteTask(t, binary) })
	t.Run("delete accepts an interrupted task with no Worker or process group", func(t *testing.T) { testDeleteInterruptedTask(t, binary) })
	t.Run("delete serializes with dispatch and status", func(t *testing.T) { testDeleteConcurrent(t, binary) })
	t.Run("delete rejects aliased paths and can resume log removal", func(t *testing.T) { testDeletePaths(t, binary) })
	t.Run("wait cleans detached descendants after a launcher exits", func(t *testing.T) { testReparentedRole(t, binary) })

	t.Run("data directory must stay outside selected directories", func(t *testing.T) {
		f := newFixture(t, binary, "pass")
		data := filepath.Join(f.project, ".biu")
		t.Setenv("BIU_HOME", data)
		f.reject(initialGoal, "repository", "run", "--write")
		f.reject(initialGoal, "repository", "run", "--readonly")
		assertAbsent(t, data)
	})
	t.Run("symlinked tasks directory cannot put logs in the worktree", func(t *testing.T) {
		f := newFixture(t, binary, "pass")
		logs := filepath.Join(f.project, "logs")
		if err := os.Mkdir(logs, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(logs, filepath.Join(f.home, "tasks")); err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{"--readonly", "--write"} {
			f.reject(initialGoal, "noncanonical directory", "--wait", "run", mode)
		}
		entries, err := os.ReadDir(logs)
		if err != nil || len(entries) != 0 {
			t.Fatalf("rejected dispatch wrote to the worktree logs directory: %v, %v", entries, err)
		}
		assertAbsent(t, filepath.Join(f.project, "answer.txt"))
	})

	t.Run("reject invalid commands and handoffs before launching", func(t *testing.T) {
		f := newFixture(t, binary, "pass")
		for _, args := range [][]string{
			{"run"},
			{"run", "--readonly", "--write"},
			{"run", "--write", "--write"},
			{"run", "--write", "--resume"},
			{"run", "--write", "--resume", "../task-7"},
			{"run", "--write", "--resume", "task-old"},
			{"run", "--write", "--resume", "task-7", "--resume", "task-8"},
			{"run", "--write", "task-7"},
			{"design"}, {"start"}, {"update"}, {"review"}, {"implement"}, {"repair"},
		} {
			f.reject(initialGoal, "", args...)
		}
		for _, raw := range []string{
			"", "null", "[]", "{", "{}", `{"goal":" "}`, `{"goal":42}`, initialGoal + "{}",
			`{"goal":"check","parent_task":"task-7"}`, `{"goal":"check","criteria":[]}`,
			`{"goal":"check","worker":"missing"}`, `{"goal":"check","repositories":"."}`,
			`{"goal":"check","repositories":["not-present"]}`, `{"goal":"check","repositories":[".","./"]}`,
		} {
			f.reject(raw, "", "run", "--readonly")
		}
		extra := fmt.Sprintf(`{"goal":"write","repositories":[%q]}`, f.control)
		f.reject(extra, "current directory", "run", "--write")
		if got := f.taskIDs(); len(got) != 0 {
			t.Fatalf("invalid requests created tasks: %v", got)
		}
	})

	t.Run("write finishes and records evidence without a review call", func(t *testing.T) {
		f := newFixture(t, binary, "pass")
		id := f.command(initialGoal, "--wait", "run", "--write")
		s := f.state(id)
		if s.TaskID != id || s.Mode != "write" || s.Status != "succeeded" || s.Worker != "test" ||
			s.WorkDir != f.project || !slices.Equal(s.Repositories, []string{f.project}) ||
			s.ResumeFrom != "" || s.SessionID != "" || s.Result == nil ||
			s.Result.Summary != "wrote answer.txt" || !slices.Equal(s.Result.Evidence, []string{"read back expected contents"}) {
			t.Fatalf("unexpected status: %+v", s)
		}
		input := f.input(s)
		if input.TaskID != id || input.Mode != "write" || input.Goal != "make answer.txt correct and test it" ||
			input.Worker != "test" || input.Instructions == "" || !slices.Equal(input.Repositories, []string{f.project}) ||
			input.ResumeFrom != "" {
			t.Fatalf("unexpected Worker input: %+v", input)
		}
		assertInstructions(t, input, "当前开发目录", "修改并自测")
		assertFile(t, filepath.Join(f.project, "answer.txt"), "fixed")
		assertFile(t, filepath.Join(s.LogDir, "worker.stdout.json"), workerDelivery+"\n")
		assertFile(t, filepath.Join(s.LogDir, "worker.stderr.log"), "tested answer.txt\n")
		var exit workerExit
		if err := readJSON(filepath.Join(s.LogDir, "worker.exit.json"), &exit); err != nil || exit.Code == nil || *exit.Code != 0 {
			t.Fatalf("missing successful exit: %+v, %v", exit, err)
		}
		if got := f.taskIDs(); !slices.Equal(got, []string{id}) {
			t.Fatalf("unexpected additional tasks: %v", got)
		}
	})

	t.Run("explicit Worker selection overrides the default", func(t *testing.T) {
		f := newFixture(t, binary, "pass")
		path := filepath.Join(f.home, "config.json")
		var cfg config
		if err := readJSON(path, &cfg); err != nil {
			t.Fatal(err)
		}
		cfg.Workers = append(cfg.Workers, workerConfig{Name: "broken", Command: []string{"/usr/bin/false"}})
		cfg.DefaultWorker = "broken"
		if err := writeJSON(path, cfg); err != nil {
			t.Fatal(err)
		}
		id := f.command(`{"goal":"make a file","worker":"test"}`, "--wait", "run", "--write")
		if s := f.state(id); s.Worker != "test" || s.Status != "succeeded" || f.input(s).Worker != "test" {
			t.Fatal(s)
		}
		f.reject(initialGoal, "exit status 1", "--wait", "run", "--write")
		if len(f.taskIDs()) != 2 {
			t.Fatalf("default Worker failure spawned additional tasks: %v", f.taskIDs())
		}
	})

	t.Run("invalid delivery fails even after exit zero", func(t *testing.T) {
		for _, raw := range []string{
			"{}", `{"summary":"answer","evidence":[]}`, `{"summary":"answer","evidence":["x"," "]}`,
			`{"summary":"answer","evidence":"x"}`, `{"summary":" ","evidence":["x"]}`,
			`{"summary":"answer","evidence":["x"],"untested":[true]}`, workerDelivery + "\n{}",
		} {
			t.Run(raw, func(t *testing.T) {
				f := newFixture(t, binary, "pass")
				f.setConfig([]string{"/bin/sh", "-c", `printf '%s' "$1"`, "fixture", raw}, 0)
				f.reject(initialGoal, "", "--wait", "run", "--write")
				s := f.onlyTask()
				if s.Status != "failed" || s.Result != nil || s.Reason == "" {
					t.Fatal(s)
				}
				var exit workerExit
				if err := readJSON(filepath.Join(s.LogDir, "worker.exit.json"), &exit); err != nil || exit.Code == nil || *exit.Code != 0 {
					t.Fatalf("expected process exit zero to be logged: %+v, %v", exit, err)
				}
			})
		}
	})

	t.Run("startup failure is recorded without retry", func(t *testing.T) {
		f := newFixture(t, binary, "pass")
		program := filepath.Join(f.control, "bad-interpreter")
		if err := os.WriteFile(program, []byte("#!/nonexistent/biu-test-fixture\n"), 0700); err != nil {
			t.Fatal(err)
		}
		f.setConfig([]string{program}, 0)
		f.reject(initialGoal, "", "--wait", "run", "--write")
		s := f.onlyTask()
		if s.Status != "failed" || s.Reason == "" {
			t.Fatal(s)
		}
	})

	t.Run("timeout stops one invocation", func(t *testing.T) {
		f := newFixture(t, binary, "pass")
		f.setConfig([]string{"/bin/sh", "-c", "echo started >&2; exec /bin/sleep 20"}, 1)
		id := f.start(initialGoal, "--write")
		s := f.waitFor(id, "failed")
		if !strings.Contains(s.Reason, "timed out") {
			t.Fatal(s)
		}
		assertFile(t, filepath.Join(s.LogDir, "worker.stderr.log"), "started\n")
		if want := f.taskIDs(); !slices.Equal(want, []string{id}) {
			t.Fatalf("timeout created additional tasks: %v", want)
		}
	})

	t.Run("stop before background Worker claims task", func(t *testing.T) {
		f := newFixture(t, binary, "pass")
		const id = "task-123"
		dir := f.dir(id)
		if err := os.MkdirAll(string(dir), 0700); err != nil {
			t.Fatal(err)
		}
		if err := writeJSON(dir.path("state.json"), state{TaskID: id, Status: "stopped"}); err != nil {
			t.Fatal(err)
		}
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer read.Close()
		cmd := exec.Command(binary, "__worker", id)
		cmd.ExtraFiles = []*os.File{write}
		if err := cmd.Start(); err != nil {
			write.Close()
			t.Fatal(err)
		}
		write.Close()
		ack, _ := io.ReadAll(read)
		if err := cmd.Wait(); err == nil || len(ack) == 0 {
			t.Fatalf("ack %s, error %v", ack, err)
		}
		if f.state(id).Status != "stopped" {
			t.Fatal("stop was overwritten")
		}
	})

	t.Run("stop waits for detached descendants and keeps work", func(t *testing.T) {
		f := newFixture(t, binary, "stop")
		id := f.start(initialGoal, "--write")
		pidPath := filepath.Join(f.project, "child.pid")
		f.wait(id, func(s taskStatus) bool {
			raw, _ := os.ReadFile(pidPath)
			return s.Status == "running" && len(bytes.TrimSpace(raw)) > 0
		})
		var running state
		if err := readJSON(f.dir(id).path("state.json"), &running); err != nil || running.RolePID == 0 {
			t.Fatalf("missing Worker process: %+v, %v", running, err)
		}
		raw, err := os.ReadFile(pidPath)
		if err != nil {
			t.Fatal(err)
		}
		child, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil {
			t.Fatal(err)
		}
		before, err := readProcess(child)
		if err != nil || !before.live || before.group == running.RolePID || before.session != child {
			t.Fatalf("test child was not running in its own session: %+v, %v", before, err)
		}
		if stopped := f.command("", "stop", id); stopped != "stopped" {
			t.Fatalf("stop returned %q", stopped)
		}
		if role, err := readProcess(running.RolePID); err != nil || role.live {
			t.Fatalf("role process after stop: %+v, %v", role, err)
		}
		after, err := readProcess(child)
		if err != nil || (after.live && after.identity == before.identity) {
			t.Fatalf("detached child after stop: %+v, %v", after, err)
		}
		if after := f.state(id); after.Status != "stopped" || after.SessionID != "" {
			t.Fatalf("unexpected state after stop: %+v", after)
		}
		assertFile(t, pidPath, string(raw))
	})
}

type fixture struct {
	t       *testing.T
	binary  string
	home    string
	project string
	control string
}

type workerInput struct {
	TaskID       string `json:"task_id"`
	Mode         string
	Goal         string
	Instructions string
	Repositories []string
	Worker       string
	ResumeFrom   string `json:"resume_from"`
}

type taskStatus struct {
	TaskID       string `json:"task_id"`
	Status       string
	Mode         string
	Worker       string
	WorkDir      string `json:"work_dir"`
	Repositories []string
	LogDir       string `json:"log_dir"`
	ResumeFrom   string `json:"resume_from"`
	SessionID    string `json:"session_id"`
	Reason       string
	Result       *struct {
		Summary            string
		Evidence, Untested []string
	}
}

type workerExit struct {
	PID       int
	Code      *int   `json:"exit_code"`
	SessionID string `json:"session_id"`
	Usage     codexUsage
}

func newFixture(t *testing.T, binary, mode string) fixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{t, binary, filepath.Join(root, "data"), filepath.Join(root, "project"), filepath.Join(root, "control")}
	for _, dir := range []string{f.home, f.project, f.control} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("BIU_HOME", f.home)
	t.Setenv("BIU_CONFIG", "")
	f.configure(mode)
	return f
}

func (f fixture) configure(mode string) {
	f.t.Helper()
	program, err := os.Executable()
	if err != nil {
		f.t.Fatal(err)
	}
	f.setConfig([]string{program, "-test.run=^TestRoleHelper$", "--", mode, f.control}, 0)
}

func (f fixture) setConfig(argv []string, timeout int) {
	f.t.Helper()
	cfg := config{DefaultWorker: "test", Workers: []workerConfig{{Name: "test", Command: argv}}, TimeoutSeconds: timeout}
	if err := writeJSON(filepath.Join(f.home, "config.json"), cfg); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) command(input string, args ...string) string {
	f.t.Helper()
	output, err := f.run(input, args...)
	if err != nil {
		f.t.Fatalf("%v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(output)
}

func (f fixture) reject(input, reason string, args ...string) {
	f.t.Helper()
	output, err := f.run(input, args...)
	if err == nil || !strings.Contains(output, reason) {
		if id := strings.TrimSpace(output); err == nil && testTaskID.MatchString(id) {
			f.cleanupTask(id)
		}
		f.t.Fatalf("expected %v to fail with %q, got %v\n%s", args, reason, err, output)
	}
}

func (f fixture) run(input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.binary, args...)
	cmd.Dir = f.project
	cmd.Stdin = strings.NewReader(input)
	output, err := cmd.CombinedOutput()
	return string(output), err
}

func (f fixture) start(input string, args ...string) string {
	f.t.Helper()
	id := f.command(input, append([]string{"run"}, args...)...)
	f.cleanupTask(id)
	return id
}

func (f fixture) cleanupTask(id string) {
	f.t.Cleanup(func() {
		var s state
		if readJSON(f.dir(id).path("state.json"), &s) == nil && s.Status == "running" {
			f.command("", "stop", id)
		}
	})
}

func (f fixture) dir(id string) task {
	return task(filepath.Join(f.home, "tasks", id))
}

func (f fixture) taskIDs() []string {
	f.t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.home, "tasks"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var ids []string
	for _, entry := range entries {
		if entry.IsDir() && testTaskID.MatchString(entry.Name()) {
			ids = append(ids, entry.Name())
		}
	}
	return ids
}

func (f fixture) onlyTask() taskStatus {
	f.t.Helper()
	ids := f.taskIDs()
	if len(ids) != 1 {
		f.t.Fatalf("expected exactly one task, got %v", ids)
	}
	return f.state(ids[0])
}

func (f fixture) state(id string) taskStatus {
	f.t.Helper()
	if !testTaskID.MatchString(id) {
		f.t.Fatalf("invalid task ID returned: %q", id)
	}
	var s taskStatus
	if err := json.Unmarshal([]byte(f.command("", "status", id)), &s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f fixture) input(s taskStatus) workerInput {
	f.t.Helper()
	var input workerInput
	if err := readJSON(filepath.Join(s.LogDir, "worker.input.json"), &input); err != nil {
		f.t.Fatal(err)
	}
	return input
}

func (f fixture) wait(id string, done func(taskStatus) bool) taskStatus {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		s := f.state(id)
		if done(s) {
			return s
		}
		switch s.Status {
		case "succeeded", "failed", "stopped":
			f.t.Fatalf("unexpected terminal state: %+v", s)
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("timed out waiting for state, last value: %+v", s)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (f fixture) waitFor(id, status string) taskStatus {
	f.t.Helper()
	return f.wait(id, func(s taskStatus) bool { return s.Status == status })
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("read %s: got %q, want %q, error %v", path, got, want, err)
	}
}

func assertAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be absent: %v", path, err)
	}
}

func writeTestFile(path, contents string) {
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		panic(err)
	}
}

func TestRoleHelper(t *testing.T) {
	if len(os.Args) != 5 || os.Args[2] != "--" {
		return
	}
	mode, control := os.Args[3], os.Args[4]
	var input workerInput
	if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
		panic(err)
	}
	if input.Worker == "" || input.Goal == "" || input.Instructions == "" || len(input.Repositories) == 0 {
		panic(fmt.Sprintf("incomplete Worker input: %+v", input))
	}
	switch mode {
	case "stop":
		child := exec.Command("/bin/sh", "-c", "trap '' TERM; echo \"$$\" > child.pid; while :; do sleep 1; done")
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Run(); err != nil {
			panic(err)
		}
	case "hold":
		for {
			if _, err := os.Stat(filepath.Join(control, "release")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	switch input.Mode {
	case "readonly":
		if _, err := os.Stat(input.Repositories[0]); err != nil {
			panic(err)
		}
		fmt.Println(`{"summary":"inspected repository","evidence":["stat confirmed the first directory"]}`)
	case "write":
		writeTestFile("answer.txt", "fixed")
		if contents, err := os.ReadFile("answer.txt"); err != nil || string(contents) != "fixed" {
			panic(fmt.Sprintf("write check: %q, %v", contents, err))
		}
		fmt.Println(workerDelivery)
		fmt.Fprintln(os.Stderr, "tested answer.txt")
	default:
		panic("unknown Worker task mode: " + input.Mode)
	}
	os.Exit(0)
}

func TestInterruptedStopDoesNotSignalReusedGroup(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	record := task(t.TempDir())
	s := state{Status: "running", RolePID: cmd.Process.Pid}
	if err := writeJSON(record.path("state.json"), s); err != nil {
		t.Fatal(err)
	}
	if err := record.stop(); err == nil || !strings.Contains(err.Error(), "cannot safely identify") {
		t.Fatalf("stop should refuse to signal a recorded group without its worker: %v", err)
	}
	if other, err := readProcess(cmd.Process.Pid); err != nil || !other.live {
		t.Fatalf("other process after stop: %+v, %v", other, err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if err := record.stop(); err == nil || !strings.Contains(err.Error(), "confirm their exit") {
		t.Fatalf("an empty group does not prove its descendants are gone: %v", err)
	}
	if err := readJSON(record.path("state.json"), &s); err != nil || s.Status == "stopped" {
		t.Fatalf("interrupted state should remain unresolved: %+v, %v", s, err)
	}
}

func TestWorkerSelection(t *testing.T) {
	cfg := config{Workers: []workerConfig{{Name: "one", Command: []string{"agent", "{sandbox}", "{action}"}}}, DefaultWorker: "one"}
	frozen, name, err := cfg.forTask("")
	if err != nil || name != "one" || len(frozen.Workers) != 1 {
		t.Fatalf("frozen %+v: %v", frozen, err)
	}
	for mode, want := range map[string]string{"readonly": "agent read-only readonly", "write": "agent workspace-write write"} {
		if got := strings.Join(frozen.Workers[0].commandFor(mode), " "); got != want {
			t.Errorf("%s: got %q, want %q", mode, got, want)
		}
	}
	if _, _, err := cfg.forTask("missing"); err == nil {
		t.Fatal("unknown override accepted")
	}
	cfg.DefaultWorker = "missing"
	if _, _, err := cfg.forTask("one"); err == nil {
		t.Fatal("unknown default accepted")
	}
	cfg.DefaultWorker = "one"
	cfg.Workers = append(cfg.Workers, cfg.Workers[0])
	if _, _, err := cfg.forTask(""); err == nil {
		t.Fatal("duplicate name accepted")
	}
}

func TestWorkerConfigPaths(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("BIU_HOME", "")
	t.Setenv("BIU_CONFIG", "")
	defaultHome, err := dataHome()
	if err != nil {
		t.Fatal(err)
	}
	legacyBase, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(legacyBase, "biu")
	isolated := filepath.Join(userHome, "isolated")
	for _, dir := range []string{defaultHome, legacy, isolated} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(filepath.Join(legacy, "config.json"), `{"timeout_seconds":11}`)
	for _, override := range []string{"", defaultHome} {
		t.Setenv("BIU_HOME", override)
		home, err := dataHome()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(home); !os.IsNotExist(err) || !strings.Contains(err.Error(), filepath.Join(defaultHome, "config.json")) {
			t.Fatalf("default should report its missing config: %v", err)
		}
	}
	t.Setenv("BIU_HOME", isolated)
	assertTimeout := func(want int) {
		t.Helper()
		cfg, err := loadConfig(isolated)
		if err != nil || cfg.TimeoutSeconds != want {
			t.Fatalf("worker timeout %d, want %d: %v", cfg.TimeoutSeconds, want, err)
		}
	}
	if _, err := loadConfig(isolated); !os.IsNotExist(err) || !strings.Contains(err.Error(), filepath.Join(defaultHome, "config.json")) {
		t.Fatalf("isolated data should fall back to the default config: %v", err)
	}
	writeTestFile(filepath.Join(defaultHome, "config.json"), `{"timeout_seconds":22}`)
	assertTimeout(22)
	writeTestFile(filepath.Join(isolated, "config.json"), `{"timeout_seconds":33}`)
	assertTimeout(33)
	t.Setenv("BIU_CONFIG", filepath.Join(legacy, "config.json"))
	assertTimeout(11)
	t.Setenv("BIU_CONFIG", filepath.Join(isolated, "missing.json"))
	if _, err := loadConfig(isolated); !os.IsNotExist(err) {
		t.Fatalf("explicit config should report its missing path: %v", err)
	}
}
