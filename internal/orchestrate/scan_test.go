package orchestrate

import "testing"

func subagentArgs(agent, prompt string) string {
	return `{"agent":"` + agent + `","description":"do it",` +
		`"prompt":"` + prompt + `"}`
}

func scanMessages(t *testing.T) []Message {
	t.Helper()
	return []Message{
		{Role: "system", Content: "s"},
		{Role: "user", Content: "add a doc comment"},
		{Role: "assistant", ToolCalls: []ToolCall{{
			ID:   "call1",
			Type: "function",
			Function: CallFunction{
				Name: "subagent",
				Arguments: subagentArgs(
					"worker", "add doc comment to reverse.go"),
			},
		}}},
		{Role: "tool", ToolCallID: "call1",
			Content: "The subagent is working in the background " +
				"(sessionID: ses_aaa111). You will be notified."},
		{Role: "assistant", Content: "Worker launched."},
		{Role: "user", Content: `<background-result kind="subagent" ` +
			`sessionID="ses_aaa111" state="completed" description="x">` +
			`done</background-result>`},
		{Role: "assistant", ToolCalls: []ToolCall{{
			ID:   "call2",
			Type: "function",
			Function: CallFunction{
				Name:      "subagent",
				Arguments: subagentArgs("checker", "verify the claim"),
			},
		}}},
		{Role: "tool", ToolCallID: "call2",
			Content: "The subagent is working in the background " +
				"(sessionID: ses_bbb222). You will be notified."},
	}
}

func TestScanOutstandingWorkerReported(t *testing.T) {
	// The worker's background-result arrived; only the checker runs.
	outstanding, checkerReported := ScanOutstanding(scanMessages(t))
	if checkerReported {
		t.Error("checker should not be reported done yet")
	}
	if len(outstanding) != 1 || outstanding[0].Agent != "checker" ||
		outstanding[0].Session != "ses_bbb222" {
		t.Errorf("outstanding = %+v, want the checker ses_bbb222", outstanding)
	}
}

func TestScanOutstandingNothingDone(t *testing.T) {
	msgs := scanMessages(t)
	msgs = msgs[:4] // cut before the worker's background-result
	outstanding, _ := ScanOutstanding(msgs)
	if len(outstanding) != 1 || outstanding[0].Agent != "worker" {
		t.Errorf("outstanding = %+v, want the worker", outstanding)
	}
}

func TestScanCallsParsesArgs(t *testing.T) {
	calls := ScanCalls(scanMessages(t))
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(calls))
	}
	if calls[0].Agent != "worker" ||
		calls[0].Prompt != "add doc comment to reverse.go" ||
		calls[0].Session != "ses_aaa111" {
		t.Errorf("call 0 = %+v", calls[0])
	}
	if calls[1].Agent != "checker" || calls[1].Session != "ses_bbb222" {
		t.Errorf("call 1 = %+v", calls[1])
	}
}

func TestScanCallsToleratesMalformed(t *testing.T) {
	msgs := []Message{{Role: "assistant", ToolCalls: []ToolCall{{
		ID: "bad", Function: CallFunction{Name: "subagent", Arguments: `{nope`},
	}}}}
	calls := ScanCalls(msgs)
	if len(calls) != 1 || calls[0].Agent != "" {
		t.Errorf("calls = %+v, want one call with no agent", calls)
	}
}

func TestSameTask(t *testing.T) {
	a := SubagentCall{Agent: "worker", Prompt: "add  doc\ncomment"}
	b := SubagentCall{Agent: "worker", Prompt: "add doc comment"}
	c := SubagentCall{Agent: "checker", Prompt: "add doc comment"}
	d := SubagentCall{Agent: "worker", Prompt: "something else"}
	if !SameTask(a, b) {
		t.Error("whitespace-differing identical tasks should match")
	}
	if SameTask(a, c) || SameTask(a, d) {
		t.Error("different agent or prompt should not match")
	}
}

func TestMessageTextParts(t *testing.T) {
	m := Message{Content: []any{
		map[string]any{"text": "a"},
		map[string]any{"type": "other"},
		map[string]any{"text": "b"},
	}}
	if m.Text() != "ab" {
		t.Errorf("Text() = %q", m.Text())
	}
}
