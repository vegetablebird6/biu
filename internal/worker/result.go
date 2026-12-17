package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type Result struct {
	Summary  string   `json:"summary"`
	Evidence []string `json:"evidence"`
	Untested []string `json:"untested,omitempty"`
}

func ParseResult(raw []byte) (Result, error) {
	var result Result
	if err := json.Unmarshal(raw, &result); err != nil {
		return result, fmt.Errorf("invalid worker result: %w", err)
	}
	return result, result.Validate()
}

func (result Result) Validate() error {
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

func FencedJSON(raw []byte) []byte {
	open, content, ok := bytes.Cut(bytes.TrimSpace(raw), []byte("\n"))
	if !ok || !bytes.Equal(bytes.TrimSpace(open), []byte("```json")) {
		return nil
	}
	payload, closed := bytes.CutSuffix(content, []byte("\n```"))
	if !closed || !json.Valid(payload) {
		return nil
	}
	return append(bytes.Clone(bytes.TrimSpace(payload)), '\n')
}
