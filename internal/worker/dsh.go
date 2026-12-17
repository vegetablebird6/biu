package worker

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"biu/internal/fsutil"
)

func (w Definition) IsDSH() bool {
	if len(w.Command) < 2 || w.Command[1] != "headless" && w.Command[1] != "--profile" {
		return false
	}
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(w.Command[0])), ".exe")
	return w.SupportsResume || name == "dsh" || strings.HasSuffix(filepath.ToSlash(w.Command[0]), dshNPMEntry)
}

const dshNPMEntry = "/lib/node_modules/@deepseek-ai/dsh/lib/bin.js"

func validDSHCommand(argv []string, permission string) bool {
	var options []string
	switch {
	case len(argv) == 7 && argv[1] == "headless":
		options = argv[2:]
	case len(argv) == 8 && argv[1] == "--profile" && validDSHProfileName(argv[2]):
		options = argv[3:]
	default:
		return false
	}
	return slices.Equal(options, []string{"--permission-mode", permission, "--approval-policy", "never", "-"})
}

var dshProfileName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func validDSHProfileName(name string) bool {
	switch strings.ToLower(name) {
	case "acp", "cua-mcp", "desktop", "node_modules", "tui", "web":
		return false
	default:
		return dshProfileName.MatchString(name)
	}
}

func validDSHSessionID(id string) bool {
	uuid, found := strings.CutPrefix(id, "session-")
	return found && validSessionUUID(uuid)
}

var dshSessionInText = regexp.MustCompile(`(?i)session-` + sessionUUIDPattern)

func RedactDSHSessionIDs(text string) string {
	return dshSessionInText.ReplaceAllString(text, "[已隐藏]")
}

func (turn Turn) dshCommand(argv []string) []string {
	cmd := append(slices.Clone(argv[:len(argv)-1]), "--json")
	if turn.ResumeID != "" {
		cmd = append(cmd, "--session-id", turn.ResumeID)
	}
	return append(cmd, "-")
}

type dshEvent struct {
	Type      string          `json:"type"`
	SessionID string          `json:"sessionId"`
	Phase     string          `json:"phase"`
	Usage     json.RawMessage `json:"usage"`
	Reason    struct {
		Kind string `json:"kind"`
	} `json:"reason"`
	Text      *string `json:"text"`
	Message   string  `json:"message"`
	Truncated bool    `json:"truncated"`
}

type dshStepUsage struct {
	Input      *uint64 `json:"inputTokens"`
	Output     *uint64 `json:"outputTokens"`
	Total      *uint64 `json:"totalTokens"`
	CacheRead  *uint64 `json:"cacheReadTokens"`
	CacheWrite *uint64 `json:"cacheWriteTokens"`
	Reasoning  *uint64 `json:"reasoningTokens"`
}

func addDSHStepUsage(usage *tokenUsage, raw json.RawMessage) bool {
	var step dshStepUsage
	if json.Unmarshal(raw, &step) != nil || step.Input == nil || step.Output == nil {
		return false
	}
	if step.Reasoning != nil && *step.Reasoning > *step.Output {
		return false
	}
	input := *step.Input
	if !addTokens(&input, step.CacheRead) || !addTokens(&input, step.CacheWrite) {
		return false
	}
	// Retry aggregation can omit cache buckets even when the provider total is complete.
	if step.Total != nil {
		if *step.Total < *step.Output {
			return false
		}
		reportedInput := *step.Total - *step.Output
		if reportedInput < input || step.CacheRead != nil && step.CacheWrite != nil && reportedInput != input {
			return false
		}
		input = reportedInput
	}
	return addTokens(&usage.InputTokens, &input) &&
		addTokens(&usage.OutputTokens, step.Output) &&
		addTokens(&usage.CachedInputTokens, step.CacheRead) &&
		addTokens(&usage.CacheWriteInputTokens, step.CacheWrite) &&
		addTokens(&usage.ReasoningOutputTokens, step.Reasoning)
}

func addTokens(total, step *uint64) bool {
	if step == nil {
		return true
	}
	if *step > math.MaxUint64-*total {
		return false
	}
	*total += *step
	return true
}

func (turn Turn) collectDSH(exited bool, stdoutPath string, record map[string]any) ([]byte, string, error) {
	id, answer, usage, err := readDSHEvents(turn.Events, turn.ResumeID)
	if usage != nil {
		record["usage"] = usage
	}
	if err != nil {
		record["session_error"] = err.Error()
		return nil, "", err
	}
	raw := []byte(answer)
	if err := fsutil.WriteAtomic(stdoutPath, raw); err != nil {
		return raw, "", err
	}
	if !exited {
		return raw, "", errors.New("DSH exited unsuccessfully after reporting a completed final event")
	}
	record["session_id"] = id
	return raw, id, nil
}

func readDSHEvents(path, resumeID string) (string, string, *tokenUsage, error) {
	stream, err := os.Open(path)
	if err != nil {
		return "", "", nil, err
	}
	defer stream.Close()
	reader := bufio.NewReader(stream)
	var id string
	var final *dshEvent
	var usage tokenUsage
	steps, pending := 0, 0
	complete := true
	for lineNo := 1; ; lineNo++ {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return "", "", nil, err
			}
			if len(line) > 0 {
				return "", "", nil, fmt.Errorf("DSH event stream is truncated at line %d", lineNo)
			}
			break
		}
		var event dshEvent
		if json.Unmarshal(line, &event) != nil || event.Type == "" {
			return "", "", nil, fmt.Errorf("invalid DSH event at line %d", lineNo)
		}
		if final != nil {
			return "", "", nil, errors.New("DSH reported events after the final event")
		}
		if event.Type == "error" {
			if event.Message == "" {
				event.Message = "unknown error"
			}
			return "", "", nil, fmt.Errorf("DSH reported an error: %s", RedactDSHSessionIDs(event.Message))
		}
		if id == "" && event.Type != "session" {
			return "", "", nil, errors.New("DSH did not report an opening session event")
		}
		switch event.Type {
		case "session":
			if id != "" || event.Truncated || !validDSHSessionID(event.SessionID) {
				return "", "", nil, errors.New("DSH reported an invalid or duplicate session event")
			}
			if resumeID != "" && resumeID != event.SessionID {
				return "", "", nil, errors.New("DSH resumed session does not match the requested session")
			}
			id = event.SessionID
		case "status":
			switch event.Phase {
			case "step_start":
				pending++
			case "step_end":
				steps++
				if pending > 0 {
					pending--
				}
				complete = complete && !event.Truncated && addDSHStepUsage(&usage, event.Usage)
			default:
				// A bounded status event can lose its phase and usage.
				complete = complete && !event.Truncated
			}
		case "final":
			final = &event
		}
	}
	if id == "" || final == nil || final.Truncated || final.Text == nil {
		return "", "", nil, errors.New("DSH did not report a complete final event")
	}
	if id != final.SessionID {
		return "", "", nil, errors.New("DSH final session does not match the opening session")
	}
	var measured *tokenUsage
	if steps > 0 && pending == 0 && complete {
		measured = &usage
	}
	if final.Reason.Kind != "completed" {
		return "", "", measured, fmt.Errorf("DSH final reason is not completed (%q)", RedactDSHSessionIDs(final.Reason.Kind))
	}
	return id, *final.Text, measured, nil
}
