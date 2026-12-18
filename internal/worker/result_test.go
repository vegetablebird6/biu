package worker

import "testing"

func TestParseResultPreservesText(t *testing.T) {
	for _, raw := range []string{
		"  检查完成。\r\n",
		"{}",
		"```json\n" + `{"message":"a "quoted" value"}` + "\n```\n",
	} {
		got, err := ParseResult([]byte(raw))
		if err != nil || got.Text != raw || got.Summary != "" || len(got.Evidence) != 0 {
			t.Errorf("ParseResult(%q) = %+v, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", " \r\n\t　", "\xff"} {
		if _, err := ParseResult([]byte(raw)); err == nil {
			t.Errorf("ParseResult(%q) succeeded", raw)
		}
	}
}
