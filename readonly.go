package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const installedCodex = "/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"

type readOnlyCommand struct {
	argv  []string
	guard string
	trae  bool
}

func protectReadOnly(argv, repositories []string, scratch string, session *codexTurn) (readOnlyCommand, error) {
	for _, repo := range repositories {
		path, err := filepath.EvalSymlinks(repo)
		if err != nil {
			return readOnlyCommand{}, err
		}
		if path != repo {
			return readOnlyCommand{}, fmt.Errorf("read-only directory changed: %s now resolves to %s", repo, path)
		}
		if within(repo, scratch) {
			return readOnlyCommand{}, fmt.Errorf("temporary directory is inside read-only repository %s", repo)
		}
	}
	program, err := filepath.EvalSymlinks(argv[0])
	if err != nil {
		return readOnlyCommand{}, err
	}
	if program == installedCodex {
		if cmd, ok := codexReadOnlyArgs(argv); ok {
			stateDir := os.Getenv("CODEX_HOME")
			if stateDir == "" {
				userDir, err := os.UserHomeDir()
				if err != nil {
					return readOnlyCommand{}, err
				}
				stateDir = filepath.Join(userDir, ".codex")
			}
			if !filepath.IsAbs(stateDir) {
				stateDir = filepath.Join(repositories[0], stateDir)
			}
			stateDir, err := canonicalPath(stateDir)
			if err != nil {
				return readOnlyCommand{}, err
			}
			for _, repo := range repositories {
				if within(repo, stateDir) {
					return readOnlyCommand{}, fmt.Errorf("Codex state directory is inside read-only repository %s", repo)
				}
			}
			cmd[0] = program
			if session != nil {
				cmd = session.command(cmd)
			}
			return readOnlyCommand{argv: cmd, guard: "codex-read-only"}, nil
		}
	}
	if runtime.GOOS != "darwin" {
		return readOnlyCommand{}, errors.New("no supported read-only worker guard")
	}
	var traeUserDir string
	if userDir, err := os.UserHomeDir(); err == nil {
		installedTrae, err := filepath.EvalSymlinks(filepath.Join(userDir, ".local", "share", "traex", "current", "traex"))
		if err == nil && program == installedTrae {
			cmd, ok := traeReadOnlyArgs(argv, repositories[0])
			if !ok {
				return readOnlyCommand{}, errors.New("unsupported read-only TRAE exec arguments")
			}
			argv = cmd
			argv[0] = program
			traeUserDir = userDir
		}
	}
	if session != nil {
		if traeUserDir == "" {
			var ok bool
			argv, ok = codexReadOnlyArgs(argv)
			if !ok {
				return readOnlyCommand{}, errors.New("unsupported read-only Codex session arguments")
			}
		}
		argv = session.command(argv)
	}
	const profile = `(version 1) (allow default) (deny file-write*) (allow file-write* (subpath (param "WORKER_SCRATCH"))) (allow file-write-data (literal "/dev/null"))`
	environment := []string{"TMPDIR=" + scratch}
	if traeUserDir != "" {
		environment, err = prepareTraeRuntime(traeUserDir, scratch)
		if err != nil {
			return readOnlyCommand{}, fmt.Errorf("prepare TRAE runtime: %w", err)
		}
	}
	cmd := []string{"/usr/bin/sandbox-exec", "-D", "WORKER_SCRATCH=" + scratch, "-p", profile, "/usr/bin/env"}
	cmd = append(cmd, environment...)
	return readOnlyCommand{argv: append(cmd, argv...), guard: "macos-sandbox", trae: traeUserDir != ""}, nil
}

func codexReadOnlyArgs(argv []string) ([]string, bool) {
	if len(argv) < 5 || argv[1] != "exec" || argv[len(argv)-1] != "-" {
		return nil, false
	}
	options := argv[2 : len(argv)-1]
	readOnly := false
	for len(options) > 0 {
		switch options[0] {
		case "--ephemeral", "--skip-git-repo-check", "--ignore-user-config", "--ignore-rules":
			options = options[1:]
		case "-s", "--sandbox":
			if readOnly || len(options) < 2 || options[1] != "read-only" {
				return nil, false
			}
			readOnly = true
			options = options[2:]
		case "-m", "--model":
			if len(options) < 2 || options[1] == "" || strings.HasPrefix(options[1], "-") {
				return nil, false
			}
			options = options[2:]
		case "-c", "--config":
			if len(options) < 2 || (!strings.HasPrefix(options[1], "model_reasoning_effort=") && options[1] != `approval_policy="never"`) {
				return nil, false
			}
			options = options[2:]
		default:
			return nil, false
		}
	}
	if !readOnly {
		return nil, false
	}
	cmd := append([]string(nil), argv[:len(argv)-1]...)
	for _, arg := range []string{"--ephemeral", "--ignore-user-config", "--ignore-rules"} {
		if !slices.Contains(cmd, arg) {
			cmd = append(cmd, arg)
		}
	}
	return append(cmd, "--disable", "hooks", "--disable", "shell_snapshot", "-c", `approval_policy="never"`, "-"), true
}

func traeReadOnlyArgs(argv []string, cwd string) ([]string, bool) {
	cmd, ok := codexReadOnlyArgs(argv)
	if !ok {
		return nil, false
	}
	quotedCWD, _ := json.Marshal(cwd)
	trust := fmt.Sprintf(`projects={%s={trust_level="untrusted"}}`, quotedCWD)
	cmd = cmd[:len(cmd)-1]
	if !slices.Contains(cmd, "--skip-git-repo-check") {
		cmd = append(cmd, "--skip-git-repo-check")
	}
	return append(cmd, "--disable", "plugins", "--disable", "apps",
		"--disable", "browser_use", "--disable", "browser_use_external", "--disable", "in_app_browser",
		"--disable", "computer_use", "--disable", "skill_mcp_dependency_install",
		"-c", "project_root_markers=[]", "-c", trust, "-c", "check_for_update_on_startup=false", "-"), true
}

func prepareTraeRuntime(userDir, scratch string) ([]string, error) {
	// TRAE rejects adding its helper binaries to PATH when TMPDIR is the runtime directory.
	cli, tmp, shared := filepath.Join(scratch, "cli"), filepath.Join(scratch, "tmp"), filepath.Join(scratch, "shared")
	for _, dir := range []string{cli, tmp, shared} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return nil, err
		}
	}
	if err := linkTraeLogin(userDir, cli); err != nil {
		return nil, err
	}
	return []string{"-u", "TRAECLI_EXEC_SERVER_URL", "TMPDIR=" + tmp, "TRAE_HOME=" + shared,
		"TRAECLI_HOME=" + cli, "TRAE_SQLITE_HOME=" + cli}, nil
}

func linkTraeLogin(userDir, scratch string) error {
	cliDir := os.Getenv("TRAECLI_HOME")
	if cliDir == "" {
		sharedDir := os.Getenv("TRAE_HOME")
		if sharedDir == "" {
			sharedDir = filepath.Join(userDir, ".trae")
		}
		cliDir = filepath.Join(sharedDir, "cli")
	}
	auth, err := filepath.Abs(filepath.Join(cliDir, "auth.json"))
	if err != nil {
		return err
	}
	info, err := os.Stat(auth)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("locate TRAE login: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("TRAE login is not a regular file")
	}
	// The sandbox permits reading this link and denies writes to its target.
	return os.Symlink(auth, filepath.Join(scratch, "auth.json"))
}
