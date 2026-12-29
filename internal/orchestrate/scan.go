// Conversation scanning: rebuild worker status from the messages
// opencode sends, as section 4 of the design requires. A subagent
// call is outstanding when its tool result says the subagent is
// working in the background and no later <background-result> user
// message carries the same ses_ ID. Compaction checkpoint entries
// still running are merged in as outstanding calls too.
package orchestrate

import (
	"regexp"
	"strings"
)

// Message is one entry of a chat request's messages array (OpenAI
// shape; only the fields conductor inspects are decoded).
type Message struct {
	Role      string     `json:"role"`
	Content   any        `json:"content"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	// ToolCallID links a tool result back to its call.
	ToolCallID string `json:"tool_call_id,omitempty"`
}

// bgSessionPattern matches the "working in the background" tool
// result opencode returns for a dispatched subagent.
var bgSessionPattern = regexp.MustCompile(
	`working in the background \(sessionID: (ses_[^)]+)\)`)

// brSessionPattern matches the sessionID attribute of a
// <background-result> tag in a user message.
var brSessionPattern = regexp.MustCompile(
	`<background-result[^>]*sessionID="(ses_[^"]+)"`)

// Text returns a message's content as a string. Content may be a
// plain string or an array of parts; parts without text are skipped.
func (m Message) Text() string {
	switch c := m.Content.(type) {
	case string:
		return c
	case []any:
		var sb strings.Builder
		for _, p := range c {
			if pm, ok := p.(map[string]any); ok {
				if s, ok := pm["text"].(string); ok {
					sb.WriteString(s)
				}
			}
		}
		return sb.String()
	}
	return ""
}

// SubagentCall is one subagent tool call found in the conversation,
// with the session opencode assigned it (empty until the tool result
// arrives).
type SubagentCall struct {
	ID      string
	Agent   string
	Prompt  string
	Session string // ses_ ID from the background tool result
}

// ScanCalls extracts every subagent tool call from the messages, in
// order, paired with its tool result when present.
func ScanCalls(messages []Message) []SubagentCall {
	var calls []SubagentCall
	byID := map[string]int{}
	for i := range messages {
		m := &messages[i]
		if m.Role == "assistant" {
			for _, tc := range m.ToolCalls {
				if tc.Function.Name != SubagentTool {
					continue
				}
				// History scan: no policy enforcement here, so
				// no fallback allowlist is applied.
				args, _ := CheckSubagentArgs(
					tc.Function.Arguments, nil)
				c := SubagentCall{ID: tc.ID}
				if args != nil {
					c.Agent, _ = args["agent"].(string)
					c.Prompt, _ = args["prompt"].(string)
				}
				calls = append(calls, c)
				byID[tc.ID] = len(calls) - 1
			}
		}
		if m.Role == "tool" && m.ToolCallID != "" {
			if idx, ok := byID[m.ToolCallID]; ok {
				loc := bgSessionPattern.FindStringSubmatch(m.Text())
				if loc != nil {
					calls[idx].Session = loc[1]
				}
			}
		}
	}
	return calls
}

// completedSessions collects every sessionID that a <background-result>
// user message has reported.
func completedSessions(messages []Message) map[string]bool {
	done := map[string]bool{}
	for _, m := range messages {
		if m.Role != "user" {
			continue
		}
		matches := brSessionPattern.FindAllStringSubmatch(m.Text(), -1)
		for _, loc := range matches {
			done[loc[1]] = true
		}
	}
	return done
}

// ScanOutstanding reports the subagent calls still running: dispatched
// (a background sessionID exists) but with no <background-result>
// user message afterwards, plus checkpoint entries still running
// (merged via ReconcileOutstanding). It also reports whether any
// checker report has arrived, which marks fix rounds.
func ScanOutstanding(messages []Message) (outstanding []SubagentCall,
	checkerReported bool) {
	calls := ScanCalls(messages)
	done := completedSessions(messages)
	calls = ReconcileOutstanding(calls, ParseCheckpoints(messages),
		done)
	for _, c := range calls {
		if c.Session != "" && !done[c.Session] {
			outstanding = append(outstanding, c)
		}
		if c.Agent == "checker" && c.Session != "" && done[c.Session] {
			checkerReported = true
		}
	}
	return outstanding, checkerReported
}

// CountCheckerReports counts completed checker dispatches: a checker
// call whose background-result has arrived. Each report opens one fix
// round for the review limit.
func CountCheckerReports(messages []Message) int {
	done := completedSessions(messages)
	n := 0
	for _, c := range ScanCalls(messages) {
		if c.Agent == "checker" && c.Session != "" && done[c.Session] {
			n++
		}
	}
	return n
}

// SameTask reports whether two calls dispatch the same agent with the
// same (whitespace-normalised) prompt, used to block duplicate
// dispatches while a task is outstanding.
func SameTask(a, b SubagentCall) bool {
	if a.Agent == "" || a.Agent != b.Agent {
		return false
	}
	return strings.Join(strings.Fields(a.Prompt), " ") ==
		strings.Join(strings.Fields(b.Prompt), " ")
}
