package main

import (
	"debug/elf"
	"debug/macho"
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

func protectPortableReadOnly(program string, argv, repositories []string, scratch string, session *codexTurn) (readOnlyCommand, error) {
	cli := nativeCLIName(program)
	if cli == "" {
		return readOnlyCommand{}, errors.New("read-only tasks require an installed native Codex or TRAE CLI executable")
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

func protectNativeReadOnly(cli, program string, argv, repositories []string, scratch string, session *codexTurn) (readOnlyCommand, error) {
	var plan readOnlyCommand
	roots := append([]string(nil), repositories...)
	for _, repo := range repositories {
		root, err := worktreeRoot(repo)
		if err != nil {
			return plan, err
		}
		if repo != root {
			roots = append(roots, root)
		}
	}
	if _, err := outsideReadOnlyScope("worker executable", program, roots); err != nil {
		return plan, err
	}
	if _, err := outsideReadOnlyScope("temporary directory", scratch, roots); err != nil {
		return plan, err
	}
	installDir, err := worktreeRoot(filepath.Dir(program))
	if err != nil {
		return plan, err
	}
	if _, err := os.Stat(filepath.Join(installDir, ".git")); err == nil {
		return plan, fmt.Errorf("read-only worker executable is inside Git worktree %s", installDir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return plan, err
	}

	args, ok := nativeReadOnlyArgs(argv)
	if !ok {
		return readOnlyCommand{}, fmt.Errorf("unsupported %s command for read-only tasks", cli)
	}
	if err := verifyNativeCLI(program); err != nil {
		return readOnlyCommand{}, fmt.Errorf("read-only tasks require the native CLI executable at %s: %w", program, err)
	}

	args[0] = program
	plan.argv = args[:len(args)-1]
	plan.guard = cli + "-read-only"
	plan.trae = cli == "trae"
	if plan.trae {
		shared, err := cliStateDir("TRAE_HOME", ".trae", roots)
		if err != nil {
			return readOnlyCommand{}, err
		}
		cli := os.Getenv("TRAECLI_HOME")
		if cli == "" {
			cli = filepath.Join(shared, "cli")
		}
		cli, err = outsideReadOnlyScope("TRAECLI_HOME", cli, roots)
		if err != nil {
			return readOnlyCommand{}, err
		}
		plan.env = []string{"TRAE_HOME=" + shared, "TRAECLI_HOME=" + cli, "TRAE_SQLITE_HOME=" + scratch}
		plan.unsetEnv = []string{"TRAECLI_EXEC_SERVER_URL"}
	} else {
		stateDir, err := cliStateDir("CODEX_HOME", ".codex", roots)
		if err != nil {
			return readOnlyCommand{}, err
		}
		plan.env = []string{"CODEX_HOME=" + stateDir}
		plan.unsetEnv = []string{"CODEX_EXEC_SERVER_URL", "CODEX_SQLITE_HOME"}
		if sqliteDir := os.Getenv("CODEX_SQLITE_HOME"); sqliteDir != "" {
			sqliteDir, err = outsideReadOnlyScope("CODEX_SQLITE_HOME", sqliteDir, roots)
			if err != nil {
				return readOnlyCommand{}, err
			}
			plan.env = append(plan.env, "CODEX_SQLITE_HOME="+sqliteDir)
		}
	}
	if runtime.GOOS == "windows" {
		// These backends enforce native Windows isolation without provisioning administrator access.
		plan.argv = append(plan.argv, "-c", windowsReadOnlySandbox(argv, plan.trae))
		plan.env = append(plan.env, "TEMP="+scratch, "TMP="+scratch)
	}
	plan.argv = append(plan.argv, "-")
	if session != nil {
		plan.argv = session.command(plan.argv)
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
	case "darwin":
		if info.Mode().Perm()&0111 == 0 {
			return errors.New("worker is not executable")
		}
		fat, err := macho.OpenFat(program)
		if err == nil {
			defer fat.Close()
			for _, arch := range fat.Arches {
				if arch.Type != macho.TypeExec {
					return errors.New("worker is not an executable Mach-O program")
				}
			}
			return nil
		}
		if !errors.Is(err, macho.ErrNotFat) {
			return err
		}
		file, err := macho.Open(program)
		if err != nil {
			return err
		}
		defer file.Close()
		if file.Type != macho.TypeExec {
			return errors.New("worker is not an executable Mach-O program")
		}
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
