package worker

import (
	"debug/elf"
	"debug/pe"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	windowsMXC        = `windows.sandbox="mxc"`
	windowsUnelevated = `windows.sandbox="unelevated"`
)

func protectPortableReadOnly(program string, argv, repositories []string, scratch string, session *Turn) (ReadOnlyCommand, error) {
	cli := nativeCLIName(program)
	if cli == "" {
		return ReadOnlyCommand{}, errors.New("read-only tasks require an installed native Codex or TRAE CLI executable")
	}
	return protectNativeReadOnly(cli, program, argv, repositories, scratch, session)
}

func nativeCLIName(program string) string {
	base := filepath.Base(program)
	if runtime.GOOS == "windows" {
		base = strings.TrimSuffix(strings.ToLower(base), ".exe")
	}
	switch base {
	case "codex", "codex-x86_64-unknown-linux-musl", "codex-aarch64-unknown-linux-musl",
		"codex-x86_64-pc-windows-msvc", "codex-aarch64-pc-windows-msvc":
		return "codex"
	case "trae", "traecli", "traex":
		return "trae"
	default:
		return ""
	}
}

func protectNativeReadOnly(cli, program string, argv, repositories []string, scratch string, session *Turn) (ReadOnlyCommand, error) {
	var plan ReadOnlyCommand
	roots, err := nativeReadOnlyRoots(repositories, scratch)
	if err != nil {
		return plan, err
	}
	if err := checkReadOnlyExecutable(program, roots); err != nil {
		return plan, err
	}

	args, ok := nativeReadOnlyArgs(argv)
	if !ok {
		return ReadOnlyCommand{}, fmt.Errorf("unsupported %s command for read-only tasks", cli)
	}
	if runtime.GOOS != "darwin" {
		if err := verifyNativeCLI(program); err != nil {
			return ReadOnlyCommand{}, fmt.Errorf("read-only tasks require the native CLI executable at %s: %w", program, err)
		}
	}

	args[0] = program
	plan.Argv = args[:len(args)-1]
	plan.Guard = cli + "-read-only"
	plan.Trae = cli == "trae"
	if plan.Trae {
		shared, err := cliStateDir("TRAE_HOME", ".trae", roots)
		if err != nil {
			return ReadOnlyCommand{}, err
		}
		cli := os.Getenv("TRAECLI_HOME")
		if cli == "" {
			cli = filepath.Join(shared, "cli")
		}
		cli, err = outsideReadOnlyScope("TRAECLI_HOME", cli, roots)
		if err != nil {
			return ReadOnlyCommand{}, err
		}
		plan.Env = []string{"TRAE_HOME=" + shared, "TRAECLI_HOME=" + cli, "TRAE_SQLITE_HOME=" + scratch}
		plan.UnsetEnv = []string{"TRAECLI_EXEC_SERVER_URL"}
	} else {
		stateDir, err := cliStateDir("CODEX_HOME", ".codex", roots)
		if err != nil {
			return ReadOnlyCommand{}, err
		}
		plan.Env = []string{"CODEX_HOME=" + stateDir}
		plan.UnsetEnv = []string{"CODEX_EXEC_SERVER_URL", "CODEX_SQLITE_HOME"}
		if sqliteDir := os.Getenv("CODEX_SQLITE_HOME"); sqliteDir != "" {
			sqliteDir, err = outsideReadOnlyScope("CODEX_SQLITE_HOME", sqliteDir, roots)
			if err != nil {
				return ReadOnlyCommand{}, err
			}
			plan.Env = append(plan.Env, "CODEX_SQLITE_HOME="+sqliteDir)
		}
	}
	if runtime.GOOS == "windows" {
		// These backends enforce native Windows isolation without provisioning administrator access.
		plan.Argv = append(plan.Argv, "-c", windowsReadOnlySandbox(argv, plan.Trae))
		plan.Env = append(plan.Env, "TEMP="+scratch, "TMP="+scratch)
	} else if runtime.GOOS == "darwin" {
		plan.protectMacOSEnvironment(roots)
	}
	plan.Argv = append(plan.Argv, "-")
	if session != nil {
		plan.Argv = session.Command(plan.Argv)
	}
	return plan, nil
}

func windowsReadOnlySandbox(argv []string, trae bool) string {
	mode := windowsMXC
	if trae {
		mode = windowsUnelevated
	}
	// The command's form and options have already been checked by nativeReadOnlyArgs.
	for options := argv[2 : len(argv)-1]; len(options) > 0; options = options[1:] {
		switch options[0] {
		case "-c", "--config":
			if options[1] == windowsMXC || options[1] == windowsUnelevated {
				mode = options[1]
			}
			options = options[1:]
		case "-m", "--model", "-s", "--sandbox":
			options = options[1:]
		}
	}
	return mode
}

func verifyNativeCLI(program string) error {
	info, err := os.Stat(program)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(program) || !info.Mode().IsRegular() {
		return errors.New("worker must be an absolute regular executable file")
	}
	switch runtime.GOOS {
	case "linux":
		file, err := elf.Open(program)
		if err != nil {
			return err
		}
		defer file.Close()
		if file.Entry == 0 || (file.Type != elf.ET_EXEC && file.Type != elf.ET_DYN) || info.Mode().Perm()&0111 == 0 {
			return errors.New("worker is not an executable ELF program")
		}
	case "windows":
		if !strings.EqualFold(filepath.Ext(program), ".exe") {
			return errors.New("worker must have an .exe extension")
		}
		file, err := pe.Open(program)
		if err != nil {
			return err
		}
		defer file.Close()
		if file.OptionalHeader == nil || file.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 || file.Characteristics&pe.IMAGE_FILE_DLL != 0 {
			return errors.New("worker is not an executable PE program")
		}
	default:
		return errors.New("no supported read-only worker guard")
	}
	return nil
}
