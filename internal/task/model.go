package task

import (
	"biu/internal/worker"
)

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

type state struct {
	TaskID       string         `json:"task_id"`
	Round        int            `json:"round,omitempty"`
	Status       string         `json:"status"`
	Mode         string         `json:"mode,omitempty"`
	Worker       string         `json:"worker,omitempty"`
	WorkDir      string         `json:"work_dir,omitempty"`
	Repositories []string       `json:"repositories,omitempty"`
	LogDir       string         `json:"log_dir,omitempty"`
	ResumeFrom   string         `json:"resume_from,omitempty"`
	ResumeRound  int            `json:"resume_from_round,omitempty"`
	SessionID    string         `json:"session_id,omitempty"`
	Reason       string         `json:"reason,omitempty"`
	Result       *worker.Result `json:"result,omitempty"`
	RolePID      int            `json:"role_pid,omitempty"`
}

func (s state) round() int {
	if s.Round == 0 && (s.Mode == worker.ModeReadonly || s.Mode == worker.ModeWrite) {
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
