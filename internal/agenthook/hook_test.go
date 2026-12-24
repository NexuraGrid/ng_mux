package agenthook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func noEnv(string) string { return "" }

// Agents found in the environment of real hooks, top level and nested.
func TestReportNested(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		env        map[string]string
		want       string
	}{
		{"codex", Codex, nil, "--kind codex --session s1 --state working"},
		{"codex in claude", Codex, map[string]string{"CLAUDECODE": "1", "CLAUDE_PID": "7"}, ""},
		{"codex in codex", Codex, map[string]string{"CODEX_THREAD_ID": "s0"}, ""},
		{"claude", Claude, map[string]string{"CLAUDECODE": "1", "CLAUDE_PID": "7"}, "--kind claude --session s1 --pid 7 --state working"},
		{"claude in codex", Claude, map[string]string{"CLAUDECODE": "1", "CLAUDE_PID": "7", "CODEX_THREAD_ID": "s0"}, ""},
	} {
		in := `{"session_id":"s1","hook_event_name":"UserPromptSubmit"}`
		got := strings.Join(Report(tc.kind, []byte(in), func(k string) string { return tc.env[k] }), " ")
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestReport(t *testing.T) {
	const s = `"session_id":"s1",`
	for _, tc := range []struct{ name, in, want string }{
		{"start", `{` + s + `"hook_event_name":"SessionStart","source":"startup"}`, "--state idle"},
		{"compact", `{` + s + `"hook_event_name":"SessionStart","source":"compact"}`, ""},
		{"prompt", `{` + s + `"hook_event_name":"UserPromptSubmit"}`, "--state working"},
		{"permission", `{` + s + `"hook_event_name":"PermissionRequest","tool_name":"Bash"}`, "--state blocked --for Bash"},
		{"tool done", `{` + s + `"hook_event_name":"PostToolUse","tool_name":"Bash"}`, "--state working --from blocked --for Bash"},
		{"tool failed", `{` + s + `"hook_event_name":"PostToolUseFailure","tool_name":"Bash"}`, "--state working --from blocked --for Bash"},
		{"subagent tool", `{` + s + `"hook_event_name":"PostToolUse","tool_name":"Read","agent_id":"a1"}`, "--state working --from blocked --for a1/Read"},
		{"subagent stop", `{` + s + `"hook_event_name":"Stop","agent_id":"a1"}`, ""},
		{"stop", `{` + s + `"hook_event_name":"Stop","last_assistant_message":"done"}`, "--state idle --message done"},
		{"rate limit", `{` + s + `"hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"API Error"}`, "--state limited"},
		{"other failure", `{` + s + `"hook_event_name":"StopFailure","error":"server_error"}`, "--state idle"},
		{"interrupt", `{` + s + `"hook_event_name":"Interrupt","reason":"stop"}`, "--state idle"},
		{"end", `{` + s + `"hook_event_name":"SessionEnd"}`, "--state exited"},
		{"unrelated", `{` + s + `"hook_event_name":"PreCompact"}`, ""},
		{"garbage", `not json`, ""},
	} {
		want := ""
		if tc.want != "" {
			want = "--kind claude --session s1 " + tc.want
		}
		if got := strings.Join(Report(Claude, []byte(tc.in), noEnv), " "); got != want {
			t.Errorf("%s: got %q, want %q", tc.name, got, want)
		}
	}
}

func TestReportClipsMessage(t *testing.T) {
	long := strings.Repeat("ñ", maxMessage)
	args := Report(Claude, []byte(`{"hook_event_name":"Stop","last_assistant_message":"a`+long+`"}`), noEnv)
	msg := args[len(args)-1]
	if len(msg) > maxMessage || len(msg) < maxMessage-4 || !utf8.ValidString(msg) {
		t.Fatalf("message of %d bytes, valid %v", len(msg), utf8.ValidString(msg))
	}
}

func TestStatusline(t *testing.T) {
	got := strings.Join(Statusline([]byte(`{"session_id":"s1","rate_limits":{
		"five_hour":{"used_percentage":12.5,"resets_at":100},
		"seven_day":{"used_percentage":40,"resets_at":200}}}`)), " ")
	if want := "--kind claude --session s1 --usage 40 --resets-at 200"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	for _, in := range []string{`{"session_id":"s1"}`, `{"rate_limits":{"five_hour":{}}}`, `nope`} {
		if got := Statusline([]byte(in)); got != nil {
			t.Errorf("%s: got %q, want nothing", in, got)
		}
	}
}

func TestCodexUsage(t *testing.T) {
	rec := func(limits string) string {
		return `{"type":"event_msg","payload":{"type":"token_count","rate_limits":` + limits + `}}` + "\n"
	}
	ok := rec(`{"primary":{"used_percent":57.0,"resets_at":100},"secondary":{"used_percent":32.0,"resets_at":200},"rate_limit_reached_type":null}`)
	other := `{"type":"event_msg","payload":{"type":"agent_message","message":"\"rate_limits\""}}` + "\n"
	for _, tc := range []struct{ name, file, want string }{
		{"last record wins", rec(`{"primary":{"used_percent":1,"resets_at":1}}`) + ok + other, "--usage 57 --resets-at 100 --state idle"},
		{"limit reached without windows", ok + rec(`{"primary":null,"secondary":null,"rate_limit_reached_type":"primary"}`), "--state limited"},
		{"only the tail is read", ok + strings.Repeat(other, transcriptTail/len(other)+2), "--state idle"},
		{"cut first line", strings.Repeat("x", transcriptTail) + "\n" + ok, "--usage 57 --resets-at 100 --state idle"},
		{"unknown format", rec(`"soon"`), "--state idle"},
		{"empty", "", "--state idle"},
	} {
		path := filepath.Join(t.TempDir(), "session.jsonl")
		if err := os.WriteFile(path, []byte(tc.file), 0o600); err != nil {
			t.Fatal(err)
		}
		in := `{"hook_event_name":"Stop","transcript_path":"` + filepath.ToSlash(path) + `"}`
		if got, want := strings.Join(Report(Codex, []byte(in), noEnv), " "), "--kind codex "+tc.want; got != want {
			t.Errorf("%s: got %q, want %q", tc.name, got, want)
		}
	}
	if got := codexUsage(filepath.Join(t.TempDir(), "missing")); got.known {
		t.Errorf("usage of a missing file: %+v", got)
	}
}
