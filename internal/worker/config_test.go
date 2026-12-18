package worker

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestWorkerSelection(t *testing.T) {
	cfg := Config{Workers: []Definition{{Name: "one", Command: []string{"agent", "{sandbox}", "{action}"}}}, DefaultWorker: "one"}
	frozen, name, err := cfg.ForTask("", ModeReadonly)
	if err != nil || name != "one" || len(frozen.Workers) != 1 {
		t.Fatalf("frozen %+v: %v", frozen, err)
	}
	for mode, want := range map[string]string{"readonly": "agent read-only readonly", "write": "agent workspace-write write"} {
		if got := strings.Join(frozen.Workers[0].CommandFor(mode), " "); got != want {
			t.Errorf("%s: got %q, want %q", mode, got, want)
		}
	}
	if _, _, err := cfg.ForTask("missing", ModeWrite); err == nil {
		t.Fatal("unknown override accepted")
	}
	cfg.DefaultWorker = "missing"
	if _, _, err := cfg.ForTask("one", ModeWrite); err == nil {
		t.Fatal("unknown default accepted")
	}
	cfg.DefaultWorker = "one"
	cfg.Workers = append(cfg.Workers, cfg.Workers[0])
	if _, _, err := cfg.ForTask("", ModeWrite); err == nil {
		t.Fatal("duplicate name accepted")
	}
}

func TestWorkerModeDefaults(t *testing.T) {
	for _, tc := range []struct {
		name, mode, readonly, write, requested, want, errorField string
	}{
		{name: "readonly default", mode: ModeReadonly, readonly: "reader", write: "writer", want: "reader"},
		{name: "write default", mode: ModeWrite, readonly: "reader", write: "writer", want: "writer"},
		{name: "readonly fallback", mode: ModeReadonly, write: "writer", want: "common"},
		{name: "write fallback", mode: ModeWrite, readonly: "reader", want: "common"},
		{name: "named Worker", mode: ModeWrite, readonly: "reader", write: "writer", requested: "reader", want: "reader"},
		{name: "invalid readonly reference", mode: ModeWrite, readonly: "missing", requested: "writer", errorField: "default_readonly_worker"},
		{name: "invalid write reference", mode: ModeReadonly, write: "missing", errorField: "default_write_worker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{
				DefaultWorker:         "common",
				DefaultReadonlyWorker: tc.readonly,
				DefaultWriteWorker:    tc.write,
				Workers: []Definition{
					{Name: "common", Command: []string{"agent"}},
					{Name: "reader", Command: []string{"agent"}},
					{Name: "writer", Command: []string{"agent"}},
				},
			}
			frozen, name, err := cfg.ForTask(tc.requested, tc.mode)
			if tc.errorField != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errorField) {
					t.Fatalf("error = %v, want invalid %s reference", err, tc.errorField)
				}
				return
			}
			if err != nil || name != tc.want || len(frozen.Workers) != 1 || frozen.Workers[0].Name != tc.want {
				t.Fatalf("selected %q from %+v, want %q (%v)", name, frozen.Workers, tc.want, err)
			}
		})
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
		if resume, err := (Definition{Command: command}).SessionFor("codex"); err == nil || resume {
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
		cfg, err := ReadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := cfg.Workers[0].SessionFor(resolved); got != tc.want || (err != nil) != tc.invalid {
			t.Errorf("session preparation for %q %q%s = %v, %v; want resume=%v invalid=%v", resolved, command, tc.field, got, err, tc.want, tc.invalid)
		}
	}
}

func TestWorkerConfigExamples(t *testing.T) {
	const codexModel = "gpt-6.2-sol"
	const traeModel = "deepseek-v4.1-flash-1214"
	type workerExample struct {
		name, program, model, effort string
		profile                      string
	}
	codex := workerExample{name: "codex-worker", program: "codex"}
	codexCustom := workerExample{name: "codex-worker", program: "codex", model: codexModel, effort: "medium"}
	trae := workerExample{name: "traecli-worker", program: "traecli"}
	traeCustom := workerExample{name: "traecli-worker", program: "traecli", model: traeModel, effort: "max"}
	dsh := workerExample{name: "dsh-worker", program: "dsh"}
	dshCustom := workerExample{name: "dsh-magpie-worker", program: "dsh", profile: "magpie"}

	check := func(t *testing.T, cfg Config, requested string, want workerExample) {
		t.Helper()
		selected, name, err := cfg.ForTask(requested, ModeReadonly)
		if err != nil || name != want.name || len(selected.Workers) != 1 {
			t.Fatalf("select %q: wanted %s, got %q (%v)", requested, want.name, name, err)
		}
		worker := selected.Workers[0]
		if got := worker.Command[0]; got != want.program {
			t.Fatalf("worker %q command: got %q, want %q", name, got, want.program)
		}
		if resumes, err := worker.SessionFor(want.program); err != nil || !resumes {
			t.Fatalf("worker %q must enable native resume: %v (%v)", name, resumes, err)
		}
		if want.program == "dsh" {
			prefix := []string{"dsh", "headless"}
			if want.profile != "" {
				prefix = []string{"dsh", "--profile", want.profile}
			}
			if !slices.Equal(worker.Command[:len(prefix)], prefix) {
				t.Fatalf("worker %q command must select %v, got %v", name, prefix, worker.Command)
			}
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
		{"config.json", dsh},
		{"custom.json", dshCustom},
	} {
		path := filepath.Join("profiles", example.worker.program, example.file)
		t.Run(path, func(t *testing.T) {
			cfg, err := ReadConfig(filepath.Join("..", "..", path))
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
		doc, err := os.ReadFile("../../README.md")
		if err != nil {
			t.Fatal(err)
		}
		blocks := strings.Split(strings.ReplaceAll(string(doc), "\r\n", "\n"), "\n```json\n")
		for _, example := range []struct {
			name    string
			workers []workerExample
		}{
			{"Codex, TRAE CLI and dsh", []workerExample{codex, traeCustom, dshCustom}},
			{"two TRAE CLI workers", []workerExample{
				{name: "trae-fast-worker", program: "traecli", model: traeModel, effort: "medium"},
				{name: "trae-pro-worker", program: "traecli", model: codexModel, effort: "high"},
			}},
		} {
			t.Run(example.name, func(t *testing.T) {
				var matching []string
				for _, block := range blocks[1:] {
					body, _, closed := strings.Cut(block, "\n```")
					if closed && strings.Contains(body, `"workers"`) &&
						strings.Contains(body, fmt.Sprintf("%q", example.workers[0].name)) {
						matching = append(matching, body)
					}
				}
				if len(matching) != 1 {
					t.Fatalf("expected one configuration JSON block with worker %q, got %d", example.workers[0].name, len(matching))
				}
				path := filepath.Join(t.TempDir(), "config.json")
				writeTestFile(path, matching[0])
				cfg, err := ReadConfig(path)
				if err != nil {
					t.Fatal(err)
				}
				if len(cfg.Workers) != len(example.workers) {
					t.Fatalf("expected %d configured workers, got %d", len(example.workers), len(cfg.Workers))
				}
				check(t, cfg, "", example.workers[0])
				for _, worker := range example.workers[1:] {
					check(t, cfg, worker.name, worker)
				}
			})
		}
	})
}

func TestWorkerConfigRejectsOldSessionFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, field := range []string{"session", "write_session", "resume"} {
		writeTestFile(path, fmt.Sprintf(`{"default_worker":"a","workers":[{"name":"a","command":["tool"],%q:null}]}`, field))
		if _, err := ReadConfig(path); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("unknown field %q", field)) ||
			!strings.Contains(err.Error(), "supports_resume") {
			t.Errorf("obsolete %q should produce a migration error: %v", field, err)
		}
	}
}
