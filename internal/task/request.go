package task

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

func newRequestDecoder(in io.Reader) *json.Decoder {
	// Windows PowerShell may prefix a UTF-8 pipeline value with a BOM.
	const bom = "\ufeff"
	input := bufio.NewReader(in)
	if prefix, _ := input.Peek(len(bom)); string(prefix) == bom {
		_, _ = input.Discard(len(bom))
	}
	dec := json.NewDecoder(input)
	dec.DisallowUnknownFields()
	return dec
}

func readRequest(in io.Reader) (request, error) {
	var r request
	dec := newRequestDecoder(in)
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("invalid run input: %w", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return r, errors.New("invalid run input: expected exactly one JSON object")
	}
	if strings.TrimSpace(r.Goal) == "" {
		return r, errors.New("goal is required")
	}
	return r, nil
}

func readFeedback(in io.Reader) (string, error) {
	var input struct {
		Feedback string `json:"feedback"`
	}
	dec := newRequestDecoder(in)
	if err := dec.Decode(&input); err != nil {
		return "", fmt.Errorf("invalid reopen input: %w", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return "", errors.New("invalid reopen input: expected exactly one JSON object")
	}
	if strings.TrimSpace(input.Feedback) == "" {
		return "", errors.New("feedback is required")
	}
	return input.Feedback, nil
}
