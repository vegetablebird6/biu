package task

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestRequestUTF8BOM(t *testing.T) {
	const bom = "\ufeff"
	const value = "核对中文目标"
	for _, test := range []struct {
		name, field string
		read        func(io.Reader) (string, error)
	}{
		{"run", "goal", func(in io.Reader) (string, error) {
			r, err := readRequest(in)
			return r.Goal, err
		}},
		{"reopen", "feedback", readFeedback},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := fmt.Sprintf(`{%q:%q}`, test.field, value)
			got, err := test.read(iotest.OneByteReader(strings.NewReader(bom + body + "\r\n")))
			if err != nil || got != value {
				t.Fatalf("UTF-8 request with BOM: got %q (%v)", got, err)
			}
			for _, bad := range []struct{ input, diagnostic string }{
				{bom + bom + body, "invalid character"},
				{" " + bom + body, "invalid character"},
				{bom + strings.TrimSuffix(body, "}") + `,"extra":true}`, "unknown field"},
				{bom + body + body, "expected exactly one JSON object"},
			} {
				if _, err := test.read(strings.NewReader(bad.input)); err == nil || !strings.Contains(err.Error(), bad.diagnostic) {
					t.Errorf("invalid request %q: wanted %q, got %v", bad.input, bad.diagnostic, err)
				}
			}
		})
	}
}
