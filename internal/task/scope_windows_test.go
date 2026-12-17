package task

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"biu/internal/fsutil"
	"biu/internal/worker"
)

func TestWindowsCommandAndScope(t *testing.T) {
	root, err := fsutil.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "Project")
	standalone := filepath.Join(project, "Native tools")
	shims := filepath.Join(root, "Shims")
	if err := os.MkdirAll(standalone, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(shims, 0700); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(standalone, "BiuTestWorker.exe")
	shim := filepath.Join(shims, "BiuTestWorker.cmd")
	for _, path := range []string{program, shim} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", strings.Join([]string{shims, standalone}, string(os.PathListSeparator)))
	t.Setenv("PATHEXT", ".CMD;.EXE")
	for _, name := range []string{"BiuTestWorker", "Native tools/BiuTestWorker.exe"} {
		argv, err := worker.ResolveCommand([]string{name}, project)
		if err != nil || !fsutil.Same(argv[0], program) {
			t.Fatalf("resolve %s: %v (%v)", name, argv, err)
		}
	}
	if _, err := worker.ResolveCommand([]string{shim}, project); err == nil {
		t.Fatal("accepted a shell shim as a native Worker")
	}
	if _, err := repositoryScope(filepath.Join(root, "data"), project, worker.ModeReadonly, []string{project, filepath.Join(root, "PROJECT")}); err == nil || !strings.Contains(err.Error(), "duplicate repository") {
		t.Fatalf("repository scope with a differently cased duplicate: %v", err)
	}
}
