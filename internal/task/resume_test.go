package task

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"biu/internal/fsutil"
	"biu/internal/worker"
)

func TestHistoricalTaskCommand(t *testing.T) {
	source := task(t.TempDir())
	executable := "codex"
	if runtime.GOOS == "windows" {
		executable += ".exe"
	}
	stored := fmt.Sprintf(`{"worker":{"name":"old","command":["codex","exec","-s","{sandbox}","-"],"session":"codex"},"argv":[%q,"exec","-s","workspace-write","-"]}`, executable)
	path := source.path("config.json")
	writeTestFile(path, stored)
	definition := worker.Definition{Name: "old", Command: []string{"codex", "exec", "-s", "{sandbox}", "-"}, SupportsResume: true}
	// Task snapshots with older session metadata remain readable on every platform.
	var old workerDispatch
	if err := fsutil.ReadJSON(path, &old); err != nil || old.Worker.Name != definition.Name || !slices.Equal(old.Worker.Command, definition.Command) {
		t.Fatalf("old Worker snapshot unreadable: %+v, %v", old, err)
	}
	if err := checkResumeCommand(source, 1, definition, executable); err != nil {
		t.Fatalf("same historical Worker command rejected: %v", err)
	}
	if err := checkResumeCommand(source, 1, definition, filepath.Join("other", executable)); err == nil || !strings.Contains(err.Error(), "worker executable has changed") {
		t.Fatalf("old Worker snapshot should reject a different executable: %v", err)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != stored {
		t.Fatalf("old Worker snapshot changed: %s, %v", raw, err)
	}
}
