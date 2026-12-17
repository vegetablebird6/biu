//go:build !windows

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"biu/internal/fsutil"
	"biu/internal/worker"
)

const defectFeedback = `{"feedback":"Reproduce the original defect, correct answer.txt only, and run its original check."}`

func testRoundConflicts(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	configureFakeCodex(t, f, false)
	id := f.command(initialGoal, "--wait", "run", "--write")
	first := f.state(id)
	if first.Round != 1 || first.LogDir != string(f.dir(id)) {
		t.Fatalf("wrong first-round status: %+v", first)
	}
	f.reject("", "", "complete", id, "2")
	f.command("", "complete", id, "1")
	original := f.command("", "status", id)
	stored, err := os.ReadFile(f.dir(id).path("state.json"))
	if err != nil {
		t.Fatal(err)
	}
	f.command("", "complete", id, "1")
	for _, invalid := range []string{
		"", "null", "{}", `{"feedback":" "}`, `{"feedback":3}`, defectFeedback + "{}",
		`{"feedback":"fix it","goal":"replace original requirements"}`,
		`{"feedback":"fix it","worker":"another"}`,
		`{"feedback":"fix it","repositories":[".."]}`,
		`{"feedback":"fix it","mode":"readonly"}`,
	} {
		f.reject(invalid, "", "reopen", id, "1")
	}
	for _, invalid := range []string{"0", "-1", "next", "2"} {
		f.reject(defectFeedback, "", "reopen", id, invalid, "--fresh")
	}
	if got := f.command("", "status", id); got != original || f.state(id).Status != "completed" {
		t.Fatalf("invalid requests or a follow-up status query changed completed state:\n%s\n%s", original, got)
	}
	assertAbsent(t, f.dir(id).path("rounds"))
	assertFile(t, f.dir(id).path("state.json"), string(stored))
	assertFile(t, f.dir(id).path("worker.stdout.json"), fakeCodexDelivery+"\n")
	calls := filepath.Join(f.control, "codex.calls")
	assertFile(t, calls, "fresh\n")

	// The original authorization does not extend to another directory.
	f.cleanupTask(id)
	caller := f
	caller.project = f.control
	caller.reject(defectFeedback, "original working directory", "reopen", id, "1")
	t.Setenv("BIU_TEST_CODEX_MODE", "hold")
	type reply struct {
		out string
		err error
	}
	replies := make(chan reply, 2)
	for range 2 {
		go func() {
			out, err := f.run(defectFeedback, "reopen", id, "1")
			replies <- reply{strings.TrimSpace(out), err}
		}()
	}
	var launches, stale int
	for range 2 {
		r := <-replies
		if r.err == nil && r.out == id {
			launches++
		} else if r.err != nil && strings.Contains(r.out, "requested round 1") {
			stale++
		} else {
			t.Fatalf("unexpected reopen response: %+v", r)
		}
	}
	if launches != 1 || stale != 1 {
		t.Fatalf("concurrent reopens launched %d times and rejected %d as stale", launches, stale)
	}
	wantCalls := "fresh\nresume " + first.SessionID + "\n"
	active := f.wait(id, func(s taskStatus) bool {
		log, _ := os.ReadFile(calls)
		return s.Status == "running" && string(log) == wantCalls
	})
	nextLogs := f.dir(id).path("rounds", "2")
	if active.Round != 2 || active.LogDir != nextLogs || active.WorkDir != first.WorkDir || active.Mode != first.Mode {
		t.Fatalf("reopened task lost its work directory or current round: %+v", active)
	}
	f.reject("", "", "complete", id, "1")
	f.reject("", "", "complete", id, "2")
	f.reject(defectFeedback, "", "reopen", id, "2", "--fresh")
	f.reject("", "", "delete", id)
	f.command("", "stop", id)
	stopped := f.state(id)
	if stopped.Status != "stopped" || stopped.Round != 2 || stopped.LogDir != nextLogs {
		t.Fatalf("stop did not apply to the active round: %+v", stopped)
	}
	f.reject(defectFeedback, "", "reopen", id, "2")
	assertFile(t, f.dir(id).path("rounds", "1", "state.json"), string(stored))
	assertFile(t, f.dir(id).path("worker.stdout.json"), fakeCodexDelivery+"\n")
	assertPortableFile(t, filepath.Join(nextLogs, "worker.stderr.log"), "fixture call: resume "+first.SessionID)
	assertFile(t, calls, wantCalls)
	f.command("", "delete", id)
	assertAbsent(t, string(f.dir(id)))
}

func testReopenFailure(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	configureFakeCodex(t, f, false)
	id := f.command(initialGoal, "--wait", "run", "--write")
	original := f.state(id)
	firstInput := f.input(original)
	firstState, err := os.ReadFile(f.dir(id).path("state.json"))
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("BIU_TEST_CODEX_MODE", "fails")
	f.reject(defectFeedback, "session was removed by Codex", "--wait", "reopen", id, "1")
	failed := f.state(id)
	if failed.Status != "failed" || failed.Round != 2 || failed.SessionID != "" ||
		failed.ResumeFrom != id || failed.ResumeRound != 1 || failed.Result != nil {
		t.Fatalf("failed native resume was not recorded as one attempt in the original task: %+v", failed)
	}
	f.reject("", "", "complete", id, "2")
	f.reject(defectFeedback, "", "--wait", "reopen", id, "2")
	calls := filepath.Join(f.control, "codex.calls")
	assertFile(t, calls, "fresh\nresume "+original.SessionID+"\n")
	failedState, err := os.ReadFile(f.dir(id).path("state.json"))
	if err != nil {
		t.Fatal(err)
	}
	failedLog := "fixture call: resume " + original.SessionID + "\nnative failure log\n"
	assertFile(t, filepath.Join(failed.LogDir, "worker.stderr.log"), failedLog)

	t.Setenv("BIU_TEST_CODEX_MODE", "")
	if got := f.command(defectFeedback, "--wait", "reopen", id, "2", "--fresh"); got != id {
		t.Fatalf("fresh recovery created a new task %q instead of %q", got, id)
	}
	recovered := f.state(id)
	checkCodexTask(t, recovered, "")
	input := f.input(recovered)
	if recovered.Round != 3 || recovered.LogDir != f.dir(id).path("rounds", "3") ||
		recovered.SessionID == original.SessionID || recovered.ResumeFrom != "" ||
		!strings.HasPrefix(input.Goal, firstInput.Goal+"\n") || !strings.Contains(input.Goal, f.input(failed).Feedback) ||
		input.Feedback != f.input(failed).Feedback {
		t.Fatalf("fresh recovery lost its task or original goal: %+v, %+v", recovered, input)
	}
	assertFile(t, f.dir(id).path("rounds", "1", "state.json"), string(firstState))
	assertFile(t, f.dir(id).path("rounds", "2", "state.json"), string(failedState))
	assertFile(t, filepath.Join(failed.LogDir, "worker.stderr.log"), failedLog)
	assertFile(t, filepath.Join(original.LogDir, "worker.stdout.json"), fakeCodexDelivery+"\n")
	assertFile(t, calls, "fresh\nresume "+original.SessionID+"\nfresh\n")

	newID := f.command(`{"goal":"Add a separate report for monthly usage"}`, "--wait", "run", "--write")
	independent := f.state(newID)
	if newID == id || independent.Round != 1 || independent.SessionID == recovered.SessionID || independent.ResumeFrom != "" {
		t.Fatalf("independent work inherited the previous task or session: %+v", independent)
	}
	checkCodexTask(t, independent, "")
}

func testInterruptedReopen(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	configureFakeCodex(t, f, false)
	id := f.command(initialGoal, "--wait", "run", "--write")
	f.command("", "complete", id, "1")
	first := f.state(id)
	originalStatus := f.command("", "status", id)
	rounds := f.dir(id).path("rounds")
	if err := os.Mkdir(rounds, 0700); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(rounds, "2")
	const interrupted = `{"feedback":"input from interrupted staging that must be preserved"}` + "\n"
	target := filepath.Join(f.control, "unrelated")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	targetInput := filepath.Join(target, "worker.input.json")
	writeTestFile(targetInput, "outside the task\n")
	if err := os.Symlink(target, next); err != nil {
		t.Fatal(err)
	}
	f.reject(defectFeedback, "noncanonical directory", "--wait", "reopen", id, "1")
	if linked, err := os.Readlink(next); err != nil || linked != target {
		t.Fatalf("rejected reopen changed the round symlink: %q (%v)", linked, err)
	}
	if got := f.command("", "status", id); got != originalStatus {
		t.Fatalf("rejected reopen changed the current task: %s", got)
	}
	assertFile(t, targetInput, "outside the task\n")
	calls := filepath.Join(f.control, "codex.calls")
	assertFile(t, calls, "fresh\n")
	if err := os.Remove(next); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(next, 0700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(filepath.Join(next, "worker.input.json"), interrupted)
	if got := f.command(defectFeedback, "--wait", "reopen", id, "1"); got != id {
		t.Fatalf("interrupted reopen returned task %s, want %s", got, id)
	}
	recovered := f.state(id)
	checkCodexTask(t, recovered, first.SessionID)
	if recovered.Round != 2 || recovered.LogDir != next || f.input(recovered).Feedback == "" {
		t.Fatalf("interrupted reopen did not start the requested round: %+v", recovered)
	}
	assertFile(t, filepath.Join(first.LogDir, "worker.stdout.json"), fakeCodexDelivery+"\n")
	assertFile(t, calls, "fresh\nresume "+first.SessionID+"\n")

	archives, err := filepath.Glob(filepath.Join(rounds, ".interrupted-2-*", "logs", "worker.input.json"))
	if err != nil || len(archives) != 1 {
		t.Fatalf("expected one archive of the interrupted round, got %v (%v)", archives, err)
	}
	assertFile(t, archives[0], interrupted)
}

func testReopenWithoutResumeSupport(t *testing.T, binary string) {
	f := newFixture(t, binary, "pass")
	configureFakeCodex(t, f, false)
	id := f.command(initialGoal, "--wait", "run", "--write")
	f.command("", "complete", id, "1")
	original := f.command("", "status", id)
	path := filepath.Join(f.home, "config.json")
	var cfg worker.Config
	if err := fsutil.ReadJSON(path, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Workers[0].SupportsResume = false
	if err := fsutil.WriteJSON(path, cfg); err != nil {
		t.Fatal(err)
	}
	f.reject(defectFeedback, "reopen with --fresh", "reopen", id, "1")
	if got := f.command("", "status", id); got != original {
		t.Fatalf("rejected reopen changed the current task: %s", got)
	}
	assertAbsent(t, f.dir(id).path("session-successor"))
	calls := filepath.Join(f.control, "codex.calls")
	assertFile(t, calls, "fresh\n")
	if got := f.command(defectFeedback, "--wait", "reopen", id, "1", "--fresh"); got != id {
		t.Fatalf("fresh recovery created task %s instead of %s", got, id)
	}
	latest := f.state(id)
	if latest.Round != 2 || latest.Status != "succeeded" || latest.SessionID != "" || latest.ResumeFrom != "" {
		t.Fatalf("unexpected one-shot recovery: %+v", latest)
	}
	assertFile(t, f.dir(id).path("worker.stdout.json"), fakeCodexDelivery+"\n")
	assertFile(t, calls, "fresh\none-shot\n")
}
