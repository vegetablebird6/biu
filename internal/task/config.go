package task

import (
	"errors"
	"os"
	"path/filepath"

	"biu/internal/fsutil"
	"biu/internal/worker"
)

func dataHome() (string, error) {
	home := os.Getenv("BIU_HOME")
	if home == "" {
		return defaultDataHome()
	}
	return absoluteDirectory(home)
}

func defaultDataHome() (string, error) {
	base, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return absoluteDirectory(filepath.Join(base, ".biu"))
}

func absoluteDirectory(home string) (string, error) {
	home, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	return fsutil.Canonical(home)
}

func loadConfig(home string) (worker.Config, error) {
	path := os.Getenv("BIU_CONFIG")
	explicit := path != ""
	if !explicit {
		path = filepath.Join(home, "config.json")
	}
	cfg, err := worker.ReadConfig(path)
	if !explicit && errors.Is(err, os.ErrNotExist) {
		defaultHome, e := defaultDataHome()
		if e != nil {
			return cfg, e
		}
		if !fsutil.Same(defaultHome, home) {
			cfg, err = worker.ReadConfig(filepath.Join(defaultHome, "config.json"))
		}
	}
	if err == nil && (cfg.TimeoutSeconds < 0 || cfg.TimeoutSeconds > 7*24*3600) {
		err = errors.New("timeout_seconds must be within 0..604800")
	}
	return cfg, err
}
