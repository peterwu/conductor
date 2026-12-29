package orchestrate

import (
	"fmt"
	"testing"
)

func subagentArgs(agent, prompt string) string {
	return `{"agent":"` + agent + `","description":"do it",` +
		`"prompt":"` + prompt + `"}`
}

// dispatchMsg builds one assistant message with a subagent call per
// agent given, calls numbered call0, call1, ...
func dispatchMsg(agents ...string) Message {
	var tcs []ToolCall
	for i, a := range agents {
		tcs = append(tcs, ToolCall{
			ID:   fmt.Sprintf("call%d", i),
			Type: "function",
			Function: CallFunction{
				Name:      SubagentTool,
				Arguments: subagentArgs(a, fmt.Sprintf("task %d", i)),
			},
		})
	}
	return Message{Role: "assistant", ToolCalls: tcs}
}

// bgResultMsg builds the tool result opencode returns when a
// subagent is dispatched in the background.
func bgResultMsg(callID, session string) Message {
	return Message{Role: "tool", ToolCallID: callID,
		Content: "The subagent is working in the background " +
			"(sessionID: " + session + "). You will be notified."}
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

func TestScanCallsParallelDispatch(t *testing.T) {
	// Nine calls in one assistant message: growing the calls slice
	// must not orphan the byID pointers and lose session IDs.
	var agents []string
	for i := range 9 {
		if i%2 == 0 {
			agents = append(agents, "worker")
		} else {
			agents = append(agents, "checker")
		}
	}
	msgs := []Message{dispatchMsg(agents...)}
	want := make([]string, 9)
	for i := range 9 {
		want[i] = fmt.Sprintf("ses_x%d", i)
		msgs = append(msgs, bgResultMsg(
			fmt.Sprintf("call%d", i), want[i]))
	}
	calls := ScanCalls(msgs)
	if len(calls) != 9 {
		t.Fatalf("calls = %d, want 9", len(calls))
	}
	for i, c := range calls {
		if c.Session != want[i] {
			t.Errorf("call %d session = %q, want %q",
				i, c.Session, want[i])
		}
	}
}

func TestScanCallsOutOfOrderResults(t *testing.T) {
	// Tool results arrive in a different order than the calls.
	msgs := []Message{
		dispatchMsg("worker", "checker", "worker", "checker")}
	for _, i := range []int{3, 1, 0, 2} {
		msgs = append(msgs, bgResultMsg(
			fmt.Sprintf("call%d", i), fmt.Sprintf("ses_y%d", i)))
	}
	calls := ScanCalls(msgs)
	if len(calls) != 4 {
		t.Fatalf("calls = %d, want 4", len(calls))
	}
	for i, c := range calls {
		want := fmt.Sprintf("ses_y%d", i)
		if c.Session != want {
			t.Errorf("call %d session = %q, want %q",
				i, c.Session, want)
		}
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
