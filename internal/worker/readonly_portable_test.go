package worker

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"biu/internal/fsutil"
)

func TestPortableReadOnlyPlan(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("portable read-only guard is for Linux and Windows")
	}
	root, err := fsutil.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	install := filepath.Join(root, "install")
	repo := filepath.Join(root, "repository")
	scratch := filepath.Join(root, "scratch")
	for _, dir := range []string{install, repo, scratch} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(filepath.Join(install, ".git"), "gitdir: unrelated")
	codexHome := filepath.Join(install, "codex-home")
	traeHome := filepath.Join(install, "trae-home")
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("CODEX_SQLITE_HOME", "")
	t.Setenv("TRAE_HOME", traeHome)
	t.Setenv("TRAECLI_HOME", "")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	for _, tc := range []struct {
		name, guard string
		variables   []string
	}{
		{"codex", "codex-read-only", []string{"CODEX_HOME=" + codexHome}},
		{"traecli", "trae-read-only", []string{"TRAE_HOME=" + traeHome, "TRAECLI_HOME=" + filepath.Join(traeHome, "cli"), "TRAE_SQLITE_HOME=" + scratch}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			program := filepath.Join(install, tc.name+suffix)
			if err := os.WriteFile(program, executable, 0700); err != nil {
				t.Fatal(err)
			}
			var session *Turn
			if tc.name == "codex" {
				session = &Turn{ResumeID: "381b8467-e63d-443d-b0af-faf021f75915", LastMessage: filepath.Join(scratch, "last-message")}
			}
			argv := []string{program, "exec", "-s", "read-only", "-"}
			plan, err := (Definition{}).ProtectReadOnly(argv, []string{repo}, scratch, session)
			if err != nil || plan.Guard != tc.guard || plan.Argv[0] != program {
				t.Fatalf("unexpected launch plan: %+v, %v", plan, err)
			}
			for _, flag := range []string{"read-only", `approval_policy="never"`} {
				if !slices.Contains(plan.Argv, flag) {
					t.Errorf("launch plan missing %s: %v", flag, plan.Argv)
				}
			}
			for _, flag := range []string{"--ignore-user-config", "--ignore-rules", "--disable", "--ephemeral"} {
				if slices.Contains(plan.Argv, flag) {
					t.Errorf("launch plan changed native CLI configuration with %s: %v", flag, plan.Argv)
				}
			}
			for _, variable := range tc.variables {
				if !slices.Contains(plan.Env, variable) {
					t.Errorf("launch plan missing environment %s: %v", variable, plan.Env)
				}
			}
			if runtime.GOOS == "windows" {
				want := windowsMXC
				if tc.name == "traecli" {
					want = windowsUnelevated
				}
				if !slices.Contains(plan.Argv, want) {
					t.Errorf("launch plan lacks %s: %v", want, plan.Argv)
				}
				argv = []string{program, "exec", "-s", "read-only", "-c", windowsUnelevated, "-"}
				explicit, err := (Definition{}).ProtectReadOnly(argv, []string{repo}, scratch, session)
				if err != nil || !slices.Contains(explicit.Argv, windowsUnelevated) || slices.Contains(explicit.Argv, windowsMXC) {
					t.Errorf("explicit native Windows sandbox was lost: %+v, %v", explicit, err)
				}
			}
			if session != nil {
				want := []string{"resume", session.ResumeID, "-"}
				if slices.Contains(plan.Argv, "--ephemeral") || !slices.Equal(plan.Argv[len(plan.Argv)-len(want):], want) ||
					!slices.Contains(plan.UnsetEnv, "CODEX_EXEC_SERVER_URL") {
					t.Fatalf("launch plan lost persistent Codex session: %v", plan.Argv)
				}
			} else if !slices.Contains(plan.UnsetEnv, "TRAECLI_EXEC_SERVER_URL") {
				t.Fatalf("launch plan lost one-shot TRAE restrictions: %+v", plan)
			}
		})
	}
	codex := filepath.Join(install, "codex"+suffix)
	argv := []string{codex, "exec", "-s", "read-only", "-"}
	t.Setenv("CODEX_HOME", filepath.Join(repo, "state"))
	if _, err := (Definition{}).ProtectReadOnly(argv, []string{repo}, scratch, nil); err == nil || !strings.Contains(err.Error(), "CODEX_HOME") {
		t.Fatalf("repository state directory should be rejected: %v", err)
	}
	argv[0] = filepath.Join(install, "traecli"+suffix)
	t.Setenv("TRAECLI_HOME", filepath.Join(repo, "state"))
	if _, err := (Definition{}).ProtectReadOnly(argv, []string{repo}, scratch, nil); err == nil || !strings.Contains(err.Error(), "TRAECLI_HOME") {
		t.Fatalf("repository TRAE state directory should be rejected: %v", err)
	}
	local := filepath.Join(repo, "codex"+suffix)
	if err := os.WriteFile(local, executable, 0700); err != nil {
		t.Fatal(err)
	}
	argv[0] = local
	if _, err := (Definition{}).ProtectReadOnly(argv, []string{repo}, scratch, nil); err == nil || !strings.Contains(err.Error(), "worker executable") {
		t.Fatalf("repository executable should be rejected: %v", err)
	}
	if err := os.WriteFile(codex, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	argv[0] = codex
	if _, err := (Definition{}).ProtectReadOnly(argv, []string{repo}, scratch, nil); err == nil || !strings.Contains(err.Error(), "native CLI executable") {
		t.Fatalf("script posing as native CLI should be rejected: %v", err)
	}
}

func TestReadOnlyRejectsUntrustedOverrides(t *testing.T) {
	for _, override := range []string{`windows.sandbox="disabled"`, `windows.sandbox="elevated"`, `model_reasoning_effort={level="xhigh"}`, "model_reasoning_effort=\"high\"\n[sandbox]"} {
		argv := []string{"codex", "exec", "-s", "read-only", "-c", override, "-"}
		if got, ok := nativeReadOnlyArgs(argv); ok {
			t.Errorf("unsafe override accepted: %v", got)
		}
	}
}

func TestCodexReadOnlySQLiteHome(t *testing.T) {
	root, err := fsutil.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(root, "worktree", "src")
	second := filepath.Join(root, "other")
	scratch := filepath.Join(root, "scratch")
	state := filepath.Join(root, "codex-home")
	for _, dir := range []string{first, second, scratch, state, filepath.Join(filepath.Dir(first), ".git")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CODEX_HOME", state)
	argv := []string{program, "exec", "-s", "read-only", "-"}
	scope := []string{first, second}
	for _, tc := range []struct{ name, path string }{
		{"relative", "sqlite"},
		{"worktree_parent", filepath.Join("..", "sqlite")},
		{"second_repository", filepath.Join(second, "sqlite")},
		{"symlink", filepath.Join(root, "alias", "sqlite")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "symlink" {
				if err := os.Symlink(second, filepath.Dir(tc.path)); err != nil {
					if runtime.GOOS == "windows" {
						t.Skipf("no permission to create Windows symlinks: %v", err)
					}
					t.Fatal(err)
				}
			}
			t.Setenv("CODEX_SQLITE_HOME", tc.path)
			if _, err := protectNativeReadOnly("codex", program, argv, scope, scratch, nil); err == nil || !strings.Contains(err.Error(), "CODEX_SQLITE_HOME") {
				t.Errorf("in-scope SQLite directory %q must fail: %v", tc.path, err)
			}
		})
	}
	t.Setenv("CODEX_SQLITE_HOME", filepath.Join("..", "..", "sqlite"))
	plan, err := protectNativeReadOnly("codex", program, argv, scope, scratch, nil)
	if err != nil || !slices.Contains(plan.Env, "CODEX_SQLITE_HOME="+filepath.Join(root, "sqlite")) {
		t.Errorf("expected canonical validated SQLite override: %+v, %v", plan, err)
	}
	t.Setenv("CODEX_SQLITE_HOME", "")
	plan, err = protectNativeReadOnly("codex", program, argv, scope, scratch, nil)
	if err != nil || !slices.Contains(plan.UnsetEnv, "CODEX_SQLITE_HOME") {
		t.Errorf("empty inherited SQLite override must be removed: %+v, %v", plan, err)
	}
}
