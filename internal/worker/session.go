package worker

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

	"biu/internal/fsutil"
)

const sessionUUIDPattern = `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`

var sessionUUID = regexp.MustCompile(`^` + sessionUUIDPattern + `$`)

func ValidSessionID(id string) bool {
	return validSessionUUID(strings.TrimPrefix(id, "session-"))
}

func validSessionUUID(id string) bool {
	return sessionUUID.MatchString(id) && id != "00000000-0000-0000-0000-000000000000"
}

func (w Definition) ValidSessionID(id string) bool {
	if w.IsDSH() {
		return validDSHSessionID(id)
	}
	return validSessionUUID(id)
}

func (w Definition) SessionFor(program string) (bool, error) {
	if w.IsDSH() {
		if !validDSHCommand(w.Command, "{sandbox}") {
			return false, errors.New("DSH Worker command must use headless or --profile NAME followed by --permission-mode {sandbox} --approval-policy never -")
		}
		return w.SupportsResume, nil
	}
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

type Turn struct {
	ResumeID    string
	Events      string
	LastMessage string
	DSH         bool
}

func (turn Turn) Command(argv []string) []string {
	if turn.DSH {
		return turn.dshCommand(argv)
	}
	cmd := make([]string, 0, len(argv)+5)
	cmd = append(cmd, argv[:2]...)
	for _, arg := range argv[2 : len(argv)-1] {
		if arg != "--ephemeral" {
			cmd = append(cmd, arg)
		}
	}
	cmd = append(cmd, "--json", "-o", turn.LastMessage)
	if turn.ResumeID != "" {
		cmd = append(cmd, "resume", turn.ResumeID)
	}
	return append(cmd, "-")
}

type tokenUsage struct {
	InputTokens           uint64 `json:"input_tokens"`
	CachedInputTokens     uint64 `json:"cached_input_tokens"`
	CacheWriteInputTokens uint64 `json:"cache_write_input_tokens"`
	OutputTokens          uint64 `json:"output_tokens"`
	ReasoningOutputTokens uint64 `json:"reasoning_output_tokens"`
}

type codexEvent struct {
	Type     string          `json:"type"`
	ThreadID string          `json:"thread_id"`
	Usage    *tokenUsage     `json:"usage"`
	Message  string          `json:"message"`
	Error    json.RawMessage `json:"error"`
}

func (turn Turn) Collect(exited bool, stdoutPath string, record map[string]any) ([]byte, string, error) {
	if turn.DSH {
		return turn.collectDSH(exited, stdoutPath, record)
	}
	threadID, usage, providerErr, turnErr, sessionErr := readCodexEvents(turn.Events)
	if usage != nil {
		record["usage"] = usage
	}
	if threadID != "" {
		record["session_id"] = threadID
	}
	if turn.ResumeID != "" && sessionErr == nil && threadID != strings.ToLower(turn.ResumeID) {
		sessionErr = fmt.Errorf("Codex resumed session %s, expected %s", threadID, turn.ResumeID)
	}
	if sessionErr != nil {
		record["session_error"] = sessionErr.Error()
		threadID = ""
	}

	raw, err := os.ReadFile(turn.LastMessage)
	if err == nil {
		err = fsutil.WriteAtomic(stdoutPath, raw)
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

func readCodexEvents(path string) (id string, usage *tokenUsage, providerErr, turnErr, sessionErr error) {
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
				case !validSessionUUID(event.ThreadID):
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
