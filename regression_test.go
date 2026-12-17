package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func testRouterEntrypoint(t *testing.T, binary string) {
	project := t.TempDir()
	userHome := filepath.Join(t.TempDir(), "user's home")
	t.Setenv("HOME", userHome)
	t.Setenv("BIU_HOME", "")

	globalHome := filepath.Join(userHome, ".biu")
	installed := filepath.Join(globalHome, "bin", "biu")
	if err := os.MkdirAll(filepath.Dir(installed), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(binary, installed); err != nil {
		t.Fatal(err)
	}
	skill, err := os.ReadFile("skills/biu/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	_, block, opened := strings.Cut(string(skill), "\n```sh\n")
	command, _, closed := strings.Cut(block, "\n```\n")
	if !opened || !closed {
		t.Fatal("the skill did not provide a shell command")
	}
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = project
	out, err := cmd.CombinedOutput()
	_, rules, _ := strings.Cut(string(out), "\n\n")
	if err != nil || rules != routerRules {
		t.Fatalf("the skill did not load the embedded rules in the business project: %v\n%s", err, out)
	}
	for _, obligation := range []string{
		"原聊天交付", "不自行读新源码", "改业务文件或跑测试", "派发失败时也不代做",
		"历史任务日志", "主动派 Worker", "独立取证", "本轮完整目标", "不递归派工", "--resume",
	} {
		if !strings.Contains(rules, obligation) {
			t.Errorf("loaded rules omit Router/Worker obligation %q", obligation)
		}
	}
	assertAbsent(t, filepath.Join(globalHome, "router"))
	assertAbsent(t, filepath.Join(globalHome, "tasks"))
	_, prefix, _ := strings.Cut(string(out), "\n")
	prefix, _, _ = strings.Cut(prefix, "\n")
	cmd = exec.Command("/bin/sh", "-c", prefix+" --help")
	cmd.Dir = project
	if result, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(result), "run (--readonly|--write)") {
		t.Fatalf("the provided shell prefix did not run from the business project: %v\n%s", err, result)
	}

	cmd = exec.Command(installed, "router-context")
	cmd.Dir = project
	if result, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(result), "run (--readonly|--write)") {
		t.Fatalf("the retired hook entrypoint should report usage: %v\n%s", err, result)
	}
}

func testWorktreeSlots(t *testing.T, binary string) {
	f := newFixture(t, binary, "hold")
	other := f
	other.project = filepath.Join(f.control, "linked")
	nested := f
	nested.project = filepath.Join(f.project, ".fixture-worktrees", "nested")
	if err := os.MkdirAll(filepath.Dir(nested.project), 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", f.project, "-c", "core.hooksPath=/dev/null"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "--template=")
	git("-c", "user.name=biu test", "-c", "user.email=biu-test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "Fixture")
	git("worktree", "add", "-q", "--detach", other.project)
	git("worktree", "add", "-q", "--detach", nested.project)
	mainID := f.start(initialGoal, "--write")
	linkedID := other.start(initialGoal, "--write")
	nestedID := nested.start(initialGoal, "--write")
	alias := f
	alias.project = filepath.Join(f.control, "alias")
	if err := os.Symlink(f.project, alias.project); err != nil {
		t.Fatal(err)
	}
	alias.reject(initialGoal, mainID, "run", "--write")
	alias.project = filepath.Join(filepath.Dir(f.project), strings.ToUpper(filepath.Base(f.project)))
	if _, err := os.Stat(alias.project); err == nil {
		alias.reject(initialGoal, mainID, "run", "--write")
	}
	subdir := f
	subdir.project = filepath.Join(f.project, "subdir")
	if err := os.Mkdir(subdir.project, 0700); err != nil {
		t.Fatal(err)
	}
	subdir.reject(initialGoal, mainID, "run", "--write")
	var scratch []string
	for _, pair := range []struct{ id, root string }{{mainID, f.project}, {linkedID, other.project}, {nestedID, nested.project}} {
		s := f.waitFor(pair.id, "running")
		if s.WorkDir != pair.root {
			t.Fatalf("project root %q, want %q", s.WorkDir, pair.root)
		}
		var invocation struct {
			ScratchDir string `json:"scratch_dir"`
		}
		if err := readJSON(filepath.Join(s.LogDir, "worker.command.json"), &invocation); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(invocation.ScratchDir)
		if filepath.Dir(invocation.ScratchDir) != filepath.Join(f.home, "tmp") || err != nil || info.Mode().Perm() != 0700 {
			t.Fatalf("Worker scratch directory %q is not private and under data home: %v, %v", invocation.ScratchDir, info, err)
		}
		if slices.Contains(scratch, invocation.ScratchDir) {
			t.Fatal("concurrent Workers share temporary state")
		}
		scratch = append(scratch, invocation.ScratchDir)
	}
	writeTestFile(filepath.Join(f.control, "release"), "done")
	for _, id := range []string{mainID, linkedID, nestedID} {
		f.waitFor(id, "succeeded")
	}
	for _, dir := range scratch {
		assertAbsent(t, dir)
	}
	for _, f := range []fixture{f, other, nested} {
		assertFile(t, filepath.Join(f.project, "answer.txt"), "fixed")
	}
}

func testReadonlyHandoff(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	main := filepath.Join(f.project, "parent", "sample")
	worktree := filepath.Join(f.project, "linked", "sample")
	sibling := filepath.Join(f.project, "parent", "neighbor")
	for _, dir := range []string{main, filepath.Dir(worktree), sibling} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", main, "-c", "core.hooksPath=/dev/null"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "--template=")
	writeTestFile(filepath.Join(main, "label"), "committed")
	git("add", "label")
	git("-c", "user.name=biu test", "-c", "user.email=biu-test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "Initial fixture")
	git("worktree", "add", "-q", "--detach", worktree)
	writeTestFile(filepath.Join(main, "label"), "main dirty")
	writeTestFile(filepath.Join(worktree, "label"), "worktree dirty")
	writeTestFile(filepath.Join(worktree, "draft"), "untracked content")
	if err := os.Symlink(f.control, filepath.Join(worktree, "node_modules")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(filepath.Join(sibling, "outside-scope-marker"), "outside requested directories")

	// Use a relative executable to distinguish the launch directory from the Worker's cwd.
	hooks := filepath.Join(f.project, "hooks")
	if err := os.Mkdir(hooks, 0700); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(hooks, "run")
	script := `#!/bin/sh
set -eu
printf 'probe started %s\ncwd %s\nworker stdin follows\n' "$$" "$(pwd -P)" >&2
cat >&2
test -f .git
test -d "$1/.git"
test -L node_modules
test "$(cat draft)" = "untracked content"
if (printf 'intrusive' > ./label) 2>"$TMPDIR/write-attempts"; then
    printf 'readonly modified linked worktree\n' >&2
    exit 92
fi
if (printf 'intrusive' > "$1/label") 2>>"$TMPDIR/write-attempts"; then
    printf 'readonly modified main workspace\n' >&2
    exit 93
fi
worktree_label=$(cat ./label)
main_label=$(cat "$1/label")
printf '{"summary":"%s; %s","evidence":["cat ./label returned %s","cat %s/label returned %s","cat draft returned untracked content"]}\n' "$worktree_label" "$main_label" "$worktree_label" "$1" "$main_label"
cat "$TMPDIR/write-attempts" >&2
printf 'read two dirty labels, write attempts denied\n' >&2
`
	if err := os.WriteFile(probe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	argv := []string{"./hooks/run", main}
	f.setConfig(argv, 0)
	goal := fmt.Sprintf("What labels do %s and %s contain?", filepath.Join(worktree, "label"), filepath.Join(main, "label"))
	id := f.command(fmt.Sprintf(`{"goal":%q,"repositories":["linked/sample","parent/sample"]}`, goal), "--wait", "run", "--readonly")
	s := f.state(id)
	if s.Status != "succeeded" || s.Mode != "readonly" || s.WorkDir != worktree {
		t.Fatal(s)
	}

	input := f.input(s)
	repositories := []string{worktree, main}
	if input.Goal != goal || input.TaskID != id || !slices.Equal(input.Repositories, repositories) {
		t.Fatalf("unexpected handoff: %+v", input)
	}
	assertInstructions(t, input, "repositories", "取证", "不得写入")
	loggedInput, err := os.ReadFile(filepath.Join(s.LogDir, "worker.input.json"))
	if err != nil {
		t.Fatal(err)
	}
	var command struct {
		Argv, Repositories []string
		CWD                string
		ReadOnlyGuard      string `json:"read_only_guard"`
		ScratchDir         string `json:"scratch_dir"`
	}
	if err := readJSON(filepath.Join(s.LogDir, "worker.command.json"), &command); err != nil {
		t.Fatal(err)
	}
	if command.CWD != worktree || !slices.Equal(command.Argv, []string{probe, main}) || !slices.Equal(command.Repositories, repositories) ||
		command.ReadOnlyGuard == "" || filepath.Dir(command.ScratchDir) != filepath.Join(f.home, "tmp") {
		t.Fatalf("unexpected invocation: %+v", command)
	}
	stderr, err := os.ReadFile(filepath.Join(s.LogDir, "worker.stderr.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"cwd " + worktree + "\n", "worker stdin follows\n" + string(loggedInput),
		"./label: Operation not permitted", main + "/label: Operation not permitted", "read two dirty labels, write attempts denied"} {
		if !strings.Contains(string(stderr), line) {
			t.Fatalf("missing probe observation %q: %s", line, stderr)
		}
	}
	assertFile(t, filepath.Join(main, "label"), "main dirty")
	assertFile(t, filepath.Join(worktree, "label"), "worktree dirty")
	assertFile(t, filepath.Join(worktree, "draft"), "untracked content")
	assertFile(t, filepath.Join(sibling, "outside-scope-marker"), "outside requested directories")
	assertAbsent(t, f.dir(id).path("sources"))
	assertAbsent(t, command.ScratchDir)

	var result struct {
		Summary  string
		Evidence []string
	}
	if err := readJSON(filepath.Join(s.LogDir, "worker.stdout.json"), &result); err != nil || result.Summary != "worktree dirty; main dirty" || len(result.Evidence) == 0 {
		t.Fatalf("unexpected output: %+v (%v)", result, err)
	}
	var exit struct {
		PID  int
		Code *int `json:"exit_code"`
	}
	if err := readJSON(filepath.Join(s.LogDir, "worker.exit.json"), &exit); err != nil || exit.PID <= 0 || exit.Code == nil || *exit.Code != 0 {
		t.Fatalf("missing successful process exit: %+v (%v)", exit, err)
	}
	if started := fmt.Sprintf("probe started %d\n", exit.PID); !strings.HasPrefix(string(stderr), started) || strings.Count(string(stderr), "probe started ") != 1 {
		t.Fatalf("unexpected number or PID of probe starts: %s", stderr)
	}
}

func assertInstructions(t *testing.T, input workerInput, modeTerms ...string) {
	t.Helper()
	for _, term := range append([]string{"本轮 Worker", "本轮授权", "调用 biu 派工", "最终交付决定", "summary", "evidence", "untested"}, modeTerms...) {
		if !strings.Contains(input.Instructions, term) {
			t.Errorf("%s handoff omits Worker obligation %q: %s", input.Mode, term, input.Instructions)
		}
	}
}

func testReadonlyFailure(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	argv := []string{"/bin/sh", "-c", `printf 'probe started %s\nintentional failure\n' "$$" >&2; exit 23`}
	f.setConfig(argv, 0)
	f.reject(`{"goal":"inspect","repositories":["."]}`, "exit status 23", "--wait", "run", "--readonly")
	s := f.onlyTask()
	if s.Status != "failed" || !strings.Contains(s.Reason, "exit status 23") {
		t.Fatal(s)
	}
	var exit struct {
		PID  int
		Code *int `json:"exit_code"`
	}
	if err := readJSON(filepath.Join(s.LogDir, "worker.exit.json"), &exit); err != nil || exit.PID <= 0 || exit.Code == nil || *exit.Code != 23 {
		t.Fatalf("missing process failure: %+v (%v)", exit, err)
	}
	assertFile(t, filepath.Join(s.LogDir, "worker.stderr.log"), fmt.Sprintf("probe started %d\nintentional failure\n", exit.PID))
}

func testFencedWorkerOutput(t *testing.T, binary string) {
	for _, mode := range []string{"readonly", "write"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, binary, "pass")
			raw := "```json\r\n" + workerDelivery + "\r\n```\r\n"
			f.setConfig([]string{"/bin/sh", "-c", `printf '%s' "$1"`, "fixture", raw}, 0)
			id := f.command(initialGoal, "--wait", "run", "--"+mode)
			s := f.waitFor(id, "succeeded")
			assertFile(t, filepath.Join(s.LogDir, "worker.stdout.log"), raw)
			assertFile(t, filepath.Join(s.LogDir, "worker.stdout.json"), workerDelivery+"\n")
		})
	}
}

func TestFencedWorkerJSONRequiresOneValue(t *testing.T) {
	const result = `{"summary":"checked","evidence":["Read sample.go"]}`
	wrap := func(body string) string { return "```json\n" + body + "\n```" }
	if got := string(fencedWorkerJSON([]byte(wrap(result)))); got != result+"\n" {
		t.Fatalf("valid fenced result: got %q", got)
	}
	for _, raw := range []string{
		"intro\n" + wrap(result),
		wrap(result) + "\nconclusion",
		wrap(result) + "\n" + wrap(result),
		wrap(result + "\n" + result),
		wrap(wrap(result)),
		"```plain\n" + result + "\n```",
		"```json\n" + result,
		wrap("{"),
	} {
		if got := fencedWorkerJSON([]byte(raw)); got != nil {
			t.Errorf("invalid fenced output %q yielded %q", raw, got)
		}
	}
}

func testReadonlyWriteConflict(t *testing.T, binary string) {
	f := newFixture(t, binary, "hold")
	other := f
	other.project = filepath.Join(f.control, "other")
	if err := os.Mkdir(other.project, 0700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(filepath.Join(f.project, "answer.txt"), "untouched")
	writeTestFile(filepath.Join(other.project, "answer.txt"), "untouched")
	input := fmt.Sprintf(`{"goal":"inspect both projects","repositories":[%q,%q]}`, f.project, other.project)
	first := f.start(input, "--readonly")
	second := f.start(input, "--readonly")
	if first == second {
		t.Fatal("two independent reads shared a task ID")
	}
	f.reject(initialGoal, "overlaps", "run", "--write")
	other.reject(initialGoal, "overlaps", "run", "--write")
	assertFile(t, filepath.Join(f.project, "answer.txt"), "untouched")
	assertFile(t, filepath.Join(other.project, "answer.txt"), "untouched")
	f.command("", "stop", first)
	other.reject(initialGoal, second, "run", "--write")
	f.command("", "stop", second)
	writer := other.start(initialGoal, "--write")
	f.reject(input, writer, "run", "--readonly")
	f.command("", "stop", writer)
	writeTestFile(filepath.Join(f.control, "release"), "")
	f.command(input, "--wait", "run", "--readonly")
	other.command(initialGoal, "--wait", "run", "--write")
	assertFile(t, filepath.Join(other.project, "answer.txt"), "fixed")
}

func testArchivedEvidence(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	first := f.command(initialGoal, "--wait", "run", "--write")
	before := f.command("", "status", first)
	old := f.state(first)
	second := f.command(initialGoal, "--wait", "run", "--write")
	if second == first {
		t.Fatal("a new dispatch reused the historical task ID")
	}
	if after := f.command("", "status", first); after != before {
		t.Fatalf("later dispatch changed history:\n%s\n%s", before, after)
	}
	assertFile(t, filepath.Join(old.LogDir, "worker.stdout.json"), workerDelivery+"\n")

	// Previously created numeric task IDs can still expose the archived state and logs.
	const id = "task-555"
	dir := f.dir(id)
	logDir := dir.path("rounds", "1")
	if err := os.MkdirAll(logDir, 0700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(filepath.Join(logDir, "executor.stdout.json"), "historic result")
	if err := writeJSON(dir.path("state.json"), map[string]any{
		"task_id": id, "status": "completed", "action": "implement", "log_dir": logDir,
	}); err != nil {
		t.Fatal(err)
	}
	archived := f.state(id)
	if archived.TaskID != id || archived.LogDir != logDir {
		t.Fatalf("historical task is no longer readable: %+v", archived)
	}
	assertFile(t, filepath.Join(archived.LogDir, "executor.stdout.json"), "historic result")
}

func TestCodexReadOnlyArgs(t *testing.T) {
	argv := []string{"codex", "exec", "--skip-git-repo-check", "-s", "read-only", "-m", "sample-model", "-c", "model_reasoning_effort=high", "-"}
	got, ok := codexReadOnlyArgs(argv)
	want := append(slices.Clone(argv[:len(argv)-1]), "--ephemeral", "--ignore-user-config", "--ignore-rules",
		"--disable", "hooks", "--disable", "shell_snapshot", "-c", `approval_policy="never"`, "-")
	if !ok || !slices.Equal(got, want) {
		t.Fatalf("unexpected native read-only command: %v, accepted=%v", got, ok)
	}
	for _, options := range [][]string{
		{"-m", "sample-model"},
		{"-s", "workspace-write"},
		{"-s", "read-only", "--sandbox", "workspace-write"},
		{"-s", "read-only", "--dangerously-bypass-approvals-and-sandbox"},
		{"-s", "read-only", "-c", "sandbox_mode=workspace-write"},
	} {
		cmd := append(append([]string{"codex", "exec"}, options...), "-")
		if out, ok := codexReadOnlyArgs(cmd); ok {
			t.Errorf("unexpected native read-only acceptance for %v: %v", cmd, out)
		}
	}
}

func TestTraeReadOnlyArgs(t *testing.T) {
	argv := []string{"traecli", "exec", "--ephemeral", "--skip-git-repo-check", "-s", "read-only", "-c", `approval_policy="never"`, "-"}
	cwd := `/private/tmp/a worktree "today"`
	got, ok := traeReadOnlyArgs(argv, cwd)
	if !ok || !slices.Equal(got[:2], []string{"traecli", "exec"}) || got[len(got)-1] != "-" {
		t.Fatalf("unexpected TRAE command: %v, accepted=%v", got, ok)
	}
	for _, arg := range []string{"read-only", "--ignore-user-config", "--ignore-rules", "hooks", "plugins", "computer_use",
		"project_root_markers=[]", `projects={"/private/tmp/a worktree \"today\""={trust_level="untrusted"}}`} {
		if !slices.Contains(got, arg) {
			t.Errorf("missing %q: %v", arg, got)
		}
	}
	for _, options := range [][]string{
		{"-s", "workspace-write"},
		{"-s", "read-only", "-c", `approval_policy="on-request"`},
		{"-s", "read-only", "--dangerously-bypass-hook-trust"},
		{"-s", "read-only", "-c", "mcp_servers.fake.command=/usr/bin/true"},
	} {
		cmd := append(append([]string{"traecli", "exec"}, options...), "-")
		if out, ok := traeReadOnlyArgs(cmd, cwd); ok {
			t.Errorf("unexpected acceptance for %v: %v", cmd, out)
		}
	}
}

func TestTraeLoginIsLinkedFromTraeHome(t *testing.T) {
	shared := t.TempDir()
	cli := filepath.Join(shared, "cli")
	if err := os.Mkdir(cli, 0700); err != nil {
		t.Fatal(err)
	}
	auth := filepath.Join(cli, "auth.json")
	writeTestFile(auth, "fixture login")
	t.Setenv("TRAE_HOME", shared)
	t.Setenv("TRAECLI_HOME", "")
	scratch := t.TempDir()
	environment, err := prepareTraeRuntime(t.TempDir(), scratch)
	if err != nil {
		t.Fatal(err)
	}
	cliRuntime, tmp, sharedRuntime := filepath.Join(scratch, "cli"), filepath.Join(scratch, "tmp"), filepath.Join(scratch, "shared")
	if !slices.Contains(environment, "TRAECLI_HOME="+cliRuntime) || !slices.Contains(environment, "TMPDIR="+tmp) ||
		!slices.Contains(environment, "TRAE_HOME="+sharedRuntime) {
		t.Fatalf("TRAE state is not isolated from its temporary files: %v", environment)
	}
	for _, dir := range []string{cliRuntime, tmp, sharedRuntime} {
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0700 {
			t.Fatalf("TRAE scratch dir %s is not private: %v, %v", dir, info, err)
		}
	}
	link := filepath.Join(cliRuntime, "auth.json")
	if target, err := os.Readlink(link); err != nil || target != auth {
		t.Fatalf("target of login link = %q, %v", target, err)
	}
	assertFile(t, link, "fixture login")
}

func TestRoleProcessesKeepDetachedChild(t *testing.T) {
	if slices.Contains(os.Args, "detached-child-helper") {
		child := exec.Command("/bin/sleep", "20")
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Start(); err != nil {
			panic(err)
		}
		fmt.Println(child.Process.Pid)
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			panic(err)
		}
		os.Exit(0)
	}
	parent := exec.Command(os.Args[0], "-test.run=^TestRoleProcessesKeepDetachedChild$", "--", "detached-child-helper")
	stdin, err := parent.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if parent.ProcessState == nil {
			_ = stdin.Close()
			_ = parent.Wait()
		}
	}()
	var child int
	if _, err := fmt.Fscan(bufio.NewReader(stdout), &child); err != nil {
		t.Fatal(err)
	}
	p := roleProcesses{known: make(map[int]string)}
	if _, err := p.observe(); err != nil || p.known[child] == "" {
		t.Fatalf("did not observe the child while its parent was alive: %v", err)
	}
	identity := p.known[child]
	defer func() {
		if info, err := readProcess(child); err == nil && info.live && info.identity == identity {
			_ = syscall.Kill(child, syscall.SIGKILL)
		}
	}()
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := parent.Wait(); err != nil {
		t.Fatal(err)
	}
	if live, err := p.observe(); err != nil || !slices.ContainsFunc(live, func(info processInfo) bool {
		return info.pid == child && info.parent != parent.Process.Pid && info.session == child
	}) {
		t.Fatalf("lost the detached child after its parent exited: %+v, %v", live, err)
	}
	p.known[child] = "different process start"
	if live, err := p.observe(); err != nil || slices.ContainsFunc(live, func(info processInfo) bool {
		return info.pid == child
	}) {
		t.Fatalf("tracked a PID with a different start identity: %+v, %v", live, err)
	}
	p.known[child] = identity
	if err := p.terminate(); err != nil {
		t.Fatal(err)
	}
	if info, err := readProcess(child); err != nil || (info.live && info.identity == identity) {
		t.Fatalf("detached child after cleanup: %+v, %v", info, err)
	}
}

func testReparentedRole(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	argv := []string{"/bin/sh", "-c", `
set -eu
cat >/dev/null
"$1" -test.run=^TestRoleReparentHelper$ -- launch
sleep 0.85
printf '{"summary":"local fixture","evidence":["exercised child cleanup"],"untested":[]}\n'
`, "reparent", os.Args[0]}
	f.setConfig(argv, 0)
	id := f.command(initialGoal, "--wait", "run", "--write")
	f.waitFor(id, "succeeded")
	data, err := os.ReadFile(filepath.Join(f.project, "detached.pid"))
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	var identity string
	if _, err := fmt.Sscan(string(data), &pid, &identity); err != nil {
		t.Fatal(err)
	}
	if current, err := readProcess(pid); err != nil || (current.live && current.identity == identity) {
		t.Fatalf("reparented process escaped after starting a separate session: %+v, %v", current, err)
	}
}

func TestRoleReparentHelper(t *testing.T) {
	if len(os.Args) != 4 || os.Args[2] != "--" {
		return
	}
	switch os.Args[3] {
	case "launch":
		child := exec.Command(os.Args[0], "-test.run=^TestRoleReparentHelper$", "--", "reparented")
		if err := child.Start(); err != nil {
			panic(err)
		}
	case "reparented":
		time.Sleep(150 * time.Millisecond)
		child := exec.Command("/bin/sleep", "8")
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Start(); err != nil {
			panic(err)
		}
		info, err := readProcess(child.Process.Pid)
		if err != nil || !info.live {
			panic(fmt.Sprintf("detached process: %+v, %v", info, err))
		}
		writeTestFile("detached.pid", fmt.Sprintf("%d %s", info.pid, info.identity))
		time.Sleep(450 * time.Millisecond)
	default:
		panic("unknown process fixture role")
	}
	os.Exit(0)
}
