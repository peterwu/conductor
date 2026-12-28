package server

import (
	"encoding/json"
	"strings"
	"testing"
)

// sse builds one event-stream frame from a payload.
func sse(payload map[string]any) string {
	data, _ := json.Marshal(payload)
	return "data: " + string(data) + "\n\n"
}

func sseContent(text string) string {
	return sse(map[string]any{"choices": []any{map[string]any{
		"index": 0,
		"delta": map[string]any{"content": text},
	}}})
}

func sseToolCall(index int, id, name, args string) string {
	return sse(map[string]any{"choices": []any{map[string]any{
		"index": 0,
		"delta": map[string]any{"tool_calls": []any{map[string]any{
			"index":    index,
			"id":       id,
			"type":     "function",
			"function": map[string]any{"name": name, "arguments": args},
		}}},
	}}})
}

func sseFinish(reason string) string {
	return sse(map[string]any{"choices": []any{map[string]any{
		"index":         0,
		"delta":         map[string]any{},
		"finish_reason": reason,
	}}})
}

// collectStream parses a rewritten stream into content text and tool
// calls, plus the last finish_reason seen.
func collectStream(t *testing.T, raw []byte) (
	content string, calls []map[string]any, finish string,
) {
	t.Helper()
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimPrefix(line, "data:")
		line = strings.TrimSpace(line)
		if line == "" || line == "[DONE]" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("frame not JSON: %s", line)
		}
		choices, _ := m["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		c0, _ := choices[0].(map[string]any)
		if fr, ok := c0["finish_reason"].(string); ok && fr != "" {
			finish = fr
		}
		delta, _ := c0["delta"].(map[string]any)
		if delta == nil {
			continue
		}
		if s, ok := delta["content"].(string); ok {
			content += s
		}
		tcs, _ := delta["tool_calls"].([]any)
		for _, tc := range tcs {
			tcm, _ := tc.(map[string]any)
			calls = append(calls, tcm)
		}
	}
	return content, calls, finish
}

func TestRewriteStreamKeepsAndDrops(t *testing.T) {
	raw := []byte(
		sseContent("Dispatching.") +
			sseToolCall(0, "c1", "subagent", `{bad`) +
			sseToolCall(1, "c2", "read", `{"filePath":"x"}`) +
			sseToolCall(2, "c3", "subagent",
				`{"agent":"worker","prompt":"do it"}`) +
			sseFinish("tool_calls") + "\n\n" + "data: [DONE]\n\n")
	apply := func(info ToolCallInfo) CallDecision {
		switch info.ID {
		case "c1":
			return CallDecision{Fix: "fix one"}
		case "c3":
			return CallDecision{
				Keep:      true,
				Arguments: `{"agent":"worker","prompt":"do it"}`,
			}
		}
		t.Errorf("apply called for non-subagent call %q", info.Name)
		return CallDecision{}
	}
	out, fixes := rewriteStream(raw, apply)
	content, calls, finish := collectStream(t, out)
	if len(fixes) != 1 || fixes[0] != "fix one" {
		t.Errorf("fixes = %v", fixes)
	}
	if !strings.Contains(content, "Dispatching.") ||
		!strings.Contains(content, "fix one") {
		t.Errorf("content = %q", content)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2 (read kept, one subagent kept)",
			len(calls))
	}
	if finish != "tool_calls" {
		t.Errorf("finish = %q, want tool_calls", finish)
	}
	if !strings.HasSuffix(string(out), "data: [DONE]\n\n") {
		t.Errorf("stream lost its [DONE] frame: %q", out)
	}
}

func TestRewriteStreamAllDroppedForcesStop(t *testing.T) {
	raw := []byte(sseToolCall(0, "c1", "subagent", `{bad`) +
		sseFinish("tool_calls") + "\n\n")
	apply := func(info ToolCallInfo) CallDecision {
		return CallDecision{Fix: "fix one"}
	}
	out, _ := rewriteStream(raw, apply)
	_, _, finish := collectStream(t, out)
	if finish != "stop" {
		t.Errorf("finish = %q, want stop when every call was dropped", finish)
	}
}

func TestRewriteJSONKeepsAndDrops(t *testing.T) {
	raw := []byte(`{"choices":[{"index":0,` +
		`"finish_reason":"tool_calls","message":{
		"role":"assistant","content":"Working.","tool_calls":[
			{"index":0,"id":"c1","type":"function",
			 "function":{"name":"subagent","arguments":"{bad"}},
			{"index":1,"id":"c2","type":"function",
			 "function":{"name":"grep","arguments":"{}"}}
		]}}]}`)
	apply := func(info ToolCallInfo) CallDecision {
		return CallDecision{Fix: "fix one"}
	}
	out, fixes := rewriteJSON(raw, apply)
	var m struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   string           `json:"content"`
				ToolCalls []map[string]any `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if len(fixes) != 1 {
		t.Errorf("fixes = %v", fixes)
	}
	if len(m.Choices) != 1 {
		t.Fatal("missing choice")
	}
	c := m.Choices[0]
	// The grep call survives, so the turn still ends in tool_calls.
	if c.FinishReason != "tool_calls" {
		t.Errorf("finish = %q, want tool_calls (grep call kept)",
			c.FinishReason)
	}
	if len(c.Message.ToolCalls) != 1 ||
		c.Message.ToolCalls[0]["id"] != "c2" {
		t.Errorf("tool_calls = %v, want only the grep call",
			c.Message.ToolCalls)
	}
	if !strings.Contains(c.Message.Content, "Working.") ||
		!strings.Contains(c.Message.Content, "fix one") {
		t.Errorf("content = %q", c.Message.Content)
	}
}

func TestRewriteJSONWithoutSubagentPassesThrough(t *testing.T) {
	raw := []byte(`{"choices":[{"message":{"tool_calls":[
		{"index":0,"id":"c1","function":{"name":"grep","arguments":"{}"}}
	]}}]}`)
	out, fixes := rewriteJSON(raw, func(ToolCallInfo) CallDecision {
		panic("must not be called")
	})
	if string(out) != string(raw) || len(fixes) != 0 {
		t.Errorf("body or fixes changed: %s %v", out, fixes)
	}
}
