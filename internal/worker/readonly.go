package worker

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"biu/internal/fsutil"
)

const installedCodex = "/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"

type ReadOnlyCommand struct {
	Argv     []string
	Env      []string
	UnsetEnv []string
	Guard    string
	Trae     bool
}

func ProtectReadOnly(argv, repositories []string, scratch string, session *Turn) (ReadOnlyCommand, error) {
	for _, repo := range repositories {
		path, err := filepath.EvalSymlinks(repo)
		if err != nil {
			return ReadOnlyCommand{}, err
		}
		if path != repo {
			return ReadOnlyCommand{}, fmt.Errorf("read-only directory changed: %s now resolves to %s", repo, path)
		}
		if fsutil.Within(repo, scratch) {
			return ReadOnlyCommand{}, fmt.Errorf("temporary directory is inside read-only repository %s", repo)
		}
	}
	program, err := filepath.EvalSymlinks(argv[0])
	if err != nil {
		return ReadOnlyCommand{}, err
	}
	if runtime.GOOS != "darwin" {
		return protectPortableReadOnly(program, argv, repositories, scratch, session)
	}
	if cli := macOSNativeReadOnlyCLI(program); cli != "" {
		return protectNativeReadOnly(cli, program, argv, repositories, scratch, session)
	}
	var unsetEnv []string
	if session != nil || nativeCLIName(program) != "" {
		var ok bool
		argv, ok = nativeReadOnlyArgs(argv)
		if !ok {
			return ReadOnlyCommand{}, errors.New("unsupported read-only exec arguments")
		}
		unsetEnv = []string{"CODEX_EXEC_SERVER_URL", "TRAECLI_EXEC_SERVER_URL"}
	}
	if session != nil {
		argv = session.Command(argv)
	}
	const profile = `(version 1) (allow default) (deny file-write*) (allow file-write* (subpath (param "WORKER_SCRATCH"))) (allow file-write-data (literal "/dev/null"))`
	cmd := []string{"/usr/bin/sandbox-exec", "-D", "WORKER_SCRATCH=" + scratch, "-p", profile, "/usr/bin/env", "TMPDIR=" + scratch}
	return ReadOnlyCommand{Argv: append(cmd, argv...), UnsetEnv: unsetEnv, Guard: "macos-sandbox"}, nil
}

func macOSNativeReadOnlyCLI(program string) string {
	if program == installedCodex {
		return "codex"
	}
	userDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	installDir, err := filepath.EvalSymlinks(filepath.Join(userDir, ".local", "share", "traex"))
	if err != nil {
		return ""
	}
	installedTrae, err := filepath.EvalSymlinks(filepath.Join(installDir, "current", "traex"))
	if err == nil && program == installedTrae && fsutil.Within(installDir, installedTrae) {
		return "trae"
	}
	return ""
}

func nativeReadOnlyArgs(argv []string) ([]string, bool) {
	if len(argv) < 5 || argv[1] != "exec" || argv[len(argv)-1] != "-" {
		return nil, false
	}
	options := argv[2 : len(argv)-1]
	readOnly, approvalNever := false, false
	for len(options) > 0 {
		switch options[0] {
		case "--ephemeral", "--skip-git-repo-check", "--ignore-user-config", "--ignore-rules", "--strict-config":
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
			if len(options) < 2 || !safeReadOnlyOverride(options[1]) {
				return nil, false
			}
			approvalNever = approvalNever || options[1] == `approval_policy="never"`
			options = options[2:]
		default:
			return nil, false
		}
	}
	if !readOnly {
		return nil, false
	}
	cmd := append([]string(nil), argv[:len(argv)-1]...)
	if !approvalNever {
		cmd = append(cmd, "-c", `approval_policy="never"`)
	}
	return append(cmd, "-"), true
}

func safeReadOnlyOverride(value string) bool {
	if value == `approval_policy="never"` {
		return true
	}
	if runtime.GOOS == "windows" && (value == windowsMXC || value == windowsUnelevated) {
		return true
	}
	key, scalar, ok := strings.Cut(value, "=")
	if !ok || (key != "model" && key != "model_provider" && key != "model_reasoning_effort") ||
		scalar == "" || strings.ContainsFunc(scalar, unicode.IsControl) {
		return false
	}
	switch scalar[0] {
	case '"':
		var decoded string
		if json.Unmarshal([]byte(scalar), &decoded) != nil {
			return false
		}
		scalar = decoded
	case '\'':
		if len(scalar) < 2 || scalar[len(scalar)-1] != '\'' || strings.ContainsRune(scalar[1:len(scalar)-1], '\'') {
			return false
		}
		scalar = scalar[1 : len(scalar)-1]
	default:
		if strings.ContainsFunc(scalar, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune("-_.:/@+", r)
		}) {
			return false
		}
	}
	return strings.TrimSpace(scalar) != "" && !strings.ContainsFunc(scalar, unicode.IsControl)
}

func cliStateDir(env, defaultDir string, repositories []string) (string, error) {
	stateDir := os.Getenv(env)
	if stateDir == "" {
		userDir, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		stateDir = filepath.Join(userDir, defaultDir)
	}
	return outsideReadOnlyScope(env, stateDir, repositories)
}

func outsideReadOnlyScope(label, path string, repositories []string) (string, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(repositories[0], path)
	}
	path, err := fsutil.Canonical(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", label, err)
	}
	for _, repo := range repositories {
		if fsutil.Within(repo, path) {
			return "", fmt.Errorf("%s is inside read-only repository %s", label, repo)
		}
	}
	return path, nil
}
