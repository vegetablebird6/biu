package worker

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"biu/internal/fsutil"
)

func TestMacOSNativeReadOnlyGuard(t *testing.T) {
	root, err := fsutil.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("TRAE_HOME", "")
	t.Setenv("TRAECLI_HOME", "")
	t.Setenv("CODEX_SQLITE_HOME", "")
	install := filepath.Join(root, "unrelated-checkout")
	release := filepath.Join(install, "releases", "test")
	program := filepath.Join(release, "launch-worker")
	alias := filepath.Join(root, "traecli")
	codexAlias := filepath.Join(root, "codex")
	project := filepath.Join(root, "worktree")
	repository := filepath.Join(project, "src")
	other := filepath.Join(root, "other")
	scratch := filepath.Join(root, "scratch")
	login := filepath.Join(root, ".trae", "cli")
	for _, path := range []string{release, repository, other, scratch, login} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", ".:"+repository+":/usr/bin")
	t.Setenv("DYLD_INSERT_LIBRARIES", filepath.Join(repository, "library.dylib"))
	runtimeEnv := []string{"NODE_OPTIONS", "NODE_PATH", "NODE_V8_COVERAGE", "NODE_COMPILE_CACHE", "NODE_REDIRECT_WARNINGS", "DYLD_INSERT_LIBRARIES"}
	checkRuntimeEnv := func(plan ReadOnlyCommand) {
		t.Helper()
		if !slices.Contains(plan.Env, "PATH=/usr/bin") {
			t.Errorf("%s should omit task PATH entries: %v", plan.Guard, plan.Env)
		}
		for _, name := range runtimeEnv {
			if !slices.Contains(plan.UnsetEnv, name) {
				t.Errorf("%s should unset %s", plan.Guard, name)
			}
		}
	}
	auth := filepath.Join(login, "auth.json")
	writeTestFile(auth, "fixture login")
	writeTestFile(filepath.Join(project, ".git"), "gitdir: test")
	writeTestFile(filepath.Join(install, ".git"), "gitdir: unrelated")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{alias, codexAlias} {
		if err := os.Symlink(program, link); err != nil {
			t.Fatal(err)
		}
	}
	argv := []string{program, "exec", "-s", "read-only", "-"}
	trae := Definition{Command: []string{alias, "exec", "-s", "{sandbox}", "-"}}
	scope := []string{repository, other}
	plan, err := trae.ProtectReadOnly(argv, scope, scratch, nil)
	if err != nil || plan.Guard != "trae-read-only" || !plan.Trae || plan.Argv[0] != program || slices.Contains(plan.Argv, "/usr/bin/sandbox-exec") {
		t.Fatalf("expected direct TRAE wrapper from an unrelated checkout: %+v, %v", plan, err)
	}
	checkRuntimeEnv(plan)
	wantBase := []string{program, "exec", "-s", "read-only", "-c", `approval_policy="never"`, "-"}
	if !slices.Equal(plan.Argv, wantBase) {
		t.Fatalf("native TRAE should add only the approval restriction: %v", plan.Argv)
	}
	if !slices.Contains(plan.Env, "TRAECLI_HOME="+login) || !slices.Contains(plan.Env, "TRAE_SQLITE_HOME="+scratch) ||
		!slices.Contains(plan.UnsetEnv, "TRAECLI_EXEC_SERVER_URL") {
		t.Fatalf("unexpected TRAE runtime plan: %+v", plan)
	}
	// Login stays in the user's original native CLI directory without staging the credential.
	if files, err := os.ReadDir(scratch); err != nil || len(files) != 0 {
		t.Errorf("guard wrote into scratch before launch: %v, %v", files, err)
	}
	if data, err := os.ReadFile(auth); err != nil || string(data) != "fixture login" {
		t.Fatalf("original CLI login changed: %q, %v", data, err)
	}

	if _, err := trae.ProtectReadOnly(append(slices.Clone(argv[:4]), "--dangerously-bypass-approvals-and-sandbox", "-"), scope, scratch, nil); err == nil {
		t.Error("dangerous arguments for a user-configured wrapper should fail")
	}
	const resumeID = "381b8467-e63d-443d-b0af-faf021f75915"
	lastMessage := filepath.Join(scratch, "last-message")
	for _, id := range []string{"", resumeID} {
		session := &Turn{ResumeID: id, LastMessage: lastMessage}
		got, err := trae.ProtectReadOnly(argv, scope, scratch, session)
		want := slices.Clone(plan.Argv[:len(plan.Argv)-1])
		want = append(want, "--json", "-o", lastMessage)
		if id != "" {
			want = append(want, "resume", id)
		}
		want = append(want, "-")
		if err != nil || !slices.Equal(got.Argv, want) || got.Guard != plan.Guard || !got.Trae ||
			!slices.Equal(got.Env, plan.Env) || !slices.Equal(got.UnsetEnv, plan.UnsetEnv) {
			t.Errorf("native read-only TRAE session %q: got %+v, %v; want %v with protections from %+v", id, got, err, want, plan)
		}
	}
	for _, dir := range []string{project, other} {
		t.Setenv("TRAECLI_HOME", filepath.Join(dir, "state"))
		for _, session := range []*Turn{nil, {ResumeID: resumeID, LastMessage: lastMessage}} {
			if _, err := trae.ProtectReadOnly(argv, scope, scratch, session); err == nil || !strings.Contains(err.Error(), "TRAECLI_HOME") {
				t.Errorf("TRAE state in worktree scope %s should fail with session %+v: %v", dir, session, err)
			}
		}
	}

	codexHome := filepath.Join(root, ".codex")
	t.Setenv("CODEX_HOME", codexHome)
	session := &Turn{ResumeID: resumeID, LastMessage: lastMessage}
	codex := Definition{Command: []string{codexAlias, "exec", "-s", "{sandbox}", "-"}}
	plan, err = codex.ProtectReadOnly(argv, scope, scratch, session)
	if err != nil || plan.Guard != "codex-read-only" || plan.Argv[0] != program || slices.Contains(plan.Argv, "/usr/bin/sandbox-exec") ||
		!slices.Contains(plan.Argv, session.ResumeID) || slices.Contains(plan.Argv, "--ephemeral") ||
		!slices.Contains(plan.Argv, `approval_policy="never"`) || !slices.Contains(plan.UnsetEnv, "CODEX_EXEC_SERVER_URL") {
		t.Fatalf("unexpected direct Codex resume plan: %+v, %v", plan, err)
	}
	checkRuntimeEnv(plan)
	t.Setenv("TRAECLI_HOME", "")
	for _, tc := range []struct{ alias, target, home string }{
		{"codex", "traex", "TRAE_HOME"},
		{"traecli", "codex", "CODEX_HOME"},
	} {
		t.Run(tc.alias+"-to-"+tc.target, func(t *testing.T) {
			target := filepath.Join(release, tc.target)
			if err := os.WriteFile(target, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(t.TempDir(), tc.alias)
			if err := os.Symlink(target, alias); err != nil {
				t.Fatal(err)
			}
			def := Definition{Command: []string{alias, "exec", "-s", "{sandbox}", "-"}}
			args, err := ResolveCommand(def.CommandFor(ModeReadonly), repository)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv(tc.home, filepath.Join(repository, "state"))
			if _, err := def.ProtectReadOnly(args, scope, scratch, nil); err == nil || !strings.Contains(err.Error(), tc.home) {
				t.Errorf("resolved CLI %q should check %s despite alias %q: %v", tc.target, tc.home, tc.alias, err)
			}
		})
	}
	for _, dir := range []string{repository, project, other} {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			for _, name := range []string{"codex", "traex"} {
				local := filepath.Join(dir, name)
				if err := os.WriteFile(local, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
					t.Fatal(err)
				}
				link := filepath.Join(root, filepath.Base(dir)+"-"+name)
				if err := os.Symlink(local, link); err != nil {
					t.Fatal(err)
				}
				for _, target := range []string{local, link} {
					argv[0] = target
					if _, err := (Definition{}).ProtectReadOnly(argv, scope, scratch, nil); err == nil || !strings.Contains(err.Error(), "worker executable") {
						t.Errorf("CLI in task scope %s should fail: %v", target, err)
					}
				}
			}
		})
	}
	argv[0] = program
	if generic, err := (Definition{}).ProtectReadOnly(argv, scope, scratch, nil); err != nil || generic.Guard != "macos-sandbox" || generic.Argv[0] != "/usr/bin/sandbox-exec" {
		t.Fatalf("expected system sandbox for generic Worker: %+v, %v", generic, err)
	}
}

func TestDSHNativeReadOnlyGuard(t *testing.T) {
	root, err := fsutil.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	install := filepath.Join(root, "custom-tools")
	program := filepath.Join(install, "custom-entry")
	runtimeDir := filepath.Join(root, "custom-runtime")
	repoRoot := filepath.Join(root, "worktree")
	repo := filepath.Join(repoRoot, "src")
	scratch := filepath.Join(root, "scratch")
	defaultDSHHome := filepath.Join(home, ".dsh")
	linkedNodeDir := filepath.Join(root, "linked-node")
	for _, path := range []string{install, runtimeDir, repo, scratch, defaultDSHHome, linkedNodeDir} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("DSH_HOME", "")
	t.Setenv("NODE_OPTIONS", "--require "+filepath.Join(repo, "inject.js"))
	t.Setenv("NODE_PATH", repo)
	t.Setenv("DYLD_INSERT_LIBRARIES", repo)
	writeTestFile(filepath.Join(install, ".git"), "gitdir: unrelated")
	writeTestFile(filepath.Join(repoRoot, ".git"), "gitdir: fixture")
	for name, script := range map[string]string{
		program:                           "#!/usr/bin/env node\n",
		filepath.Join(repo, "node"):       "#!/bin/sh\nexit 1\n",
		filepath.Join(runtimeDir, "node"): "#!/bin/sh\nprintf 'outside node'\n",
	} {
		if err := os.WriteFile(name, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(install, "dsh")
	linkedRepo := filepath.Join(root, "linked-worktree")
	for link, target := range map[string]string{
		alias:                                program,
		linkedRepo:                           repoRoot,
		filepath.Join(linkedNodeDir, "node"): filepath.Join(repo, "node"),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", strings.Join([]string{"", ".", "relative", repo, repoRoot, linkedRepo, linkedNodeDir, runtimeDir, "/usr/bin", ""}, ":"))
	argv := []string{alias, "headless", "--permission-mode", "read-only", "--approval-policy", "never", "-"}
	definition := Definition{Command: slices.Clone(argv)}
	definition.Command[3] = "{sandbox}"
	repositories := []string{repo}
	for _, session := range []*Turn{nil, {DSH: true}, {DSH: true, ResumeID: dshTestID}} {
		want := append([]string{program}, argv[1:]...)
		if session != nil {
			want = session.Command(want)
		}
		plan, err := definition.ProtectReadOnly(argv, repositories, scratch, session)
		if err != nil || plan.Guard != "dsh-read-only" || !slices.Equal(plan.Argv, want) ||
			!slices.Contains(plan.Env, "DSH_HOME="+defaultDSHHome) ||
			!slices.Contains(plan.Env, "PATH="+runtimeDir+":/usr/bin") ||
			!slices.Contains(plan.UnsetEnv, "NODE_OPTIONS") || !slices.Contains(plan.UnsetEnv, "NODE_PATH") ||
			!slices.Contains(plan.UnsetEnv, "DYLD_INSERT_LIBRARIES") {
			t.Fatalf("unexpected DSH guard: %+v, %v; want argv %v", plan, err, want)
		}
		cmd := exec.Command(plan.Argv[0], plan.Argv[1:]...)
		cmd.Dir, cmd.Env = repo, plan.Env
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != "outside node" {
			t.Fatalf("custom shebang used wrong runtime: %s (%v)", out, err)
		}
	}

	t.Run("linked executable in parent worktree", func(t *testing.T) {
		local := filepath.Join(repoRoot, "local-dsh")
		link := filepath.Join(install, "linked-dsh")
		writeTestFile(local, "#!/usr/bin/env node\n")
		if err := os.Symlink(local, link); err != nil {
			t.Fatal(err)
		}
		args := slices.Clone(argv)
		args[0] = link
		if _, err := definition.ProtectReadOnly(args, repositories, scratch, nil); err == nil || !strings.Contains(err.Error(), "worker executable") {
			t.Fatalf("DSH executable in task worktree accepted: %v", err)
		}
	})
	t.Run("linked scratch inside worktree", func(t *testing.T) {
		link := filepath.Join(root, "linked-scratch")
		if err := os.Symlink(repoRoot, link); err != nil {
			t.Fatal(err)
		}
		if _, err := definition.ProtectReadOnly(argv, repositories, link, nil); err == nil || !strings.Contains(err.Error(), "temporary directory") {
			t.Fatalf("in-worktree scratch was accepted: %v", err)
		}
	})

	t.Run("DSH home inside worktree", func(t *testing.T) {
		t.Setenv("DSH_HOME", filepath.Join(repoRoot, "state"))
		if _, err := definition.ProtectReadOnly(argv, repositories, scratch, nil); err == nil || !strings.Contains(err.Error(), "DSH_HOME is inside") {
			t.Fatalf("in-worktree DSH_HOME was accepted: %v", err)
		}
	})
	t.Run("system symlink ancestor of DSH home", func(t *testing.T) {
		dir, err := os.MkdirTemp("/tmp", "biu-dsh-home-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		t.Setenv("DSH_HOME", dir)
		physical, err := fsutil.Canonical(dir)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := definition.ProtectReadOnly(argv, repositories, scratch, nil)
		if err != nil || !slices.Contains(plan.Env, "DSH_HOME="+physical) {
			t.Fatalf("DSH_HOME under a system symlink ancestor failed: %+v, %v", plan, err)
		}
	})
	t.Run("symlinked DSH home", func(t *testing.T) {
		alias := filepath.Join(home, "dsh-home-alias")
		if err := os.Symlink(defaultDSHHome, alias); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DSH_HOME", alias)
		if _, err := definition.ProtectReadOnly(argv, repositories, scratch, nil); err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("DSH_HOME symlink was accepted: %v", err)
		}
	})
	t.Run("symlinked headless profile", func(t *testing.T) {
		profiles := filepath.Join(defaultDSHHome, "profiles")
		if err := os.Mkdir(profiles, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(repo, filepath.Join(profiles, "headless")); err != nil {
			t.Fatal(err)
		}
		if _, err := definition.ProtectReadOnly(argv, repositories, scratch, nil); err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("symlinked headless profile was accepted: %v", err)
		}
	})
}
