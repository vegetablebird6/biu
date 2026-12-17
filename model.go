package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	modeReadonly = "readonly"
	modeWrite    = "write"
)

type workerConfig struct {
	Name           string   `json:"name"`
	Command        []string `json:"command"`
	SupportsResume bool     `json:"supports_resume,omitempty"`
}

type config struct {
	Workers        []workerConfig `json:"workers,omitempty"`
	DefaultWorker  string         `json:"default_worker,omitempty"`
	TimeoutSeconds int            `json:"timeout_seconds,omitempty"`
}

// Freeze the selected worker and timeout for this dispatch.
func (c config) forTask(requested string) (config, string, error) {
	names := make(map[string]workerConfig, len(c.Workers))
	for _, w := range c.Workers {
		if strings.TrimSpace(w.Name) == "" || w.Name != strings.TrimSpace(w.Name) || len(w.Command) == 0 || strings.TrimSpace(w.Command[0]) == "" {
			return config{}, "", errors.New("each worker requires a name and a command")
		}
		if _, exists := names[w.Name]; exists {
			return config{}, "", fmt.Errorf("duplicate worker %q", w.Name)
		}
		names[w.Name] = w
	}
	if _, ok := names[c.DefaultWorker]; !ok {
		return config{}, "", fmt.Errorf("default_worker %q must name a configured worker", c.DefaultWorker)
	}
	name := requested
	if name == "" {
		name = c.DefaultWorker
	}
	worker, ok := names[name]
	if !ok {
		return config{}, "", fmt.Errorf("unknown worker %q", name)
	}
	c.Workers = []workerConfig{worker}
	c.DefaultWorker = name
	return c, name, nil
}

func (w workerConfig) commandFor(mode string) []string {
	sandbox := "workspace-write"
	if mode == modeReadonly {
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

type request struct {
	Goal         string   `json:"goal"`
	Worker       string   `json:"worker,omitempty"`
	Repositories []string `json:"repositories,omitempty"`
}

type handoff struct {
	request
	TaskID       string `json:"task_id"`
	Round        int    `json:"round,omitempty"`
	Feedback     string `json:"feedback,omitempty"`
	Mode         string `json:"mode"`
	Instructions string `json:"instructions"`
	ResumeFrom   string `json:"resume_from,omitempty"`
	ResumeRound  int    `json:"resume_from_round,omitempty"`
}

type workerResult struct {
	Summary  string   `json:"summary"`
	Evidence []string `json:"evidence"`
	Untested []string `json:"untested,omitempty"`
}

func parseWorkerResult(raw []byte) (workerResult, error) {
	var result workerResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return result, fmt.Errorf("invalid worker result: %w", err)
	}
	return result, result.validate()
}

func (result workerResult) validate() error {
	if strings.TrimSpace(result.Summary) == "" || len(result.Evidence) == 0 {
		return errors.New("worker result requires a nonempty summary and a nonempty evidence array")
	}
	for _, evidence := range result.Evidence {
		if strings.TrimSpace(evidence) == "" {
			return errors.New("worker evidence entries must be nonempty")
		}
	}
	return nil
}

type state struct {
	TaskID       string        `json:"task_id"`
	Round        int           `json:"round,omitempty"`
	Status       string        `json:"status"`
	Mode         string        `json:"mode,omitempty"`
	Worker       string        `json:"worker,omitempty"`
	WorkDir      string        `json:"work_dir,omitempty"`
	Repositories []string      `json:"repositories,omitempty"`
	LogDir       string        `json:"log_dir,omitempty"`
	ResumeFrom   string        `json:"resume_from,omitempty"`
	ResumeRound  int           `json:"resume_from_round,omitempty"`
	SessionID    string        `json:"session_id,omitempty"`
	Reason       string        `json:"reason,omitempty"`
	Result       *workerResult `json:"result,omitempty"`
	RolePID      int           `json:"role_pid,omitempty"`
}

func (s state) round() int {
	if s.Round == 0 && (s.Mode == modeReadonly || s.Mode == modeWrite) {
		return 1
	}
	return s.Round
}

func (s state) ended() bool {
	switch s.Status {
	case "succeeded", "failed", "stopped", "completed", "blocked":
		return true
	}
	return false
}
