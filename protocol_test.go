package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

func TestRequestUTF8BOM(t *testing.T) {
	const bom = "\ufeff"
	const value = "核对中文目标"
	for _, test := range []struct {
		name, field string
		read        func(io.Reader) (string, error)
	}{
		{"run", "goal", func(in io.Reader) (string, error) {
			r, err := readRequest(in)
			return r.Goal, err
		}},
		{"reopen", "feedback", readFeedback},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := fmt.Sprintf(`{%q:%q}`, test.field, value)
			got, err := test.read(iotest.OneByteReader(strings.NewReader(bom + body + "\r\n")))
			if err != nil || got != value {
				t.Fatalf("UTF-8 request with BOM: got %q (%v)", got, err)
			}
			for _, bad := range []struct{ input, diagnostic string }{
				{bom + bom + body, "invalid character"},
				{" " + bom + body, "invalid character"},
				{bom + strings.TrimSuffix(body, "}") + `,"extra":true}`, "unknown field"},
				{bom + body + body, "expected exactly one JSON object"},
			} {
				if _, err := test.read(strings.NewReader(bad.input)); err == nil || !strings.Contains(err.Error(), bad.diagnostic) {
					t.Errorf("invalid request %q: wanted %q, got %v", bad.input, bad.diagnostic, err)
				}
			}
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

func TestNativeReadOnlyArgs(t *testing.T) {
	for _, program := range []string{"codex", "traecli"} {
		argv := []string{program, "exec", "--skip-git-repo-check", "-s", "read-only", "-"}
		got, ok := nativeReadOnlyArgs(argv)
		want := append(slices.Clone(argv[:len(argv)-1]), "-c", `approval_policy="never"`, "-")
		if !ok || !slices.Equal(got, want) {
			t.Fatalf("unexpected native read-only command: %v, accepted=%v", got, ok)
		}
		argv = slices.Insert(argv, len(argv)-1, "-m", "sample-model", "-c", `model="other-model"`,
			"-c", `model_provider="Custom Provider"`, "-c", `model_reasoning_effort="provider-specific"`,
			"--ephemeral", "--ignore-user-config", "--ignore-rules", "-c", `approval_policy="never"`)
		got, ok = nativeReadOnlyArgs(argv)
		if !ok || !slices.Equal(got, argv) {
			t.Fatalf("explicit CLI settings changed: %v, accepted=%v", got, ok)
		}
	}
	for _, options := range [][]string{
		{"-m", "sample-model"},
		{"-s", "workspace-write"},
		{"-s", "read-only", "--sandbox", "workspace-write"},
		{"-s", "read-only", "--dangerously-bypass-approvals-and-sandbox"},
		{"-s", "read-only", "-c", "sandbox_mode=workspace-write"},
		{"-s", "read-only", "-c", `approval_policy="on-request"`},
		{"-s", "read-only", "--dangerously-bypass-hook-trust"},
		{"-s", "read-only", "-c", "mcp_servers.fake.command=/usr/bin/true"},
		{"-s", "read-only", "-c", `model_provider={name="custom"}`},
		{"-s", "read-only", "-c", "model=\"gpt\"\n[sandbox]"},
		{"-s", "read-only", "--remote", "http://localhost:9999"},
		{"-s", "read-only", "--cd", "elsewhere"},
	} {
		cmd := append(append([]string{"codex", "exec"}, options...), "-")
		if out, ok := nativeReadOnlyArgs(cmd); ok {
			t.Errorf("unexpected acceptance for %v: %v", cmd, out)
		}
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
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", userHome)
		t.Setenv("APPDATA", filepath.Join(userHome, "AppData"))
	}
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

func writeTestFile(path, contents string) {
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		panic(err)
	}
}

func TestCodexSessionCommandValidation(t *testing.T) {
	for _, option := range []string{"--last", "--json", "-o", "--worktree", "--remote", "-C", "resume"} {
		command := []string{"codex", "exec", "-s", "{sandbox}", option, "-"}
		if resume, err := (workerConfig{Command: command}).sessionFor("codex"); err == nil || resume {
			t.Errorf("Codex session command accepted %s", option)
		}
	}
}

func TestWorkerResumeConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	const resume = `,"supports_resume":true`
	const oneShot = `,"supports_resume":false`
	for _, tc := range []struct {
		program string
		args    []string
		field   string
		want    bool
		invalid bool
	}{
		{program: "codex", args: []string{"exec", "-s", "{sandbox}", "-"}, field: resume, want: true},
		{program: "codex", args: []string{"exec", "-s", "{sandbox}", "-"}, field: oneShot},
		{program: "codex", args: []string{"exec", "-s", "{sandbox}", "-"}},
		{program: "codex-x86_64-unknown-linux-musl", args: []string{"exec", "-s", "{sandbox}", "-"}, field: resume, want: true},
		{program: "traecli", args: []string{"exec", "--sandbox", "{sandbox}", "-"}, field: resume, want: true},
		{program: "traecli", args: []string{"exec", "--sandbox", "{sandbox}", "-"}, field: oneShot},
		{program: "traecli", args: []string{"exec", "--sandbox", "{sandbox}", "-"}},
		{program: "traex", args: []string{"exec", "--sandbox", "{sandbox}", "-"}, field: resume, want: true},
		{program: "other-cli", args: []string{"exec", "-s", "{sandbox}", "-"}},
		{program: "other-cli", args: []string{"exec", "-s", "{sandbox}", "-"}, field: resume, want: true},
		{program: "other-cli", args: []string{"configure", "--custom-flag"}},
		{program: "other-cli", args: []string{"configure", "--custom-flag"}, field: resume, invalid: true},
		{program: "codex", args: []string{"exec", "--ephemeral", "-s", "{sandbox}", "-"}},
		{program: "codex", args: []string{"exec", "--ephemeral", "-s", "{sandbox}", "-"}, field: resume, invalid: true},
		{program: "traex", args: []string{"exec", "--ephemeral", "-s", "{sandbox}", "-"}},
		{program: "traecli", args: []string{"exec", "--ephemeral", "-s", "{sandbox}", "-"}, field: resume, invalid: true},
		{program: "codex", args: []string{"exec", "--skip-git-repo-check", "-"}, invalid: true},
		{program: "codex", args: []string{"exec", "-s", "{sandbox}", "some prompt"}, invalid: true},
		{program: "codex", invalid: true},
	} {
		program := tc.program
		if runtime.GOOS == "windows" {
			program = strings.ToUpper(program) + ".EXE"
		}
		resolved := filepath.Join("bin", program)
		command := append([]string{tc.program}, tc.args...)
		encoded, err := json.Marshal(command)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(path, fmt.Sprintf(`{"default_worker":"a","workers":[{"name":"a","command":%s%s}]}`, encoded, tc.field))
		cfg, err := readUserConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := cfg.Workers[0].sessionFor(resolved); got != tc.want || (err != nil) != tc.invalid {
			t.Errorf("session preparation for %q %q%s = %v, %v; want resume=%v invalid=%v", resolved, command, tc.field, got, err, tc.want, tc.invalid)
		}
	}
}

func TestWorkerConfigExamples(t *testing.T) {
	const codexModel = "gpt-6.2-sol"
	const traeModel = "deepseek-v4.1-flash-1214"
	type workerExample struct {
		name, program, model, effort string
	}
	codex := workerExample{name: "codex-worker", program: "codex"}
	codexCustom := workerExample{"codex-worker", "codex", codexModel, "high"}
	trae := workerExample{name: "traecli-worker", program: "traecli"}
	traeCustom := workerExample{"traecli-worker", "traecli", traeModel, "high"}

	check := func(t *testing.T, cfg config, requested string, want workerExample) {
		t.Helper()
		selected, name, err := cfg.forTask(requested)
		if err != nil || name != want.name || len(selected.Workers) != 1 {
			t.Fatalf("select %q: wanted %s, got %q (%v)", requested, want.name, name, err)
		}
		worker := selected.Workers[0]
		if got := worker.Command[0]; got != want.program {
			t.Fatalf("worker %q command: got %q, want %q", name, got, want.program)
		}
		if resumes, err := worker.sessionFor(want.program); err != nil || !resumes {
			t.Fatalf("worker %q must enable native resume: %v (%v)", name, resumes, err)
		}
		var models, efforts []string
		for i, arg := range worker.Command[:len(worker.Command)-1] {
			value := worker.Command[i+1]
			switch arg {
			case "-m", "--model":
				models = append(models, value)
			case "-c", "--config":
				if key, setting, found := strings.Cut(value, "="); found {
					switch strings.TrimSpace(key) {
					case "model":
						models = append(models, setting)
					case "model_reasoning_effort":
						efforts = append(efforts, setting)
					}
				}
			}
		}
		if want.model == "" {
			if len(models) != 0 || len(efforts) != 0 {
				t.Errorf("worker %q overrides local model or effort: %q", name, worker.Command)
			}
		} else if !slices.Equal(models, []string{want.model}) || !slices.Equal(efforts, []string{fmt.Sprintf("%q", want.effort)}) {
			t.Errorf("worker %q: wanted model %q and %s effort, got %q", name, want.model, want.effort, worker.Command)
		}
	}
	for _, example := range []struct {
		file   string
		worker workerExample
	}{
		{"config.json", codex},
		{"custom.json", codexCustom},
		{"config.json", trae},
		{"custom.json", traeCustom},
	} {
		path := filepath.Join("profiles", example.worker.program, example.file)
		t.Run(path, func(t *testing.T) {
			cfg, err := readUserConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if len(cfg.Workers) != 1 {
				t.Fatalf("expected one worker, got %d", len(cfg.Workers))
			}
			check(t, cfg, "", example.worker)
		})
	}
	t.Run("README", func(t *testing.T) {
		doc, err := os.ReadFile("README.md")
		if err != nil {
			t.Fatal(err)
		}
		blocks := strings.Split(strings.ReplaceAll(string(doc), "\r\n", "\n"), "\n```json\n")
		for _, example := range []struct {
			name          string
			first, second workerExample
		}{
			{"Codex and TRAE CLI", codex, traeCustom},
			{"two TRAE CLI workers",
				workerExample{"trae-fast-worker", "traecli", traeModel, "medium"},
				workerExample{"trae-pro-worker", "traecli", codexModel, "high"}},
		} {
			t.Run(example.name, func(t *testing.T) {
				var matching []string
				for _, block := range blocks[1:] {
					body, _, closed := strings.Cut(block, "\n```")
					if closed && strings.Contains(body, `"workers"`) &&
						strings.Contains(body, fmt.Sprintf("%q", example.first.name)) &&
						strings.Contains(body, fmt.Sprintf("%q", example.second.name)) {
						matching = append(matching, body)
					}
				}
				if len(matching) != 1 {
					t.Fatalf("expected one configuration JSON block with both workers, got %d", len(matching))
				}
				path := filepath.Join(t.TempDir(), "config.json")
				writeTestFile(path, matching[0])
				cfg, err := readUserConfig(path)
				if err != nil {
					t.Fatal(err)
				}
				if len(cfg.Workers) != 2 {
					t.Fatalf("expected two configured workers, got %d", len(cfg.Workers))
				}
				check(t, cfg, "", example.first)
				check(t, cfg, example.second.name, example.second)
			})
		}
	})
}

func TestWorkerConfigRejectsOldSessionFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, field := range []string{"session", "write_session", "resume"} {
		writeTestFile(path, fmt.Sprintf(`{"default_worker":"a","workers":[{"name":"a","command":["tool"],%q:null}]}`, field))
		if _, err := readUserConfig(path); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("unknown field %q", field)) ||
			!strings.Contains(err.Error(), "supports_resume") {
			t.Errorf("obsolete %q should produce a migration error: %v", field, err)
		}
	}
}

func TestHistoricalTaskCommand(t *testing.T) {
	source := task(t.TempDir())
	executable := "codex"
	if runtime.GOOS == "windows" {
		executable += ".exe"
	}
	stored := fmt.Sprintf(`{"worker":{"name":"old","command":["codex","exec","-s","{sandbox}","-"],"session":"codex"},"argv":[%q,"exec","-s","workspace-write","-"]}`, executable)
	path := source.path("config.json")
	writeTestFile(path, stored)
	worker := workerConfig{Name: "old", Command: []string{"codex", "exec", "-s", "{sandbox}", "-"}, SupportsResume: true}
	// Task snapshots with older session metadata remain readable on every platform.
	var old workerDispatch
	if err := readJSON(path, &old); err != nil || old.Worker.Name != worker.Name || !slices.Equal(old.Worker.Command, worker.Command) {
		t.Fatalf("old Worker snapshot unreadable: %+v, %v", old, err)
	}
	if err := checkResumeCommand(source, 1, worker, executable); err != nil {
		t.Fatalf("same historical Worker command rejected: %v", err)
	}
	if err := checkResumeCommand(source, 1, worker, filepath.Join("other", executable)); err == nil || !strings.Contains(err.Error(), "worker executable has changed") {
		t.Fatalf("old Worker snapshot should reject a different executable: %v", err)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != stored {
		t.Fatalf("old Worker snapshot changed: %s, %v", raw, err)
	}
}
