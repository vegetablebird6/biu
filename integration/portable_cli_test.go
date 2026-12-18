package integration

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"biu/internal/fsutil"
	"biu/internal/worker"
)

func TestPortableCLI(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "workspace with spaces")
	home := filepath.Join(root, "data's 目录")
	for _, dir := range []string{home, project} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	var suffix string
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	binary := filepath.Join(root, "biu's 工具"+suffix)
	ordinary := filepath.Join(root, "fixture worker"+suffix)
	for dir, output := range map[string]string{"..": binary, "./testdata/portable-worker": ordinary} {
		buildPortableProgram(t, suffix, dir, output)
	}
	t.Setenv("BIU_HOME", home)
	t.Setenv("BIU_CONFIG", "")
	call := func(goal string, args ...string) (string, string, error) {
		return portableCommand(t, project, portableRequest(goal), binary, args...)
	}
	invoke := func(goal string, args ...string) string {
		t.Helper()
		out, stderr, err := call(goal, args...)
		if err != nil {
			t.Fatalf("biu %v: %v\nstdout: %s\nstderr: %s", args, err, out, stderr)
		}
		return strings.TrimSpace(out)
	}
	status := func(id string) portableStatus {
		t.Helper()
		raw := invoke("", "status", id)
		var status portableStatus
		if err := json.Unmarshal([]byte(raw), &status); err != nil {
			t.Fatalf("status %s: %v\n%s", id, err, raw)
		}
		if status.TaskID != id || status.Round < 1 || status.LogDir == "" {
			t.Fatalf("status for %s: %+v", id, status)
		}
		return status
	}
	cfg := worker.Config{
		DefaultWorker:         "one-shot",
		DefaultReadonlyWorker: "ephemeral",
		Workers: []worker.Definition{
			{Name: "one-shot", Command: []string{ordinary}},
			{Name: "resumable", Command: []string{ordinary, "exec", "-s", "{sandbox}", "-"}, SupportsResume: true},
			{Name: "ephemeral", Command: []string{ordinary, "exec", "--ephemeral", "-s", "{sandbox}", "-c", `approval_policy="never"`, "-"}},
		},
	}
	if err := fsutil.WriteJSON(filepath.Join(home, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}

	routerRules, err := os.ReadFile("../router-rules.md")
	if err != nil {
		t.Fatal(err)
	}
	rules := invoke("", "router-rules")
	parts := strings.SplitN(rules, "\n", 3)
	if len(parts) != 3 || !strings.Contains(parts[0], "本对话已选用 biu") ||
		strings.TrimSpace(parts[2]) != strings.TrimSpace(string(routerRules)) {
		t.Fatalf("invalid Router rules output: %s", rules)
	}
	if _, err := os.Stat(filepath.Join(home, "tasks")); !os.IsNotExist(err) {
		t.Fatalf("rules load created a task: %v", err)
	}
	const goal = "核对中文目标"
	request := portableRequest(goal)
	var stdout, stderr string
	if runtime.GOOS == "windows" {
		// -EncodedCommand transports the test script losslessly through both
		// Windows PowerShell 5.1 and PowerShell 7.
		prefix := strings.TrimSpace(parts[1])
		script := "Remove-Item Env:BIU_HOME; '" + request + "' | " + prefix + " --wait run --write; exit $LASTEXITCODE"
		stdout, stderr, err = portableCommand(t, project, "", "powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePowerShell(script))
	} else {
		prefix := parts[1]
		stdout, stderr, err = portableCommand(t, project, request, "/bin/sh", "-c", "unset BIU_HOME; "+prefix+" --wait run --write")
	}
	if err != nil {
		t.Fatalf("Router shell prefix: %v\n%s\n%s", err, stdout, stderr)
	}
	singleID := strings.TrimSpace(stdout)
	single := status(singleID)
	if single.Status != "succeeded" || single.ResumeTask != "" || single.Result == nil || single.Result.Text != goal+"\n" {
		t.Fatalf("one-shot result: %+v", single)
	}
	assertPortableFile(t, filepath.Join(project, "answer.txt"), goal)
	assertPortableFile(t, filepath.Join(single.LogDir, "worker.stderr.log"), "portable worker")
	out, diag, err := call("can't resume", "run", "--write", "--resume", singleID)
	if err == nil || out != "" || !strings.Contains(diag, "no supported native session") {
		t.Fatalf("one-shot resume: out=%q diag=%q err=%v", out, diag, err)
	}
	if runtime.GOOS != "darwin" {
		out, diag, err := call("must not run", "--wait", "run", "--readonly")
		if err == nil || out != "" || !strings.Contains(diag, "read-only") {
			t.Fatalf("unguarded read-only: out=%q diag=%q err=%v", out, diag, err)
		}
		assertPortableFile(t, filepath.Join(project, "answer.txt"), goal)
	}
	const payload = `{"message":"literal "quotes" in the example"}`
	const fencedText = "```json\r\n" + payload + "\r\n```\r\n"
	fencedID := invoke("fenced delivery", "--wait", "run", "--write")
	fenced := status(fencedID)
	if fenced.Status != "succeeded" || fenced.ResumeTask != "" || fenced.Result == nil || fenced.Result.Text != fencedText {
		t.Fatalf("one-shot fenced result: %+v", fenced)
	}
	raw, err := os.ReadFile(filepath.Join(fenced.LogDir, "worker.stdout.log"))
	if err != nil || string(raw) != fencedText {
		t.Fatalf("worker stdout: got %q, want %q (%v)", raw, fencedText, err)
	}

	start := func(input string, args ...string) string {
		t.Helper()
		out, stderr, err := portableCommand(t, project, input, binary, args...)
		if err != nil {
			t.Fatalf("run %v: %v\n%s\n%s", args, err, out, stderr)
		}
		return strings.TrimSpace(out)
	}
	t.Run("readonly ephemeral", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			t.Skip("mock read-only Worker relies on the macOS system sandbox")
		}
		readID := invoke("read only", "--wait", "run", "--readonly")
		review := status(readID)
		if review.Status != "succeeded" || review.Worker != "ephemeral" || review.ResumeTask != "" || review.SessionID != "" {
			t.Fatalf("read-only task did not use the ephemeral default: %+v", review)
		}
		assertPortableFile(t, filepath.Join(review.LogDir, "worker.command.json"), `"session_mode": "one-shot"`)
		assertPortableFile(t, filepath.Join(review.LogDir, "worker.command.json"), `"read_only_guard": "macos-sandbox"`)
		assertPortableFile(t, filepath.Join(project, "answer.txt"), goal)
		if _, err := os.Lstat(filepath.Join(project, "forbidden.txt")); !os.IsNotExist(err) {
			t.Fatalf("readonly wrote to the repository: %v", err)
		}
	})
	cfg.DefaultWriteWorker = "resumable"
	if err := fsutil.WriteJSON(filepath.Join(home, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}
	fallbackID := start(`{"feedback":"Correct the original delivery using its original scope."}`, "--wait", "reopen", fencedID, "1")
	fallback := status(fallbackID)
	if fallbackID != fencedID || fallback.Round != 2 || fallback.Status != "succeeded" || fallback.Worker != "one-shot" ||
		fallback.ResumeFrom != "" || fallback.SessionID != "" || fallback.LogDir != filepath.Join(fenced.LogDir, "rounds", "2") {
		t.Fatalf("one-shot reopen did not preserve the task with a new dispatch: %+v", fallback)
	}
	assertPortableFile(t, filepath.Join(fenced.LogDir, "rounds", "1", "state.json"), "literal")
	assertPortableFile(t, filepath.Join(fenced.LogDir, "worker.stdout.log"), payload)

	const firstGoal = "给节点加失败重试"
	const followUpGoal = "给节点加失败重试，并增加退避策略"
	firstID := invoke(firstGoal, "--wait", "run", "--write")
	first := status(firstID)
	if first.Round != 1 || first.Status != "succeeded" || first.Worker != "resumable" || first.ResumeTask != firstID || first.SessionID == "" {
		t.Fatalf("resumable result: %+v", first)
	}
	if got := invoke("", "complete", firstID, "1"); got != "completed" {
		t.Fatalf("complete returned %q", got)
	}
	first = status(firstID)
	if first.Status != "completed" || first.ResumeTask != firstID {
		t.Fatalf("completed result: %+v", first)
	}
	cfg.DefaultWriteWorker = "one-shot"
	if err := fsutil.WriteJSON(filepath.Join(home, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}
	secondID := invoke(followUpGoal, "--wait", "run", "--write", "--resume", first.ResumeTask)
	second := status(secondID)
	if secondID == firstID || second.Round != 1 || second.Status != "succeeded" || second.Worker != "resumable" || second.ResumeFrom != firstID || second.ResumeRound != 1 ||
		second.ResumeTask != secondID || second.SessionID != first.SessionID {
		t.Fatalf("resumed result: %+v (source %+v)", second, first)
	}
	if source := status(firstID); source.ResumeTask != "" || source.SessionID != first.SessionID ||
		source.Status != "completed" || source.Result == nil || source.Result.Text != firstGoal || source.LogDir != first.LogDir {
		t.Fatalf("status for consumed source after successful resume: %+v", source)
	}
	assertPortableFile(t, filepath.Join(first.LogDir, "worker.stdout.log"), firstGoal)
	assertPortableFile(t, filepath.Join(second.LogDir, "worker.events.jsonl"), first.SessionID)
	assertPortableFile(t, filepath.Join(second.LogDir, "worker.input.json"), followUpGoal)
	assertPortableFile(t, filepath.Join(second.LogDir, "worker.command.json"), first.SessionID)
	assertPortableFile(t, filepath.Join(second.LogDir, "worker.exit.json"), first.SessionID)
	assertPortableFile(t, filepath.Join(project, "answer.txt"), followUpGoal)
	out, diag, err = call("can't reuse", "run", "--write", "--resume", firstID)
	if err == nil || out != "" || !strings.Contains(diag, "already used") {
		t.Fatalf("reused resume source: out=%q diag=%q err=%v", out, diag, err)
	}

	const nextGoal = "给日志加上请求 ID"
	thirdID := invoke(nextGoal, "--wait", "run", "--write", "--resume", second.ResumeTask)
	third := status(thirdID)
	if thirdID == firstID || thirdID == secondID || third.Round != 1 || third.Status != "succeeded" ||
		third.ResumeFrom != secondID || third.ResumeTask != thirdID || third.SessionID != first.SessionID ||
		third.Result == nil || third.Result.Text != nextGoal {
		t.Fatalf("third task did not use the latest source with a new goal: %+v", third)
	}
	if source := status(secondID); source.ResumeTask != "" || source.Status != second.Status {
		t.Fatalf("status of the consumed second task: %+v", source)
	}

	resumable := cfg.Workers[1]
	cfg.Workers[1].SupportsResume = false
	if err := fsutil.WriteJSON(filepath.Join(home, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}
	out, diag, err = call("can't change policy", "--wait", "run", "--write", "--resume", thirdID)
	if err == nil || out != "" || !strings.Contains(diag, "configuration has changed") {
		t.Fatalf("changed session policy: out=%q diag=%q err=%v", out, diag, err)
	}
	cfg.Workers[1] = resumable
	if err := fsutil.WriteJSON(filepath.Join(home, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}
	out, diag, err = call("fail once", "--wait", "run", "--write", "--resume", thirdID)
	failed := status(strings.TrimSpace(out))
	if err == nil || failed.Status != "failed" || failed.ResumeTask != "" || failed.ResumeFrom != thirdID {
		t.Fatalf("failed dispatch: %+v diag=%q err=%v", failed, diag, err)
	}
	if source := status(thirdID); source.ResumeTask != "" || source.SessionID != third.SessionID {
		t.Fatalf("status for consumed source after failed resume: %+v", source)
	}
	assertPortableFile(t, filepath.Join(failed.LogDir, "worker.stderr.log"), "intentional worker failure")
	attempts := assertPortableFile(t, filepath.Join(project, "attempts.log"), "attempt")
	if attempts != "attempt\n" {
		t.Fatalf("worker retried: %q", attempts)
	}

	heartbeat := filepath.Join(project, "heartbeat")
	checkHeartbeat := func() fs.FileInfo {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			info, err := os.Stat(heartbeat)
			if err == nil && info.Size() > 0 {
				return info
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("descendant never started")
		return nil
	}
	checkStopped := func() {
		t.Helper()
		previous := checkHeartbeat()
		time.Sleep(200 * time.Millisecond)
		if current := checkHeartbeat(); current.Size() != previous.Size() {
			t.Fatal("descendant kept running after the task ended")
		}
		if err := os.Remove(heartbeat); err != nil {
			t.Fatal(err)
		}
	}
	activeID := invoke("wait for descendant", "run", "--write")
	checkHeartbeat()
	if current := status(activeID); current.Status != "running" {
		t.Fatalf("active task status: %+v", current)
	}
	if _, diag, err := call("", "delete", activeID); err == nil || diag == "" {
		t.Fatalf("delete running task: diag=%q err=%v", diag, err)
	}
	invoke("", "stop", activeID)
	if current := status(activeID); current.Status != "stopped" || current.ResumeTask != "" {
		t.Fatalf("stopped task status: %+v", current)
	}
	checkStopped()

	cfg.TimeoutSeconds = 2
	if err := fsutil.WriteJSON(filepath.Join(home, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}
	out, diag, err = call("wait for descendant", "--wait", "run", "--write")
	timedOut := status(strings.TrimSpace(out))
	if err == nil || timedOut.Status != "failed" || !strings.Contains(timedOut.Reason, "timed out") {
		t.Fatalf("timed out dispatch: %+v diag=%q err=%v", timedOut, diag, err)
	}
	checkStopped()

	invoke("", "delete", singleID)
	if _, err := os.Stat(single.LogDir); !os.IsNotExist(err) {
		t.Fatalf("deleted task still has logs: %v", err)
	}
	if current := status(secondID); current.Status != "succeeded" {
		t.Fatalf("delete changed another task: %+v", current)
	}
	assertPortableFile(t, filepath.Join(project, "answer.txt"), nextGoal)
}

func buildPortableProgram(t *testing.T, suffix, dir, output string) {
	t.Helper()
	goExe := filepath.Join(runtime.GOROOT(), "bin", "go"+suffix)
	cmd := exec.Command(goExe, "build", "-o", output, dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", dir, err, out)
	}
}

type portableStatus struct {
	taskStatus
	ResumeTask string `json:"resume_task"`
}

func portableRequest(goal string) string {
	if goal == "" {
		return ""
	}
	raw, _ := json.Marshal(map[string]string{"goal": goal})
	return string(raw)
}

func portableCommand(t *testing.T, dir, input, command string, args ...string) (string, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(input)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		t.Fatalf("command timed out: %s %v\n%s\n%s", command, args, out, stderr.String())
	}
	return string(out), stderr.String(), err
}

func assertPortableFile(t *testing.T, path, contains string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), contains) {
		t.Fatalf("file %s: expected %q, got %q (%v)", path, contains, raw, err)
	}
	return string(raw)
}

func encodePowerShell(script string) string {
	var raw []byte
	for _, unit := range utf16.Encode([]rune(script)) {
		raw = append(raw, byte(unit), byte(unit>>8))
	}
	return base64.StdEncoding.EncodeToString(raw)
}
