package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"biu/internal/fsutil"
	"biu/internal/worker"
)

const dshSession = "session-7d483d2c-4e75-472b-b823-cc61df3e4441"

type dshUsage struct {
	InputTokens           uint64 `json:"input_tokens"`
	OutputTokens          uint64 `json:"output_tokens"`
	CachedInputTokens     uint64 `json:"cached_input_tokens"`
	CacheWriteInputTokens uint64 `json:"cache_write_input_tokens"`
	ReasoningOutputTokens uint64 `json:"reasoning_output_tokens"`
}

func TestDeepSeekHarness(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var suffix string
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	binary := filepath.Join(root, "biu"+suffix)
	program := filepath.Join(root, "headless fixture"+suffix)
	buildPortableProgram(t, suffix, "..", binary)
	buildPortableProgram(t, suffix, "./testdata/portable-worker", program)
	options := []string{"--permission-mode", "{sandbox}", "--approval-policy", "never", "-"}
	argv := append([]string{program, "headless"}, options...)
	cliModes := [][]string{{"headless"}, {"--profile", "magpie"}}

	firstUsage := dshUsage{InputTokens: 44, OutputTokens: 7, CachedInputTokens: 11, CacheWriteInputTokens: 5, ReasoningOutputTokens: 3}
	resumedUsage := dshUsage{InputTokens: 33, OutputTokens: 8, CachedInputTokens: 7, CacheWriteInputTokens: 3, ReasoningOutputTokens: 4}
	const goal, followUp, feedback = "check first answer", "verify the next answer", "correct the second answer"

	for _, cliArgs := range cliModes {
		t.Run("fresh resume and reopen via "+strings.Join(cliArgs, " "), func(t *testing.T) {
			prefix := append([]string{program}, cliArgs...)
			f := newDSHFixture(t, binary, slices.Concat(prefix, options))
			f.launchPrefix = prefix
			if len(cliArgs) == 2 {
				f.configureProfile(cliArgs[1])
			}
			first := f.status(f.command(portableRequest(goal), "--wait", "run", "--write"))
			f.checkRound(first, "", "workspace-write", goal, firstUsage)
			f.command("", "complete", first.TaskID, "1")

			second := f.status(f.command(portableRequest(followUp), "--wait", "run", "--write", "--resume", first.ResumeTask))
			f.checkRound(second, dshSession, "workspace-write", followUp, resumedUsage)
			if first.Round != 1 || second.Round != 1 || first.TaskID == second.TaskID || second.ResumeFrom != first.TaskID || second.ResumeRound != 1 {
				t.Fatalf("resume did not create a successor to the first task: first=%+v second=%+v", first, second)
			}
			if source := f.status(first.TaskID); source.Status != "completed" || source.ResumeTask != "" {
				t.Fatalf("resumed source remained available for resume: %+v", source)
			}

			reopened := f.status(f.command(`{"feedback":"`+feedback+`"}`, "--wait", "reopen", second.TaskID, "1"))
			reopenedUsage := dshUsage{InputTokens: 8, OutputTokens: 6, CachedInputTokens: 2, CacheWriteInputTokens: 1, ReasoningOutputTokens: 2}
			f.checkRound(reopened, dshSession, "workspace-write", feedback, reopenedUsage)
			if reopened.TaskID != second.TaskID || reopened.Round != 2 || reopened.ResumeFrom != second.TaskID || reopened.ResumeRound != 1 {
				t.Fatalf("reopen did not continue the second task in round two: %+v", reopened)
			}
			f.checkUsage(first.LogDir, firstUsage)
			f.checkUsage(second.LogDir, resumedUsage)
		})
	}

	t.Run("missing profile rejects dispatch without fallback", func(t *testing.T) {
		config := append([]string{program, "--profile", "magpie"}, options...)
		f := newDSHFixture(t, binary, config)
		out, diag, err := f.run(portableRequest(goal), "--wait", "run", "--write")
		if err == nil || out != "" || !strings.Contains(diag, `DSH profile "magpie"`) || !strings.Contains(diag, "package.json") {
			t.Fatalf("missing DSH profile: stdout=%q stderr=%q err=%v", out, diag, err)
		}
		f.assertAbsent(filepath.Join(f.project, "answer.txt"))
	})

	if runtime.GOOS != "darwin" {
		t.Run("read-only requires macOS", func(t *testing.T) {
			f := newDSHFixture(t, binary, argv)
			f.rejectReadOnly(goal, "read-only DSH Workers require macOS")
		})
	} else {
		for _, via := range []string{"relative path", "external symlink"} {
			t.Run("read-only rejects Git worktree executable via "+via, func(t *testing.T) {
				alias := filepath.Join(t.TempDir(), "dsh")
				config := slices.Clone(argv)
				config[0] = filepath.Join("..", "dsh")
				if via == "external symlink" {
					config[0] = alias
				}
				f := newDSHFixture(t, binary, config)
				executable := filepath.Join(f.project, "dsh")
				if err := os.Link(program, executable); err != nil {
					t.Fatal(err)
				}
				if via == "external symlink" {
					if err := os.Symlink(executable, alias); err != nil {
						t.Fatal(err)
					}
				}
				if out, diag, err := portableCommand(t, f.project, "", "git", "init", "-q", "--template="); err != nil {
					t.Fatalf("init project Git worktree: stdout=%q stderr=%q err=%v", out, diag, err)
				}
				f.project = filepath.Join(f.project, "selected directory")
				if err := os.Mkdir(f.project, 0700); err != nil {
					t.Fatal(err)
				}
				f.rejectReadOnly(goal, "worker executable is inside read-only repository")
			})
		}
	}

	for _, cliArgs := range cliModes {
		t.Run("read-only via "+strings.Join(cliArgs, " "), func(t *testing.T) {
			if runtime.GOOS != "darwin" {
				t.Skip("native DSH read-only support requires macOS")
			}
			prefix := append([]string{program}, cliArgs...)
			config := slices.Concat(prefix, options)
			config[0] = filepath.Join(t.TempDir(), "dsh")
			if err := os.Symlink(program, config[0]); err != nil {
				t.Fatal(err)
			}
			f := newDSHFixture(t, binary, config)
			f.launchPrefix = prefix
			if len(cliArgs) == 2 {
				f.configureProfile(cliArgs[1])
			}
			answer := filepath.Join(f.project, "answer.txt")
			writeTestFile(answer, "original answer")
			dshConfig := filepath.Join(f.dshHome, "config.json")
			writeTestFile(dshConfig, `{"source":"fixture DSH configuration"}`)
			first := f.status(f.command(portableRequest(goal), "--wait", "run", "--readonly"))
			f.checkRound(first, "", "read-only", goal, firstUsage)
			state := filepath.Join(f.dshHome, "session.state")
			assertPortableFile(t, state, dshSession+"\n"+`{"source":"fixture DSH configuration"}`)

			writeTestFile(dshConfig, `{"source":"updated fixture DSH configuration"}`)
			second := f.status(f.command(portableRequest(followUp), "--wait", "run", "--readonly", "--resume", first.ResumeTask))
			f.checkRound(second, dshSession, "read-only", followUp, resumedUsage)
			assertPortableFile(t, state, dshSession+"\n"+`{"source":"updated fixture DSH configuration"}`)
			if got := assertPortableFile(t, answer, "original answer"); got != "original answer" {
				t.Fatalf("readonly changed the repository: %q", got)
			}
			f.assertAbsent(filepath.Join(f.home, "dsh-readonly"))
		})
	}

	for _, invalid := range []struct {
		name string
		argv []string
	}{
		{"fixed permission mode", []string{program, "headless", "--permission-mode", "workspace-write", "--approval-policy", "never", "-"}},
		{"interactive approvals", []string{program, "headless", "--permission-mode", "{sandbox}", "--approval-policy", "on-request", "-"}},
		{"configured session ID", slices.Insert(slices.Clone(argv), len(argv)-1, "--session-id", dshSession)},
	} {
		t.Run(invalid.name, func(t *testing.T) {
			f := newDSHFixture(t, binary, invalid.argv)
			out, diag, err := f.run(portableRequest(goal), "--wait", "run", "--write")
			if err == nil || out != "" || !strings.Contains(diag, "DSH Worker command") {
				t.Fatalf("invalid DSH config: stdout=%q stderr=%q err=%v", out, diag, err)
			}
			f.assertAbsent(filepath.Join(f.project, "answer.txt"))
		})
	}

	for _, failure := range []struct{ feedback, diagnostic string }{
		{"emit a conflicting session ID", "DSH final session does not match the opening session"},
		{"report a different resumed session", "DSH resumed session does not match the requested session"},
		{"report provider failure", "DSH final reason is not completed"},
	} {
		t.Run(failure.feedback, func(t *testing.T) {
			f := newDSHFixture(t, binary, argv)
			first := f.status(f.command(portableRequest(goal), "--wait", "run", "--write"))
			_, diag, err := f.run(`{"feedback":"`+failure.feedback+`"}`, "--wait", "reopen", first.TaskID, "1")
			failed := f.status(first.TaskID)
			if err == nil || !strings.Contains(diag, failure.diagnostic) || failed.Status != "failed" ||
				failed.Round != 2 || failed.ResumeFrom != first.TaskID || failed.SessionID != "" || failed.Result != nil {
				t.Fatalf("failed DSH reopen: %+v, stderr=%q err=%v", failed, diag, err)
			}
			f.checkUsage(first.LogDir, firstUsage)
		})
	}
}

type dshFixture struct {
	t                              *testing.T
	binary, home, project, dshHome string
	launchPrefix                   []string
}

func newDSHFixture(t *testing.T, binary string, argv []string) dshFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := dshFixture{
		t: t, binary: binary, home: filepath.Join(root, "biu data"), project: filepath.Join(root, "project"),
		dshHome: filepath.Join(root, "original dsh home"),
	}
	for _, dir := range []string{f.home, f.project, f.dshHome} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("BIU_HOME", f.home)
	t.Setenv("BIU_CONFIG", "")
	t.Setenv("DSH_HOME", f.dshHome)
	cfg := worker.Config{DefaultWorker: "deepseek", Workers: []worker.Definition{{Name: "deepseek", Command: argv, SupportsResume: true}}}
	if err := fsutil.WriteJSON(filepath.Join(f.home, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f dshFixture) configureProfile(name string) {
	f.t.Helper()
	dir := filepath.Join(f.dshHome, "profiles", name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		f.t.Fatal(err)
	}
	writeTestFile(filepath.Join(dir, "package.json"), `{"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base","@deepseek-ai/dsh-headless"]}}}`)
}

func (f dshFixture) run(input string, args ...string) (string, string, error) {
	f.t.Helper()
	return portableCommand(f.t, f.project, input, f.binary, args...)
}

func (f dshFixture) command(input string, args ...string) string {
	f.t.Helper()
	out, diag, err := f.run(input, args...)
	if err != nil {
		f.t.Fatalf("biu %v: %v\nstdout: %s\nstderr: %s", args, err, out, diag)
	}
	return strings.TrimSpace(out)
}

func (f dshFixture) rejectReadOnly(goal, diagnostic string) {
	f.t.Helper()
	answer := filepath.Join(f.project, "answer.txt")
	writeTestFile(answer, "original answer")
	writeTestFile(filepath.Join(f.dshHome, "config.json"), "fixture DSH configuration")
	out, diag, err := f.run(portableRequest(goal), "--wait", "run", "--readonly")
	if err == nil || out != "" || !strings.Contains(diag, diagnostic) {
		f.t.Fatalf("rejected DSH readonly launch: stdout=%q stderr=%q err=%v", out, diag, err)
	}
	if got := assertPortableFile(f.t, answer, "original answer"); got != "original answer" {
		f.t.Fatalf("readonly changed the repository: %q", got)
	}
	f.assertAbsent(filepath.Join(f.dshHome, "session.state"))
	f.assertAbsent(filepath.Join(f.home, "dsh-readonly"))
}

func (f dshFixture) status(id string) portableStatus {
	f.t.Helper()
	raw := f.command("", "status", id)
	var s portableStatus
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		f.t.Fatalf("read status for %s: %v\n%s", id, err, raw)
	}
	if s.TaskID != id || s.LogDir == "" {
		f.t.Fatalf("invalid status for %s: %+v", id, s)
	}
	return s
}

func (f dshFixture) checkRound(s portableStatus, requested, permission, summary string, want dshUsage) {
	f.t.Helper()
	if s.Status != "succeeded" || s.SessionID != dshSession || s.ResumeTask != s.TaskID || s.Result == nil || s.Result.Summary != summary {
		f.t.Fatalf("unexpected DSH task result: %+v", s)
	}
	var cmd struct {
		Argv               []string `json:"launch_argv"`
		RequestedSessionID string   `json:"requested_session_id"`
		ReadOnlyGuard      string   `json:"read_only_guard"`
	}
	if err := fsutil.ReadJSON(filepath.Join(s.LogDir, "worker.command.json"), &cmd); err != nil {
		f.t.Fatal(err)
	}
	wantArgs := append(slices.Clone(f.launchPrefix), "--permission-mode", permission, "--approval-policy", "never", "--json")
	if requested != "" {
		wantArgs = append(wantArgs, "--session-id", requested)
	}
	wantArgs = append(wantArgs, "-")
	if !slices.Equal(cmd.Argv, wantArgs) || cmd.RequestedSessionID != requested {
		f.t.Fatalf("DSH invocation: got %+v, want arguments %v", cmd, wantArgs)
	}
	if permission == "read-only" && cmd.ReadOnlyGuard != "dsh-read-only" {
		f.t.Fatalf("DSH read-only execution lacked the native guard: %+v", cmd)
	}
	assertPortableFile(f.t, filepath.Join(s.LogDir, "worker.events.jsonl"), `"type":"status"`)
	assertPortableFile(f.t, filepath.Join(s.LogDir, "worker.stdout.json"), summary)
	f.checkUsage(s.LogDir, want)
}

func (f dshFixture) checkUsage(logDir string, want dshUsage) {
	f.t.Helper()
	var exit struct {
		Code      *int     `json:"exit_code"`
		SessionID string   `json:"session_id"`
		Usage     dshUsage `json:"usage"`
	}
	if err := fsutil.ReadJSON(filepath.Join(logDir, "worker.exit.json"), &exit); err != nil {
		f.t.Fatal(err)
	}
	if exit.Code == nil || *exit.Code != 0 || exit.SessionID != dshSession || exit.Usage != want {
		f.t.Fatalf("unexpected exit record in %s: %+v, want usage %+v", logDir, exit, want)
	}
}

func (f dshFixture) assertAbsent(path string) {
	f.t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		f.t.Fatalf("expected %s to be absent: %v", path, err)
	}
}
