package task

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWorkerConfigPaths(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", userHome)
		t.Setenv("APPDATA", filepath.Join(userHome, "AppData"))
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("BIU_HOME", "")
	t.Setenv("BIU_CONFIG", "")
	defaultHome, err := dataHome()
	if err != nil {
		t.Fatal(err)
	}
	legacyBase, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(legacyBase, "biu")
	isolated := filepath.Join(userHome, "isolated")
	for _, dir := range []string{defaultHome, legacy, isolated} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(filepath.Join(legacy, "config.json"), `{"timeout_seconds":11}`)
	for _, override := range []string{"", defaultHome} {
		t.Setenv("BIU_HOME", override)
		home, err := dataHome()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(home); !os.IsNotExist(err) || !strings.Contains(err.Error(), filepath.Join(defaultHome, "config.json")) {
			t.Fatalf("default should report its missing config: %v", err)
		}
	}
	t.Setenv("BIU_HOME", isolated)
	assertTimeout := func(want int) {
		t.Helper()
		cfg, err := loadConfig(isolated)
		if err != nil || cfg.TimeoutSeconds != want {
			t.Fatalf("worker timeout %d, want %d: %v", cfg.TimeoutSeconds, want, err)
		}
	}
	if _, err := loadConfig(isolated); !os.IsNotExist(err) || !strings.Contains(err.Error(), filepath.Join(defaultHome, "config.json")) {
		t.Fatalf("isolated data should fall back to the default config: %v", err)
	}
	writeTestFile(filepath.Join(defaultHome, "config.json"), `{"timeout_seconds":22}`)
	assertTimeout(22)
	writeTestFile(filepath.Join(isolated, "config.json"), `{"timeout_seconds":33}`)
	assertTimeout(33)
	t.Setenv("BIU_CONFIG", filepath.Join(legacy, "config.json"))
	assertTimeout(11)
	t.Setenv("BIU_CONFIG", filepath.Join(isolated, "missing.json"))
	if _, err := loadConfig(isolated); !os.IsNotExist(err) {
		t.Fatalf("explicit config should report its missing path: %v", err)
	}
}

func writeTestFile(path, contents string) {
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		panic(err)
	}
}
