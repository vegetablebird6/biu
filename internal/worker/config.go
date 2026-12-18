package worker

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"biu/internal/fsutil"
)

const (
	ModeReadonly = "readonly"
	ModeWrite    = "write"
)

type Definition struct {
	Name           string   `json:"name"`
	Command        []string `json:"command"`
	SupportsResume bool     `json:"supports_resume,omitempty"`
}

type Config struct {
	Workers               []Definition `json:"workers,omitempty"`
	DefaultWorker         string       `json:"default_worker,omitempty"`
	DefaultReadonlyWorker string       `json:"default_readonly_worker,omitempty"`
	DefaultWriteWorker    string       `json:"default_write_worker,omitempty"`
	TimeoutSeconds        int          `json:"timeout_seconds,omitempty"`
}

// Freeze the selected worker and timeout for this dispatch.
func (c Config) ForTask(requested, mode string) (Config, string, error) {
	names := make(map[string]Definition, len(c.Workers))
	for _, w := range c.Workers {
		if strings.TrimSpace(w.Name) == "" || w.Name != strings.TrimSpace(w.Name) || len(w.Command) == 0 || strings.TrimSpace(w.Command[0]) == "" {
			return Config{}, "", errors.New("each worker requires a name and a command")
		}
		if _, exists := names[w.Name]; exists {
			return Config{}, "", fmt.Errorf("duplicate worker %q", w.Name)
		}
		names[w.Name] = w
	}
	if _, ok := names[c.DefaultWorker]; !ok {
		return Config{}, "", fmt.Errorf("default_worker %q must name a configured worker", c.DefaultWorker)
	}
	if _, ok := names[c.DefaultReadonlyWorker]; !ok && c.DefaultReadonlyWorker != "" {
		return Config{}, "", fmt.Errorf("default_readonly_worker %q must name a configured worker", c.DefaultReadonlyWorker)
	}
	if _, ok := names[c.DefaultWriteWorker]; !ok && c.DefaultWriteWorker != "" {
		return Config{}, "", fmt.Errorf("default_write_worker %q must name a configured worker", c.DefaultWriteWorker)
	}
	name := requested
	if name == "" {
		name = c.DefaultWorker
		switch {
		case mode == ModeReadonly && c.DefaultReadonlyWorker != "":
			name = c.DefaultReadonlyWorker
		case mode == ModeWrite && c.DefaultWriteWorker != "":
			name = c.DefaultWriteWorker
		}
	}
	worker, ok := names[name]
	if !ok {
		return Config{}, "", fmt.Errorf("unknown worker %q", name)
	}
	c.Workers = []Definition{worker}
	c.DefaultWorker = name
	c.DefaultReadonlyWorker = ""
	c.DefaultWriteWorker = ""
	return c, name, nil
}

func (w Definition) CommandFor(mode string) []string {
	sandbox := "workspace-write"
	if mode == ModeReadonly {
		sandbox = "read-only"
	}
	cmd := append([]string(nil), w.Command...)
	for i := 1; i < len(cmd); i++ {
		switch cmd[i] {
		case "{action}":
			cmd[i] = mode
		case "{sandbox}":
			cmd[i] = sandbox
		}
	}
	return cmd
}

func ReadConfig(path string) (Config, error) {
	var cfg Config
	file, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer file.Close()
	dec := json.NewDecoder(file)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		switch err.Error() {
		case `json: unknown field "session"`, `json: unknown field "write_session"`, `json: unknown field "resume"`:
			return cfg, fmt.Errorf("read %s: %w; remove session, write_session, or resume from the configuration. Set supports_resume to true only for a compatible Worker command", path, err)
		}
		return cfg, fmt.Errorf("read %s: %w", path, err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return cfg, fmt.Errorf("read %s: expected exactly one JSON object", path)
	}
	return cfg, nil
}

func ResolveCommand(argv []string, project string) ([]string, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return nil, errors.New("worker command is missing in config")
	}
	argv = append([]string(nil), argv...)
	program := argv[0]
	if runtime.GOOS == "windows" {
		if filepath.VolumeName(program) != "" && !filepath.IsAbs(program) {
			return nil, fmt.Errorf("Windows worker command must not use a drive-relative path: %s", program)
		}
		switch strings.ToLower(filepath.Ext(program)) {
		case ".exe":
		case ".cmd", ".bat":
			return nil, fmt.Errorf("Windows worker command requires a native .exe: %s", program)
		default:
			program += ".exe"
		}
	}
	hasSeparator := strings.ContainsRune(program, os.PathSeparator) || runtime.GOOS == "windows" && strings.ContainsRune(program, '/')
	if hasSeparator && !filepath.IsAbs(program) {
		program = filepath.Join(project, program)
	}
	path, err := exec.LookPath(program)
	if err != nil {
		return nil, err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	argv[0], err = fsutil.Canonical(path)
	if err == nil && runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(argv[0]), ".exe") {
		return nil, fmt.Errorf("Windows worker command requires a native .exe: %s", argv[0])
	}
	return argv, err
}
