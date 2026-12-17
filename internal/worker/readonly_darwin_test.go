package worker

import (
	"os"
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
	install := filepath.Join(root, ".local", "share", "traex")
	release := filepath.Join(install, "releases", "test")
	program := filepath.Join(release, "traex")
	alias := filepath.Join(root, "traecli")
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
	auth := filepath.Join(login, "auth.json")
	writeTestFile(auth, "fixture login")
	writeTestFile(filepath.Join(project, ".git"), "gitdir: test")
	for target, link := range map[string]string{release: filepath.Join(install, "current"), program: alias} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	binary, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, binary, 0700); err != nil {
		t.Fatal(err)
	}
	if got := macOSNativeReadOnlyCLI(installedCodex); got != "codex" {
		t.Fatalf("desktop Codex installation recognized as %q", got)
	}
	argv := []string{alias, "exec", "-s", "read-only", "-"}
	scope := []string{repository, other}
	plan, err := ProtectReadOnly(argv, scope, scratch, nil)
	if err != nil || plan.Guard != "trae-read-only" || !plan.Trae || plan.Argv[0] != program || slices.Contains(plan.Argv, "/usr/bin/sandbox-exec") {
		t.Fatalf("expected direct native TRAE sandbox: %+v, %v", plan, err)
	}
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

	if _, err := ProtectReadOnly(append(slices.Clone(argv[:4]), "--dangerously-bypass-approvals-and-sandbox", "-"), scope, scratch, nil); err == nil {
		t.Error("dangerous arguments at a trusted installation should fail")
	}
	const resumeID = "381b8467-e63d-443d-b0af-faf021f75915"
	lastMessage := filepath.Join(scratch, "last-message")
	for _, id := range []string{"", resumeID} {
		session := &Turn{ResumeID: id, LastMessage: lastMessage}
		got, err := ProtectReadOnly(argv, scope, scratch, session)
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
			if _, err := ProtectReadOnly(argv, scope, scratch, session); err == nil || !strings.Contains(err.Error(), "TRAECLI_HOME") {
				t.Errorf("TRAE state in worktree scope %s should fail with session %+v: %v", dir, session, err)
			}
		}
	}

	codexHome := filepath.Join(root, ".codex")
	t.Setenv("CODEX_HOME", codexHome)
	session := &Turn{ResumeID: resumeID, LastMessage: lastMessage}
	plan, err = protectNativeReadOnly("codex", program, argv, scope, scratch, session)
	if err != nil || plan.Guard != "codex-read-only" || plan.Argv[0] != program || slices.Contains(plan.Argv, "/usr/bin/sandbox-exec") ||
		!slices.Contains(plan.Argv, session.ResumeID) || slices.Contains(plan.Argv, "--ephemeral") ||
		!slices.Contains(plan.Argv, `approval_policy="never"`) || !slices.Contains(plan.UnsetEnv, "CODEX_EXEC_SERVER_URL") {
		t.Fatalf("unexpected direct Codex resume plan: %+v, %v", plan, err)
	}
	if err := os.WriteFile(program, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := ProtectReadOnly(argv, scope, scratch, nil); err == nil || !strings.Contains(err.Error(), "native CLI executable") {
		t.Errorf("script replacing the expected executable should fail: %v", err)
	}

	for _, name := range []string{"codex", "traex"} {
		impostor := filepath.Join(repository, name)
		if err := os.WriteFile(impostor, binary, 0700); err != nil {
			t.Fatal(err)
		}
		argv[0] = impostor
		plan, err := ProtectReadOnly(argv, scope, scratch, nil)
		if err != nil || plan.Guard != "macos-sandbox" || plan.Argv[0] != "/usr/bin/sandbox-exec" {
			t.Fatalf("same-name executable outside trusted installation lacked system guard: %+v, %v", plan, err)
		}
		if !slices.Contains(plan.Argv, `approval_policy="never"`) || slices.Contains(plan.Argv, "--ignore-user-config") ||
			slices.Contains(plan.Argv, "--disable") {
			t.Fatalf("nonstandard CLI should only add the approval restriction inside the system sandbox: %+v", plan)
		}
	}
}
