package worker

import (
	"testing"
)

func TestFencedWorkerJSONRequiresOneValue(t *testing.T) {
	const result = `{"summary":"checked","evidence":["Read sample.go"]}`
	wrap := func(body string) string { return "```json\n" + body + "\n```" }
	if got := string(FencedJSON([]byte(wrap(result)))); got != result+"\n" {
		t.Fatalf("valid fenced result: got %q", got)
	}
	for _, raw := range []string{
		"intro\n" + wrap(result),
		wrap(result) + "\nconclusion",
		wrap(result) + "\n" + wrap(result),
		wrap(result + "\n" + result),
		wrap(wrap(result)),
		"```plain\n" + result + "\n```",
		"```json\n" + result,
		wrap("{"),
	} {
		if got := FencedJSON([]byte(raw)); got != nil {
			t.Errorf("invalid fenced output %q yielded %q", raw, got)
		}
	}
}
