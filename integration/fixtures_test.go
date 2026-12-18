package integration

import (
	"os"
	"path/filepath"
)

type taskStatus struct {
	TaskID       string   `json:"task_id"`
	Status       string   `json:"status"`
	Mode         string   `json:"mode,omitempty"`
	Worker       string   `json:"worker,omitempty"`
	WorkDir      string   `json:"work_dir"`
	Repositories []string `json:"repositories,omitempty"`
	LogDir       string   `json:"log_dir"`
	ResumeFrom   string   `json:"resume_from"`
	ResumeRound  int      `json:"resume_from_round"`
	RolePID      int      `json:"role_pid,omitempty"`
	Round        int      `json:"round,omitempty"`
	SessionID    string   `json:"session_id"`
	Reason       string   `json:"reason,omitempty"`
	Result       *struct {
		Text     string   `json:"text"`
		Summary  string   `json:"summary"`
		Evidence []string `json:"evidence"`
		Untested []string `json:"untested"`
	}
}

type taskDir string

func (dir taskDir) path(parts ...string) string {
	return filepath.Join(append([]string{string(dir)}, parts...)...)
}

func writeTestFile(path, contents string) {
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		panic(err)
	}
}
