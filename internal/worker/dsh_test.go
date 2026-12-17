package worker

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"biu/internal/fsutil"
)

const dshTestID = "session-381b8467-e63d-443d-b0af-faf021f75915"

func TestDSHCommand(t *testing.T) {
	command := []string{"dsh", "headless", "--permission-mode", "{sandbox}", "--approval-policy", "never", "-"}
	def := Definition{Command: command, SupportsResume: true}
	program := filepath.Join("node_modules", "@deepseek-ai", "dsh", "lib", "bin.js")
	if ok, err := def.SessionFor(program); !ok || err != nil {
		t.Fatalf("DSH symlink target rejected: %v, %v", ok, err)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"fixed permission", []string{"headless", "--permission-mode", "workspace-write", "--approval-policy", "never", "-"}},
		{"overridden approval", []string{"headless", "--permission-mode", "{sandbox}", "--approval-policy", "on-request", "-"}},
		{"missing stdin", command[1 : len(command)-1]},
		{"manual JSON mode", append(slices.Clone(command[1:len(command)-1]), "--json", "-")},
		{"manual resume", append(slices.Clone(command[1:len(command)-1]), "--session-id", dshTestID, "-")},
		{"writable directory", append(slices.Clone(command[1:len(command)-1]), "--add-dir", "/tmp", "-")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := Definition{Command: append([]string{"dsh"}, tc.args...), SupportsResume: true}
			if ok, err := invalid.SessionFor(program); ok || err == nil {
				t.Fatalf("invalid DSH command accepted: %v, %v", ok, err)
			}
		})
	}

	oneShot := Definition{Command: command}
	if ok, err := oneShot.SessionFor(program); ok || err != nil {
		t.Fatalf("one-shot DSH command returned %v, %v", ok, err)
	}
	genericProfileCLI := Definition{Command: []string{"tool", "--profile", "normal", "--permission-mode", "{sandbox}", "--approval-policy", "never", "-"}}
	if ok, err := genericProfileCLI.SessionFor("tool"); genericProfileCLI.IsDSH() || ok || err != nil {
		t.Fatalf("generic one-shot CLI misclassified as DSH: %v, %v", ok, err)
	}
	for id, dshOK := range map[string]bool{
		dshTestID: true,
		strings.TrimPrefix(dshTestID, "session-"):      false,
		"session-00000000-0000-0000-0000-000000000000": false,
		dshTestID + " ": false,
		"SESSION-" + strings.TrimPrefix(dshTestID, "session-"): false,
	} {
		if got := def.ValidSessionID(id); got != dshOK {
			t.Errorf("DSH session %q validity = %v", id, got)
		}
		if (Definition{}).ValidSessionID(id) && dshOK {
			t.Errorf("Codex accepted DSH session %q", id)
		}
	}
	for _, mode := range []string{ModeReadonly, ModeWrite} {
		argv := def.CommandFor(mode)
		for _, id := range []string{"", dshTestID} {
			want := append(slices.Clone(argv[:len(argv)-1]), "--json")
			if id != "" {
				want = append(want, "--session-id", id)
			}
			want = append(want, "-")
			if got := (Turn{DSH: true, ResumeID: id}).Command(argv); !slices.Equal(got, want) {
				t.Errorf("%s session command %v, want %v", mode, got, want)
			}
		}
	}
}

func TestDSHReadOnlyRequiresMacOS(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS supports DSH read-only tasks")
	}
	root, err := fsutil.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "project")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	argv := []string{"dsh", "headless", "--permission-mode", "read-only", "--approval-policy", "never", "-"}
	definition := Definition{Command: slices.Clone(argv), SupportsResume: true}
	definition.Command[3] = "{sandbox}"
	_, err = definition.ProtectReadOnly(argv, []string{repo}, filepath.Join(root, "scratch"), &Turn{DSH: true})
	if err == nil || !strings.Contains(err.Error(), "require macOS") {
		t.Fatalf("expected rejection of portable DSH read-only execution, got %v", err)
	}
}

func TestDSHNamedHeadlessProfile(t *testing.T) {
	root, err := fsutil.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	home := filepath.Join(root, "dsh-home")
	profile := filepath.Join(home, "profiles", "test-relay")
	for _, dir := range []string{profile, repo} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DSH_HOME", home)
	for _, name := range []string{"--help", "../relay", "relay/test", `relay\test`, "node_modules", "web", "desktop", "tui"} {
		def := Definition{Command: []string{"dsh", "--profile", name, "--permission-mode", "{sandbox}", "--approval-policy", "never", "-"}, SupportsResume: true}
		if resume, err := def.SessionFor("dsh"); resume || err == nil {
			t.Errorf("unsafe DSH profile accepted: %q", name)
		}
	}
	command := []string{"dsh", "--profile", "test-relay", "--permission-mode", "{sandbox}", "--approval-policy", "never", "-"}
	def := Definition{Command: command, SupportsResume: true}
	if resume, err := def.SessionFor("dsh"); !resume || err != nil {
		t.Fatalf("named DSH command rejected: %v, %v", resume, err)
	}
	argv := def.CommandFor(ModeWrite)
	explicitDefault := slices.Clone(argv)
	explicitDefault[2] = "headless"
	if _, err := DSHWriteEnvironment(explicitDefault, []string{repo}); err == nil || !strings.Contains(err.Error(), "DSH profile \"headless\"") {
		t.Fatalf("missing explicitly named headless profile was accepted: %v", err)
	}
	for _, bundles := range []string{"", `["@deepseek-ai/dsh-web-app"]`, `["@deepseek-ai/dsh-base","@deepseek-ai/dsh-headless"]`} {
		if bundles != "" {
			writeTestFile(filepath.Join(profile, "package.json"), `{"dsh":{"profile":{"bundles":`+bundles+`}}}`)
		}
		env, err := DSHWriteEnvironment(argv, []string{repo})
		if strings.Contains(bundles, "dsh-headless") {
			if err != nil || !slices.Equal(env, []string{"DSH_HOME=" + home}) {
				t.Fatalf("headless profile environment = %v, %v", env, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "DSH profile") {
			t.Errorf("missing or interactive profile passed validation: %v, %v", env, err)
		}
	}
	want := append(slices.Clone(argv[:len(argv)-1]), "--json", "--session-id", dshTestID, "-")
	if got := (Turn{DSH: true, ResumeID: dshTestID}).Command(argv); !slices.Equal(got, want) {
		t.Errorf("named DSH resume command = %v, want %v", got, want)
	}
}

func TestDSHCollect(t *testing.T) {
	const opening = `{"type":"session","sessionId":"` + dshTestID + `"}` + "\n"
	const start = `{"type":"status","phase":"step_start"}` + "\n"
	const used = `{"type":"status","phase":"step_end","usage":{"inputTokens":12,"outputTokens":7,"cacheReadTokens":5,"cacheWriteTokens":3,"reasoningTokens":2}}` + "\n"
	const usedBare = `{"type":"status","phase":"step_end","usage":{"inputTokens":11,"outputTokens":4}}` + "\n"
	const endWithoutUsage = `{"type":"status","phase":"step_end"}` + "\n"
	const truncatedTool = `{"type":"tool_result","truncated":true}` + "\n"
	const final = `{"type":"final","sessionId":"` + dshTestID + `","reason":{"kind":"completed"},"text":"{\n\"summary\":\"ok\",\"evidence\":[\"read\"]}"}` + "\n"
	const failed = `{"type":"final","sessionId":"` + dshTestID + `","reason":{"kind":"error"},"text":"failed"}` + "\n"
	const otherID = "session-581b8467-e63d-443d-b0af-faf021f75915"
	const answer = "{\n\"summary\":\"ok\",\"evidence\":[\"read\"]}"
	mixed := &tokenUsage{InputTokens: 31, CachedInputTokens: 5, CacheWriteInputTokens: 3, OutputTokens: 11, ReasoningOutputTokens: 2}
	for _, tc := range []struct {
		name      string
		events    string
		resume    string
		exitError bool
		wantUsage *tokenUsage
		wantError string
	}{
		{name: "fresh", events: opening + start + used + truncatedTool + start + usedBare + final, wantUsage: mixed},
		{name: "resume", events: opening + start + usedBare + start + used + final, resume: dshTestID, wantUsage: mixed},
		{name: "missing usage", events: opening + start + used + start + endWithoutUsage + final},
		{name: "missing step end", events: opening + start + used + start + final},
		{name: "no steps", events: opening + final},
		{name: "missing required counters", events: opening + start + strings.Replace(used, `"inputTokens":12,`, "", 1) + final},
		{name: "usage overflow", events: opening + start + strings.Replace(used, `"inputTokens":12,`, `"inputTokens":18446744073709551615,`, 1) + final},
		{name: "final failure", events: opening + start + used + start + usedBare + failed, wantUsage: mixed, wantError: "reason is not completed"},
		{name: "failed exit with final", events: opening + start + used + start + usedBare + final, exitError: true, wantUsage: mixed, wantError: "exited unsuccessfully"},
		{name: "mismatched resume", events: opening + final, resume: otherID, wantError: "does not match the requested session"},
		{name: "mismatched final", events: opening + strings.Replace(final, dshTestID, otherID, 1), wantError: "does not match the opening session"},
		{name: "duplicate session", events: opening + opening + final, wantError: "duplicate session"},
		{name: "missing session", events: final, wantError: "opening session event"},
		{name: "invalid session", events: strings.Replace(opening, dshTestID, "arbitrary", 1) + final, wantError: "invalid or duplicate session"},
		{name: "missing final", events: opening + used, wantError: "complete final event"},
		{name: "missing final text", events: opening + `{"type":"final","sessionId":"` + dshTestID + `","reason":{"kind":"completed"}}` + "\n", wantError: "complete final event"},
		{name: "truncated terminal", events: opening + strings.TrimSuffix(final, "\n"), wantError: "truncated"},
		{name: "bounded final", events: opening + strings.Replace(final, `"reason"`, `"truncated":true,"reason"`, 1), wantError: "complete final event"},
		{name: "extra event", events: opening + final + used, wantError: "after the final"},
		{name: "malformed event", events: opening + "{\n" + final, wantError: "invalid DSH event"},
		{name: "runtime error", events: `{"type":"error","message":"connection failed"}` + "\n", wantError: "connection failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			events := filepath.Join(dir, "events.jsonl")
			writeTestFile(events, tc.events)
			stdout := filepath.Join(dir, "stdout.json")
			record := make(map[string]any)
			raw, id, err := (Turn{DSH: true, ResumeID: tc.resume, Events: events}).Collect(!tc.exitError, stdout, record)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || id != "" || record["session_id"] != nil {
					t.Fatalf("failed turn returned session %q, record %#v, error %v", id, record, err)
				}
			} else {
				if err != nil || id != dshTestID || string(raw) != answer || record["session_id"] != dshTestID {
					t.Fatalf("DSH result %q, session %q, record %#v, error %v", raw, id, record, err)
				}
				if stored, err := os.ReadFile(stdout); err != nil || string(stored) != answer {
					t.Fatalf("DSH stdout %q, error %v", stored, err)
				}
			}
			if tc.wantUsage == nil {
				if record["usage"] != nil {
					t.Fatalf("unexpected DSH usage %#v", record["usage"])
				}
			} else if got, ok := record["usage"].(*tokenUsage); !ok || *got != *tc.wantUsage {
				t.Fatalf("DSH usage %#v, want %#v", got, tc.wantUsage)
			}
		})
	}
}

func TestDSHStepUsageTotals(t *testing.T) {
	for _, tc := range []struct {
		name     string
		raw      string
		want     tokenUsage
		rejected bool
	}{
		{name: "implied cache input", raw: `{"totalTokens":125,"inputTokens":20,"outputTokens":5}`, want: tokenUsage{InputTokens: 120, OutputTokens: 5}},
		{name: "partially known cache buckets", raw: `{"totalTokens":125,"inputTokens":20,"outputTokens":5,"cacheReadTokens":10}`, want: tokenUsage{InputTokens: 120, OutputTokens: 5, CachedInputTokens: 10}},
		{name: "matching known cache buckets", raw: `{"totalTokens":125,"inputTokens":20,"outputTokens":5,"cacheReadTokens":10,"cacheWriteTokens":90,"reasoningTokens":3}`, want: tokenUsage{InputTokens: 120, OutputTokens: 5, CachedInputTokens: 10, CacheWriteInputTokens: 90, ReasoningOutputTokens: 3}},
		{name: "contradictory known cache buckets", raw: `{"totalTokens":125,"inputTokens":20,"outputTokens":5,"cacheReadTokens":10,"cacheWriteTokens":20}`, rejected: true},
		{name: "overreported cache", raw: `{"totalTokens":125,"inputTokens":20,"outputTokens":5,"cacheReadTokens":110}`, rejected: true},
		{name: "total smaller than output", raw: `{"totalTokens":4,"inputTokens":0,"outputTokens":5}`, rejected: true},
		{name: "reasoning exceeds output", raw: `{"totalTokens":125,"inputTokens":20,"outputTokens":5,"reasoningTokens":6}`, rejected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var usage tokenUsage
			if ok := addDSHStepUsage(&usage, []byte(tc.raw)); ok == tc.rejected || usage != tc.want {
				t.Fatalf("usage %+v, accepted %v, want %+v, accepted %v", usage, ok, tc.want, !tc.rejected)
			}
		})
	}
}
