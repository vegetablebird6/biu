//go:build !windows

package integration

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"biu/internal/fsutil"
	"biu/internal/worker"
)

const fakeCodexDelivery = "Finished the fixture.\nVerified the fixture result."
const fakeReviewDelivery = "Reproduced the defect.\ncat answer.txt expected fixed, actual broken."
const fakeRepairDelivery = "Corrected answer.txt.\ncat answer.txt returned fixed after changing it."
const fakeRecheckDelivery = "Independently verified the correction.\ncat answer.txt returned fixed in readonly review."

func configureFakeCodex(t *testing.T, f fixture, ephemeral bool) {
	t.Helper()
	configureCompatibleCLI(t, f, "codex", ephemeral)
}

func configureCompatibleCLI(t *testing.T, f fixture, executable string, ephemeral bool) {
	t.Helper()
	wrapper := filepath.Join(f.control, executable)
	writeCodexFixture(t, f, wrapper)
	command := []string{wrapper, "exec", "--skip-git-repo-check", "-m", "sample-model", "-c", `approval_policy="never"`, "-s", "{sandbox}", "-"}
	if ephemeral {
		command = slices.Insert(command, 2, "--ephemeral")
	}
	cfg := worker.Config{DefaultWorker: "codex", Workers: []worker.Definition{{Name: "codex", Command: command, SupportsResume: !ephemeral}}}
	if err := fsutil.WriteJSON(filepath.Join(f.home, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}
}

func writeCodexFixture(t *testing.T, f fixture, wrapper string) {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BIU_TEST_CODEX_PROGRAM", program)
	t.Setenv("BIU_TEST_CODEX_CALLS", filepath.Join(f.control, "codex.calls"))
	t.Setenv("BIU_TEST_CODEX_MODE", "")
	script := "#!/bin/sh\nexec \"$BIU_TEST_CODEX_PROGRAM\" -test.run=^TestCodexWorkerHelper$ -- \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

type codexInvocation struct {
	SessionMode        string   `json:"session_mode"`
	RequestedSessionID string   `json:"requested_session_id"`
	Argv               []string `json:"launch_argv"`
	CWD                string   `json:"cwd"`
	Scratch            string   `json:"scratch_dir"`
	ReadOnlyGuard      string   `json:"read_only_guard"`
}

func checkCodexTask(t *testing.T, s taskStatus, requested string) codexInvocation {
	t.Helper()
	if s.Status != "succeeded" || !worker.ValidSessionID(s.SessionID) {
		t.Fatalf("missing native session ID in status: %+v", s)
	}
	var cmd codexInvocation
	if err := fsutil.ReadJSON(filepath.Join(s.LogDir, "worker.command.json"), &cmd); err != nil {
		t.Fatal(err)
	}
	sessionMode := "fresh"
	if requested != "" {
		sessionMode = "resume"
		if s.SessionID != requested {
			t.Fatalf("reported session %s, requested %s", s.SessionID, requested)
		}
		if i := slices.Index(cmd.Argv, "resume"); i < 0 || i+2 != len(cmd.Argv)-1 ||
			cmd.Argv[i+1] != requested || cmd.Argv[i+2] != "-" {
			t.Fatalf("invalid native resume command: %v", cmd.Argv)
		}
	} else if slices.Contains(cmd.Argv, "resume") {
		t.Fatalf("fresh task implicitly resumed: %v", cmd.Argv)
	}
	if cmd.SessionMode != sessionMode || cmd.RequestedSessionID != requested || cmd.CWD != s.WorkDir ||
		!slices.Contains(cmd.Argv, "--json") || !slices.Contains(cmd.Argv, "-o") ||
		slices.Contains(cmd.Argv, "--ephemeral") {
		t.Fatalf("unexpected invocation: %+v", cmd)
	}
	sandbox := "workspace-write"
	if s.Mode == "readonly" {
		sandbox = "read-only"
		if cmd.ReadOnlyGuard == "" {
			t.Fatalf("missing readonly guard: %+v", cmd)
		}
	}
	if i := slices.Index(cmd.Argv, "-s"); i < 0 || i+1 == len(cmd.Argv) || cmd.Argv[i+1] != sandbox {
		t.Fatalf("missing sandbox %s: %v", sandbox, cmd.Argv)
	}
	var exit workerExit
	if err := fsutil.ReadJSON(filepath.Join(s.LogDir, "worker.exit.json"), &exit); err != nil {
		t.Fatal(err)
	}
	if exit.PID <= 0 || exit.Code == nil || *exit.Code != 0 || exit.SessionID != s.SessionID ||
		exit.Usage.InputTokens != 4100 || exit.Usage.CachedInputTokens != 3200 || exit.Usage.OutputTokens != 55 {
		t.Fatalf("unexpected exit record: %+v", exit)
	}
	if s.Result == nil || s.Result.Text == "" {
		t.Fatalf("missing native result: %+v", s)
	}
	assertFile(t, filepath.Join(s.LogDir, "worker.stdout.log"), s.Result.Text)
	call := sessionMode
	if requested != "" {
		call += " " + requested
	}
	assertFile(t, filepath.Join(s.LogDir, "worker.stderr.log"), "fixture call: "+call+"\n")
	assertAbsent(t, cmd.Scratch)
	return cmd
}

func captureResumeSource(t *testing.T, f fixture, id string) func() {
	t.Helper()
	status := func() map[string]json.RawMessage {
		t.Helper()
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(f.command("", "status", id)), &fields); err != nil {
			t.Fatal(err)
		}
		return fields
	}
	previous := status()
	if got := string(previous["resume_task"]); got != fmt.Sprintf("%q", id) {
		t.Fatalf("source %s reported resume_task %s before use", id, got)
	}
	delete(previous, "resume_task")
	statePath := f.dir(id).path("state.json")
	stored, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if after := status(); !reflect.DeepEqual(after, previous) {
			t.Fatalf("consumed source %s changed status beyond removing resume_task:\n got %s\nwant %s", id, after, previous)
		}
		assertFile(t, statePath, string(stored))
	}
}

func testCodexSeparateSessions(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	configureFakeCodex(t, f, false)
	t.Setenv("BIU_TEST_CODEX_MODE", "implement")
	implementation := f.command(initialGoal, "--wait", "run", "--write")
	original := f.state(implementation)
	checkCodexTask(t, original, "")
	assertFile(t, filepath.Join(f.project, "answer.txt"), "broken")
	f.command("", "complete", implementation, "1")
	firstState, err := os.ReadFile(f.dir(implementation).path("state.json"))
	if err != nil {
		t.Fatal(err)
	}
	oldEvidence := filepath.Join(original.LogDir, "worker.stdout.log")

	t.Setenv("BIU_TEST_CODEX_MODE", "")
	investigation := f.command(`{"goal":"map the source files and test entry points"}`, "--wait", "run", "--readonly")
	investigator := f.state(investigation)
	checkCodexTask(t, investigator, "")

	t.Setenv("BIU_TEST_CODEX_MODE", "review")
	review := f.command(`{"goal":"independently check the implementation"}`, "--wait", "run", "--readonly")
	reviewer := f.state(review)
	checkCodexTask(t, reviewer, "")
	if reviewer.SessionID == original.SessionID || reviewer.ResumeFrom != "" {
		t.Fatalf("fresh review inherited the implementation session: %+v", reviewer)
	}
	if reviewer.SessionID == investigator.SessionID {
		t.Fatalf("fresh review inherited the investigation session: %+v", reviewer)
	}
	f.command("", "complete", review, "1")
	checkInvestigationHistory := captureResumeSource(t, f, investigation)
	t.Setenv("BIU_TEST_CODEX_MODE", "")
	followup := f.command(`{"goal":"identify where errors are reported"}`, "--wait", "run", "--readonly", "--resume", investigation)
	followed := f.state(followup)
	checkCodexTask(t, followed, investigator.SessionID)
	if followed.ResumeFrom != investigation || f.input(followed).ResumeFrom != investigation {
		t.Fatalf("investigation continuation selected the wrong history: %+v", followed)
	}
	checkInvestigationHistory()

	before := f.taskIDs()
	reviewStatus := f.command("", "status", review)
	f.reject(initialGoal, "mode is readonly, requested write", "--wait", "run", "--write", "--resume", review)
	if got := f.taskIDs(); !slices.Equal(got, before) {
		t.Fatalf("readonly-to-write resume created tasks: before=%v after=%v", before, got)
	}
	assertFile(t, filepath.Join(f.control, "codex.calls"), "fresh\n")
	assertAbsent(t, f.dir(review).path("session-successor"))
	if after := f.command("", "status", review); after != reviewStatus {
		t.Fatalf("readonly-to-write resume changed the review source: before=%s after=%s", reviewStatus, after)
	}
	defectLog := filepath.Join(reviewer.LogDir, "worker.stdout.log")
	assertFile(t, defectLog, fakeReviewDelivery+"\n")
	feedback := "Reproduce with cat answer.txt. Expected fixed, actual broken. Modify only answer.txt and retest. Evidence: " + defectLog
	t.Setenv("BIU_TEST_CODEX_MODE", "repair")
	fix := f.command(fmt.Sprintf(`{"feedback":%q}`, feedback), "--wait", "reopen", implementation, "1")
	fixed := f.state(fix)
	checkCodexTask(t, fixed, original.SessionID)
	input := f.input(fixed)
	if fix != implementation || fixed.Round != 2 || fixed.LogDir != f.dir(implementation).path("rounds", "2") ||
		fixed.ResumeFrom != implementation || fixed.ResumeRound != 1 || input.ResumeFrom != implementation || input.ResumeRound != 1 ||
		!strings.HasPrefix(input.Goal, f.input(original).Goal+"\n") || input.Feedback != feedback || input.Round != 2 ||
		input.TaskID != implementation || input.Mode != "write" || input.Worker != original.Worker ||
		fixed.WorkDir != original.WorkDir || !slices.Equal(input.Repositories, []string{f.project}) {
		t.Fatalf("repair lost its full goal, evidence, or original task: %+v, %+v", fixed, input)
	}
	assertFile(t, filepath.Join(f.project, "answer.txt"), "fixed")
	assertFile(t, filepath.Join(fixed.LogDir, "worker.stdout.log"), fakeRepairDelivery+"\n")
	f.command("", "complete", implementation, "2")

	t.Setenv("BIU_TEST_CODEX_MODE", "recheck")
	recheck := f.command(`{"goal":"Verify the correction with the prior independent checks"}`, "--wait", "run", "--readonly", "--resume", review)
	checked := f.state(recheck)
	checkCodexTask(t, checked, reviewer.SessionID)
	if checked.ResumeFrom != review || f.input(checked).ResumeFrom != review {
		t.Fatalf("review continuation selected the wrong history: %+v", checked)
	}
	assertFile(t, filepath.Join(checked.LogDir, "worker.stdout.log"), fakeRecheckDelivery+"\n")
	if len(f.taskIDs()) != 5 || len(map[string]bool{implementation: true, investigation: true, review: true, followup: true, recheck: true}) != 5 {
		t.Fatalf("expected separate tasks for the implementation, investigations, and reviews, got %v", f.taskIDs())
	}
	assertFile(t, f.dir(implementation).path("rounds", "1", "state.json"), string(firstState))
	assertFile(t, oldEvidence, fakeCodexDelivery+"\n")
	assertFile(t, filepath.Join(f.control, "codex.calls"), "fresh\nresume "+original.SessionID+"\n")
}

func testCompatibleCLIReadonly(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	configureCompatibleCLI(t, f, "compatible-worker", false)
	t.Setenv("BIU_TEST_CODEX_MODE", "readonly-guard")
	writeTestFile(filepath.Join(f.project, "answer.txt"), "original")
	id := f.command(initialGoal, "--wait", "run", "--readonly")
	s := f.state(id)
	cmd := checkCodexTask(t, s, "")
	if cmd.ReadOnlyGuard != "macos-sandbox" {
		t.Fatalf("compatible CLI readonly execution lacked the macOS guard: %+v", cmd)
	}
	if !slices.Contains(cmd.Argv, `approval_policy="never"`) {
		t.Errorf("readonly compatible CLI lacks its approval restriction: %v", cmd.Argv)
	}
	for _, option := range []string{"--ignore-user-config", "--ignore-rules", "--disable"} {
		if slices.Contains(cmd.Argv, option) {
			t.Errorf("readonly compatible CLI unexpectedly overrides CLI configuration with %q: %v", option, cmd.Argv)
		}
	}
	assertFile(t, filepath.Join(f.project, "answer.txt"), "original")
}

func testNativeReadonlyCLI(t *testing.T, binary string) {
	for _, tc := range []struct{ name, alias, executable, guard string }{
		{"configured Codex name", "codex", "local-codex-wrapper", "codex-read-only"},
		{"resolved TRAE name", "local-trae-wrapper", "traex", "trae-read-only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, binary, "pass")
			t.Setenv("CODEX_HOME", filepath.Join(f.control, "codex state"))
			t.Setenv("CODEX_SQLITE_HOME", "")
			t.Setenv("TRAE_HOME", filepath.Join(f.control, "trae state"))
			t.Setenv("TRAECLI_HOME", "")
			program := filepath.Join(f.control, tc.executable)
			alias := filepath.Join(f.control, tc.alias)
			writeCodexFixture(t, f, program)
			t.Setenv("BIU_TEST_CODEX_MODE", "native-readonly-args")
			if err := os.Symlink(program, alias); err != nil {
				t.Fatal(err)
			}
			writeTestFile(filepath.Join(f.project, "answer.txt"), "original")
			f.setConfig([]string{alias, "exec", "-s", "{sandbox}", "-"}, 0)
			s := f.state(f.command(initialGoal, "--wait", "run", "--readonly"))
			if s.Status != "succeeded" || s.Result == nil || s.Result.Text != fakeCodexDelivery+"\n" {
				t.Fatalf("native readonly result: %+v", s)
			}
			var cmd codexInvocation
			if err := fsutil.ReadJSON(filepath.Join(s.LogDir, "worker.command.json"), &cmd); err != nil {
				t.Fatal(err)
			}
			want := []string{program, "exec", "-s", "read-only", "-c", `approval_policy="never"`, "-"}
			if cmd.ReadOnlyGuard != tc.guard || !slices.Equal(cmd.Argv, want) {
				t.Fatalf("native readonly invocation: %+v, want %s and %v", cmd, tc.guard, want)
			}
			assertFile(t, filepath.Join(f.project, "answer.txt"), "original")
		})
	}
}

func testCodexSessionFailure(t *testing.T, binary string) {
	for mode, reason := range map[string]string{
		"fails":       "session was removed by Codex",
		"failed-turn": "Codex could not finish the turn",
		"missing":     "thread.started",
		"invalid":     "thread.started",
		"mismatch":    "expected",
	} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, binary, "pass")
			configureFakeCodex(t, f, false)
			id := f.command(initialGoal, "--wait", "run", "--write")
			first := f.state(id)
			checkCodexTask(t, first, "")
			checkSourceHistory := captureResumeSource(t, f, id)
			t.Setenv("BIU_TEST_CODEX_MODE", mode)
			f.reject(initialGoal, reason, "--wait", "run", "--write", "--resume", id)
			ids := f.taskIDs()
			if len(ids) != 2 {
				t.Fatalf("native failure created more than one attempt: %v", ids)
			}
			next := ids[0]
			if next == id {
				next = ids[1]
			}
			s := f.state(next)
			if s.Status != "failed" || s.SessionID != "" || s.ResumeFrom != id || !strings.Contains(s.Reason, reason) {
				t.Fatal(s)
			}
			checkSourceHistory()
			f.reject(initialGoal, "resume source", "--wait", "run", "--write", "--resume", id)
			assertFile(t, filepath.Join(f.control, "codex.calls"), "fresh\nresume "+first.SessionID+"\n")
			if mode == "fails" {
				assertFile(t, filepath.Join(s.LogDir, "worker.stderr.log"), "fixture call: resume "+first.SessionID+"\nnative failure log\n")
			}
		})
	}

	t.Run("empty delivery cannot become a usable native session", func(t *testing.T) {
		f := newFixture(t, binary, "pass")
		configureFakeCodex(t, f, false)
		t.Setenv("BIU_TEST_CODEX_MODE", "empty-delivery")
		f.reject(initialGoal, "", "--wait", "run", "--write")
		s := f.onlyTask()
		if s.Status != "failed" || s.SessionID != "" {
			t.Fatal(s)
		}
		f.reject(initialGoal, "resume source", "--wait", "run", "--write", "--resume", s.TaskID)
		assertFile(t, filepath.Join(f.control, "codex.calls"), "fresh\n")
	})
}

func testResumeRejections(t *testing.T, binary string) {
	for _, kind := range []string{"deleted source", "different working directory", "different readonly scope",
		"cross mode", "changed configuration", "changed executable path", "different Worker", "one-shot", "running", "stopped"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "different readonly scope" {
				requireMacSandbox(t)
			}
			f := newFixture(t, binary, "pass")
			call := "fresh\n"
			ephemeral := kind == "one-shot"
			if ephemeral {
				call = "one-shot\n"
			}
			configureFakeCodex(t, f, ephemeral)
			var executableAlias, replacement string
			if kind == "changed executable path" {
				executableAlias = filepath.Join(f.control, "codex")
				original := filepath.Join(f.control, "original", "codex")
				replacement = filepath.Join(f.control, "replacement", "codex")
				for _, path := range []string{original, replacement} {
					if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Rename(executableAlias, original); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(original, replacement); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(original, executableAlias); err != nil {
					t.Fatal(err)
				}
			}

			mode, input := "--write", initialGoal
			if kind == "different readonly scope" {
				mode = "--readonly"
				call = ""
				reviewDir := filepath.Join(f.control, "review scope")
				if err := os.Mkdir(reviewDir, 0700); err != nil {
					t.Fatal(err)
				}
				input = fmt.Sprintf(`{"goal":"gather evidence","repositories":[".",%q]}`, reviewDir)
			}
			var id string
			if kind == "running" || kind == "stopped" {
				t.Setenv("BIU_TEST_CODEX_MODE", "hold")
				id = f.start(initialGoal, mode)
				f.wait(id, func(s taskStatus) bool {
					got, _ := os.ReadFile(filepath.Join(f.control, "codex.calls"))
					return s.Status == "running" && string(got) == call
				})
				if kind == "stopped" {
					f.command("", "stop", id)
				}
			} else {
				id = f.command(input, "--wait", "run", mode)
			}

			path := filepath.Join(f.home, "config.json")
			var cfg worker.Config
			if err := fsutil.ReadJSON(path, &cfg); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "deleted source":
				f.command("", "delete", id)
			case "different working directory":
				f.project = f.control
			case "different readonly scope":
				input = initialGoal
			case "cross mode":
				mode = "--readonly"
			case "changed configuration":
				argv := cfg.Workers[0].Command
				cfg.Workers[0].Command = slices.Insert(argv, len(argv)-1, "--strict-config")
			case "changed executable path":
				if err := os.Remove(executableAlias); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(replacement, executableAlias); err != nil {
					t.Fatal(err)
				}
			case "different Worker":
				clone := cfg.Workers[0]
				clone.Name = "other"
				cfg.Workers = append(cfg.Workers, clone)
				input = `{"goal":"make answer.txt correct and test it","worker":"other"}`
			}
			if err := fsutil.WriteJSON(path, cfg); err != nil {
				t.Fatal(err)
			}
			before := f.taskIDs()
			reason := "resume source"
			if kind == "changed executable path" {
				reason = "worker executable has changed"
			}
			f.reject(input, reason, "--wait", "run", mode, "--resume", id)
			if got := f.taskIDs(); !slices.Equal(got, before) {
				t.Fatalf("invalid resume created tasks: before=%v after=%v", before, got)
			}
			if call == "" {
				assertAbsent(t, filepath.Join(f.control, "codex.calls"))
			} else {
				assertFile(t, filepath.Join(f.control, "codex.calls"), call)
			}
		})
	}
}

func testConcurrentResume(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	configureFakeCodex(t, f, false)
	donor := f.command(initialGoal, "--wait", "run", "--write")
	s := f.state(donor)
	t.Setenv("BIU_TEST_CODEX_MODE", "hold")
	type attempt struct {
		output string
		err    error
	}
	start := make(chan struct{})
	attempts := make(chan attempt, 2)
	for range 2 {
		go func() {
			<-start
			out, err := f.run(initialGoal, "run", "--write", "--resume", donor)
			attempts <- attempt{strings.TrimSpace(out), err}
		}()
	}
	close(start)
	var successor string
	var rejected []attempt
	for range 2 {
		got := <-attempts
		if got.err == nil {
			f.cleanupTask(got.output)
			successor = got.output
		} else {
			rejected = append(rejected, got)
		}
	}
	if successor == "" || len(rejected) != 1 || !strings.Contains(rejected[0].output, "resume source") {
		t.Fatalf("concurrent resumes must claim one successor, got success %q, rejections %+v", successor, rejected)
	}
	f.wait(successor, func(s taskStatus) bool {
		raw, _ := os.ReadFile(filepath.Join(f.control, "codex.calls"))
		return s.Status == "running" && strings.Contains(string(raw), "resume")
	})
	f.command("", "stop", successor)
	f.command("", "delete", successor)
	f.reject(initialGoal, "resume source", "--wait", "run", "--write", "--resume", donor)
	assertFile(t, filepath.Join(f.control, "codex.calls"), "fresh\nresume "+s.SessionID+"\n")
}

func TestCodexWorkerHelper(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if i < 0 || i+1 == len(os.Args) || os.Args[i+1] != "exec" {
		return
	}
	args := os.Args[i+1:]
	var input workerInput
	if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
		panic(err)
	}
	call, resumeID := "one-shot", ""
	if slices.Contains(args, "--json") {
		call = "fresh"
		if i := slices.Index(args, "resume"); i >= 0 {
			resumeID = args[i+1]
			call = "resume " + resumeID
		}
	}
	fmt.Fprintln(os.Stderr, "fixture call: "+call)
	mode := os.Getenv("BIU_TEST_CODEX_MODE")
	if input.Mode == "write" {
		calls, err := os.OpenFile(os.Getenv("BIU_TEST_CODEX_CALLS"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600)
		if err != nil {
			panic(err)
		}
		fmt.Fprintln(calls, call)
		calls.Close()
	}
	if call == "one-shot" {
		if mode == "native-readonly-args" {
			want := []string{"exec", "-s", "read-only", "-c", `approval_policy="never"`, "-"}
			if !slices.Equal(args, want) {
				panic(fmt.Sprintf("native readonly CLI received %v, want %v", args, want))
			}
			assertFile(t, "answer.txt", "original")
		}
		fmt.Println(fakeCodexDelivery)
		os.Exit(0)
	}

	delivery := fakeCodexDelivery
	switch mode {
	case "implement":
		writeTestFile("answer.txt", "broken")
	case "review":
		assertFile(t, "answer.txt", "broken")
		delivery = fakeReviewDelivery
	case "repair":
		assertFile(t, "answer.txt", "broken")
		if !strings.Contains(input.Feedback, "Reproduce with cat answer.txt") || !strings.Contains(input.Feedback, "Expected fixed, actual broken") || input.ResumeFrom == "" || resumeID == "" {
			panic(fmt.Sprintf("missing repair context: %+v", input))
		}
		writeTestFile("answer.txt", "fixed")
		assertFile(t, "answer.txt", "fixed")
		delivery = fakeRepairDelivery
	case "recheck":
		assertFile(t, "answer.txt", "fixed")
		delivery = fakeRecheckDelivery
	case "readonly-guard":
		if err := os.WriteFile("answer.txt", []byte("modified"), 0600); err == nil {
			panic("readonly CLI was able to modify the project")
		}
	case "hold":
		release := filepath.Join(filepath.Dir(os.Getenv("BIU_TEST_CODEX_CALLS")), "release-codex")
		for {
			if _, err := os.Stat(release); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	case "fails":
		fmt.Println(`{"type":"turn.failed","error":{"message":"session was removed by Codex"}}`)
		fmt.Fprintln(os.Stderr, "native failure log")
		os.Exit(8)
	}

	id := resumeID
	if id == "" || mode == "mismatch" {
		digest := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", input.TaskID, input.Round)))
		id = fmt.Sprintf("%x-%x-%x-%x-%x", digest[:4], digest[4:6], digest[6:8], digest[8:10], digest[10:16])
	}
	if mode == "invalid" {
		id = "not-a-uuid"
	}
	if mode != "missing" {
		fmt.Printf("{\"type\":\"thread.started\",\"thread_id\":%q}\n", id)
	}
	if mode == "failed-turn" {
		fmt.Println(`{"type":"turn.failed","error":{"message":"Codex could not finish the turn"}}`)
	} else {
		fmt.Println(`{"type":"error","message":"reconnecting"}`)
		fmt.Println(`{"type":"turn.completed","usage":{"input_tokens":4100,"cached_input_tokens":3200,"output_tokens":55}}`)
	}
	reply := delivery + "\n"
	if mode == "empty-delivery" {
		reply = " \t\n"
	}
	if err := os.WriteFile(args[slices.Index(args, "-o")+1], []byte(reply), 0600); err != nil {
		panic(err)
	}
	os.Exit(0)
}
