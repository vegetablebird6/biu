package worker

import (
	"errors"
	"strings"
	"unicode/utf8"
)

type Result struct {
	Text     string   `json:"text,omitempty"`
	Summary  string   `json:"summary,omitempty"`
	Evidence []string `json:"evidence,omitempty"`
	Untested []string `json:"untested,omitempty"`
}

func ParseResult(raw []byte) (Result, error) {
	text := string(raw)
	if err := validateResultText(text); err != nil {
		return Result{}, err
	}
	return Result{Text: text}, nil
}

func (result Result) Validate() error {
	if result.Text != "" {
		return validateResultText(result.Text)
	}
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

func validateResultText(text string) error {
	if !utf8.ValidString(text) {
		return errors.New("worker result is not valid UTF-8")
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("worker result is empty")
	}
	return nil
}
