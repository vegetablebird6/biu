package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

var codexSessionID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func validCodexSessionID(id string) bool {
	return codexSessionID.MatchString(id) && id != "00000000-0000-0000-0000-000000000000"
}

func (w workerConfig) sessionFor(program string) (bool, error) {
	if !w.SupportsResume && nativeCLIName(program) == "" {
		return false, nil
	}
	if w.SupportsResume && slices.Contains(w.Command, "--ephemeral") {
		return false, errors.New("supports_resume cannot be used with --ephemeral")
	}
	if err := validateCodexSessionCommand(w.Command); err != nil {
		return false, err
	}
	return w.SupportsResume, nil
}

func validateCodexSessionCommand(argv []string) error {
	if len(argv) < 5 || argv[1] != "exec" || argv[len(argv)-1] != "-" {
		return errors.New("native Worker command must use exec ... -s {sandbox} -")
	}
	sandbox := false
	for options := argv[2 : len(argv)-1]; len(options) > 0; options = options[1:] {
		option := options[0]
		switch option {
		case "--ephemeral", "--skip-git-repo-check", "--ignore-user-config", "--ignore-rules", "--approve-for-me", "--strict-config":
		case "-s", "--sandbox":
			if sandbox || len(options) < 2 || options[1] != "{sandbox}" {
				return errors.New("native Worker command requires a single -s {sandbox}")
			}
			sandbox = true
			options = options[1:]
		case "-m", "--model", "-c", "--config", "-p", "--profile", "--enable", "--disable", "--output-schema":
			if len(options) < 2 || strings.TrimSpace(options[1]) == "" || strings.HasPrefix(options[1], "-") || options[1] == "{action}" || options[1] == "{sandbox}" {
				return fmt.Errorf("invalid value for native Worker exec option %q", option)
			}
			options = options[1:]
		default:
			return fmt.Errorf("unsupported native Worker exec option %q", option)
		}
	}
	if !sandbox {
		return errors.New("native Worker command requires a single -s {sandbox}")
	}
	return nil
}

type codexTurn struct {
	resumeID    string
	events      string
	lastMessage string
}

// The start gate serializes source checks, claiming a successor and deletes.
func resumeSource(home string, current state, requested string) (task, state, error) {
	source, err := findTask(home, current.ResumeFrom)
	if err != nil {
		return "", state{}, fmt.Errorf("resume source: %w", err)
	}
	s, err := source.readState()
	if err != nil {
		return "", s, err
	}
	if s.TaskID != current.ResumeFrom || (s.Status != "succeeded" && s.Status != "completed") || s.RolePID != 0 {
		return "", s, fmt.Errorf("resume source %s has not succeeded", current.ResumeFrom)
	}
	if s.Mode != current.Mode {
		return "", s, fmt.Errorf("resume source %s mode is %s, requested %s", s.TaskID, s.Mode, current.Mode)
	}
	if s.WorkDir != current.WorkDir || !slices.Equal(s.Repositories, current.Repositories) {
		return "", s, fmt.Errorf("resume source %s scope differs from the requested directories", s.TaskID)
	}
	if requested != "" && s.Worker != requested {
		return "", s, fmt.Errorf("resume source %s uses worker %q, requested %q", s.TaskID, s.Worker, requested)
	}
	if !validCodexSessionID(s.SessionID) {
		return "", s, fmt.Errorf("resume source %s has no supported native session", s.TaskID)
	}
	logs := source.roundDir(s.round())
	if err := physicalDirectory(string(logs)); err != nil {
		return "", s, err
	}
	if successor, err := os.ReadFile(logs.path("session-successor")); err == nil {
		return "", s, fmt.Errorf("resume source %s already used by %s", s.TaskID, successor)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", s, err
	}
	return source, s, nil
}

func checkResumeCommand(source task, round int, worker workerConfig, executable string) error {
	var prior workerDispatch
	if err := readJSON(source.roundDir(round).path("config.json"), &prior); err != nil {
		return err
	}
	resumable, err := worker.sessionFor(executable)
	if err != nil || !resumable || worker.Name != prior.Worker.Name ||
		!slices.Equal(worker.Command, prior.Worker.Command) {
		return fmt.Errorf("resume source %s worker configuration has changed", source.id())
	}
	if len(prior.Argv) == 0 || prior.Argv[0] != executable {
		return fmt.Errorf("resume source %s worker executable has changed", source.id())
	}
	return nil
}

func (turn codexTurn) command(argv []string) []string {
	cmd := make([]string, 0, len(argv)+5)
	cmd = append(cmd, argv[:2]...)
	for _, arg := range argv[2 : len(argv)-1] {
		if arg != "--ephemeral" {
			cmd = append(cmd, arg)
		}
	}
	cmd = append(cmd, "--json", "-o", turn.lastMessage)
	if turn.resumeID != "" {
		cmd = append(cmd, "resume", turn.resumeID)
	}
	return append(cmd, "-")
}

type codexUsage struct {
	InputTokens           uint64 `json:"input_tokens"`
	CachedInputTokens     uint64 `json:"cached_input_tokens"`
	CacheWriteInputTokens uint64 `json:"cache_write_input_tokens"`
	OutputTokens          uint64 `json:"output_tokens"`
	ReasoningOutputTokens uint64 `json:"reasoning_output_tokens"`
}

type codexEvent struct {
	Type     string          `json:"type"`
	ThreadID string          `json:"thread_id"`
	Usage    *codexUsage     `json:"usage"`
	Message  string          `json:"message"`
	Error    json.RawMessage `json:"error"`
}

func (turn codexTurn) collect(exited bool, stdoutPath string, record map[string]any) ([]byte, string, error) {
	threadID, usage, providerErr, turnErr, sessionErr := readCodexEvents(turn.events)
	if usage != nil {
		record["usage"] = usage
	}
	if threadID != "" {
		record["session_id"] = threadID
	}
	if turn.resumeID != "" && sessionErr == nil && threadID != strings.ToLower(turn.resumeID) {
		sessionErr = fmt.Errorf("Codex resumed session %s, expected %s", threadID, turn.resumeID)
	}
	if sessionErr != nil {
		record["session_error"] = sessionErr.Error()
		threadID = ""
	}

	raw, err := os.ReadFile(turn.lastMessage)
	if err == nil {
		err = writeAtomic(stdoutPath, raw)
	}
	if turnErr != nil {
		record["error"] = turnErr.Error()
		return raw, "", turnErr
	}
	if !exited {
		// A failed invocation may not write a final response.
		return raw, "", providerErr
	}
	if sessionErr != nil {
		return raw, "", errors.Join(sessionErr, providerErr, err)
	}
	return raw, threadID, err
}

func readCodexEvents(path string) (id string, usage *codexUsage, providerErr, turnErr, sessionErr error) {
	stream, err := os.Open(path)
	if err != nil {
		return "", nil, nil, nil, err
	}
	defer stream.Close()
	reader := bufio.NewReader(stream)
	for {
		line, err := reader.ReadBytes('\n')
		var event codexEvent
		if json.Unmarshal(line, &event) == nil {
			switch event.Type {
			case "thread.started":
				switch {
				case !validCodexSessionID(event.ThreadID):
					sessionErr = errors.New("Codex reported an invalid thread.started UUID")
				case id != "" && !strings.EqualFold(id, event.ThreadID):
					sessionErr = errors.New("Codex reported conflicting thread.started UUIDs")
				default:
					id = strings.ToLower(event.ThreadID)
				}
			case "turn.completed":
				usage = event.Usage
			case "turn.failed":
				var failure struct {
					Message string `json:"message"`
				}
				if json.Unmarshal(event.Error, &failure) != nil {
					_ = json.Unmarshal(event.Error, &failure.Message)
				}
				if failure.Message == "" {
					failure.Message = "Codex reported turn.failed"
				}
				turnErr = errors.New(failure.Message)
			case "error":
				if event.Message != "" {
					providerErr = errors.New(event.Message)
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				sessionErr = err
			}
			break
		}
	}
	if id == "" && sessionErr == nil {
		sessionErr = errors.New("Codex did not report a thread.started UUID")
	}
	return id, usage, providerErr, turnErr, sessionErr
}
