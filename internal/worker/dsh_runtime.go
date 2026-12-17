package worker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"biu/internal/fsutil"
)

func protectDSHReadOnly(program string, argv, repositories []string, scratch string, session *Turn) (ReadOnlyCommand, error) {
	if !validDSHCommand(argv, "read-only") {
		return ReadOnlyCommand{}, errors.New("unsupported DSH command for read-only tasks")
	}
	roots, err := nativeReadOnlyRoots(repositories, scratch)
	if err != nil {
		return ReadOnlyCommand{}, err
	}
	if err := checkReadOnlyExecutable(program, roots); err != nil {
		return ReadOnlyCommand{}, err
	}
	home, err := dshTaskHome(argv, roots)
	if err != nil {
		return ReadOnlyCommand{}, err
	}
	argv = append([]string{program}, argv[1:]...)
	if session != nil {
		argv = session.Command(argv)
	}
	plan := ReadOnlyCommand{Argv: argv, Env: []string{"DSH_HOME=" + home}, Guard: "dsh-read-only"}
	plan.protectMacOSEnvironment(roots)
	return plan, nil
}

// DSHWriteEnvironment validates the named profile before letting DSH load it.
func DSHWriteEnvironment(argv, repositories []string) ([]string, error) {
	if len(argv) < 2 || argv[1] != "--profile" {
		return nil, nil
	}
	if !validDSHCommand(argv, "workspace-write") {
		return nil, errors.New("unsupported DSH command for write tasks")
	}
	roots, err := worktreeRoots(repositories)
	if err != nil {
		return nil, err
	}
	home, err := dshTaskHome(argv, roots)
	if err != nil {
		return nil, err
	}
	return []string{"DSH_HOME=" + home}, nil
}

func dshTaskHome(argv, roots []string) (string, error) {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	home := os.Getenv("DSH_HOME")
	switch {
	case strings.TrimSpace(home) == "":
		home = filepath.Join(userHome, ".dsh")
	case home == "~":
		home = userHome
	case strings.HasPrefix(home, "~/") || strings.HasPrefix(home, `~\`):
		home = filepath.Join(userHome, home[2:])
	case !filepath.IsAbs(home):
		home = filepath.Join(roots[0], home)
	}
	home = filepath.Clean(home)
	// Normalize system ancestors such as /var without following the home entry itself.
	parent, err := fsutil.Canonical(filepath.Dir(home))
	if err != nil {
		return "", fmt.Errorf("resolve DSH_HOME parent: %w", err)
	}
	home = filepath.Join(parent, filepath.Base(home))
	// Inspect the ancestor chain once, including dangling links in an absent home path.
	for dir := home; ; dir = filepath.Dir(dir) {
		if err := requirePhysicalDSHEntry(dir); err != nil {
			return "", fmt.Errorf("DSH_HOME: %w", err)
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	home, err = outsideReadOnlyScope("DSH_HOME", home, roots)
	if err != nil {
		return "", err
	}
	for _, repo := range roots {
		if fsutil.Within(home, repo) {
			return "", fmt.Errorf("DSH_HOME contains task repository %s", repo)
		}
	}
	if info, err := os.Stat(home); err == nil && !info.IsDir() {
		return "", fmt.Errorf("DSH_HOME is not a directory: %s", home)
	}
	profile := "headless"
	named := argv[1] == "--profile"
	if named {
		profile = argv[2]
	}
	profiles := filepath.Join(home, "profiles")
	dir := filepath.Join(profiles, profile)
	modules := filepath.Join(dir, "node_modules")
	for _, path := range []string{
		filepath.Join(home, ".env"), filepath.Join(home, "cordis.patch.yml"), filepath.Join(home, "sessions"),
		profiles, dir, filepath.Join(dir, "cordis.yml"), filepath.Join(dir, "cordis.patch.yml"), modules,
	} {
		if err := requirePhysicalDSHEntry(path); err != nil {
			return "", err
		}
	}
	if err := checkDSHProfileLinks(modules, roots); err != nil {
		return "", err
	}
	var manifest struct {
		DSH struct {
			Profile struct {
				Bundles []string `json:"bundles"`
			} `json:"profile"`
		} `json:"dsh"`
	}
	if err := readDSHManifest(filepath.Join(dir, "package.json"), &manifest); err != nil {
		if !named && errors.Is(err, os.ErrNotExist) {
			return home, nil
		}
		return "", fmt.Errorf("DSH profile %q: %w", profile, err)
	}
	if !slices.Contains(manifest.DSH.Profile.Bundles, "@deepseek-ai/dsh-headless") {
		return "", fmt.Errorf("DSH profile %q must include the @deepseek-ai/dsh-headless bundle", profile)
	}
	return home, nil
}

// DSH may load linked top-level packages from the active profile.
func checkDSHProfileLinks(modules string, roots []string) error {
	entries, err := os.ReadDir(modules)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(modules, entry.Name())
		if entry.Type()&os.ModeSymlink != 0 {
			if _, err := outsideReadOnlyScope("DSH profile package link", path, roots); err != nil {
				return err
			}
		} else if entry.IsDir() && strings.HasPrefix(entry.Name(), "@") {
			if err := checkDSHProfileLinks(path, roots); err != nil {
				return err
			}
		}
	}
	return nil
}

func requirePhysicalDSHEntry(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("DSH path uses a symbolic link: %s", path)
	}
	return err
}

func readDSHManifest(path string, dest any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("DSH manifest must be a regular file: %s", path)
	}
	return fsutil.ReadJSON(path, dest)
}
