package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"biu/internal/fsutil"
	"biu/internal/worker"
)

func TestWindowsStartupFailure(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "biu.exe")
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go.exe"), "build", "-o", binary, "..")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build biu: %v\n%s", err, out)
	}
	home := filepath.Join(root, "data")
	project := filepath.Join(root, "workspace")
	for _, dir := range []string{home, project} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	invalid := filepath.Join(project, "not-a-program.exe")
	if err := os.WriteFile(invalid, []byte("invalid executable"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BIU_HOME", home)
	t.Setenv("BIU_CONFIG", "")
	if err := fsutil.WriteJSON(filepath.Join(home, "config.json"), worker.Config{DefaultWorker: "fixture", Workers: []worker.Definition{{Name: "fixture", Command: []string{invalid}}}}); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := portableCommand(t, project, portableRequest("launch fails"), binary, "run", "--write")
	if err == nil || out != "" || !strings.Contains(stderr, "start worker") {
		t.Fatalf("startup acknowledgement: out=%q stderr=%q err=%v", out, stderr, err)
	}
	entries, err := os.ReadDir(filepath.Join(home, "tasks"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected one failed task: %v (%v)", entries, err)
	}
	entry := taskDir(filepath.Join(home, "tasks", entries[0].Name()))
	var current taskStatus
	err = fsutil.ReadJSON(entry.path("state.json"), &current)
	if err != nil || current.Status != "failed" || current.RolePID != 0 || !strings.Contains(current.Reason, filepath.Base(invalid)) {
		t.Fatalf("task state: %+v (%v)", current, err)
	}
	assertPortableFile(t, entry.path("worker.stderr.log"), filepath.Base(invalid))
	assertPortableFile(t, entry.path("worker.exit.json"), `"exit_code": -1`)
}
