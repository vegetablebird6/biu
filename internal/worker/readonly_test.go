package worker

import (
	"slices"
	"testing"
)

func TestNativeReadOnlyArgs(t *testing.T) {
	for _, program := range []string{"codex", "traecli"} {
		argv := []string{program, "exec", "--skip-git-repo-check", "-s", "read-only", "-"}
		got, ok := nativeReadOnlyArgs(argv)
		want := append(slices.Clone(argv[:len(argv)-1]), "-c", `approval_policy="never"`, "-")
		if !ok || !slices.Equal(got, want) {
			t.Fatalf("unexpected native read-only command: %v, accepted=%v", got, ok)
		}
		argv = slices.Insert(argv, len(argv)-1, "-m", "sample-model", "-c", `model="other-model"`,
			"-c", `model_provider="Custom Provider"`, "-c", `model_reasoning_effort="provider-specific"`,
			"--ephemeral", "--ignore-user-config", "--ignore-rules", "-c", `approval_policy="never"`)
		got, ok = nativeReadOnlyArgs(argv)
		if !ok || !slices.Equal(got, argv) {
			t.Fatalf("explicit CLI settings changed: %v, accepted=%v", got, ok)
		}
	}
	for _, options := range [][]string{
		{"-m", "sample-model"},
		{"-s", "workspace-write"},
		{"-s", "read-only", "--sandbox", "workspace-write"},
		{"-s", "read-only", "--dangerously-bypass-approvals-and-sandbox"},
		{"-s", "read-only", "-c", "sandbox_mode=workspace-write"},
		{"-s", "read-only", "-c", `approval_policy="on-request"`},
		{"-s", "read-only", "--dangerously-bypass-hook-trust"},
		{"-s", "read-only", "-c", "mcp_servers.fake.command=/usr/bin/true"},
		{"-s", "read-only", "-c", `model_provider={name="custom"}`},
		{"-s", "read-only", "-c", "model=\"gpt\"\n[sandbox]"},
		{"-s", "read-only", "--remote", "http://localhost:9999"},
		{"-s", "read-only", "--cd", "elsewhere"},
	} {
		cmd := append(append([]string{"codex", "exec"}, options...), "-")
		if out, ok := nativeReadOnlyArgs(cmd); ok {
			t.Errorf("unexpected acceptance for %v: %v", cmd, out)
		}
	}
}
