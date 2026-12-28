package server

import "encoding/json"

// rewriteJSON applies the same decisions to a non-streaming
// chat-completion response. Subagent calls are kept with cleaned
// arguments or dropped with a corrective message appended to the
// assistant content; when every call is dropped the message ends with
// finish_reason "stop" instead of "tool_calls".
func rewriteJSON(raw []byte, apply func(ToolCallInfo) CallDecision) ([]byte,
	[]string) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return raw, nil
	}
	choices, _ := m["choices"].([]any)
	if len(choices) == 0 {
		return raw, nil
	}
	c0, _ := choices[0].(map[string]any)
	if c0 == nil {
		return raw, nil
	}
	msg, _ := c0["message"].(map[string]any)
	if msg == nil {
		return raw, nil
	}
	calls, _ := msg["tool_calls"].([]any)
	if len(calls) == 0 {
		return raw, nil
	}
	type keptCall struct {
		index int
		id    string
		name  string
		args  string
	}
	var kept []keptCall
	var fixes []string
	sawSubagent := false
	for i, t := range calls {
		tc, _ := t.(map[string]any)
		if tc == nil {
			continue
		}
		fn, _ := tc["function"].(map[string]any)
		name, _ := fn["name"].(string)
		args, _ := fn["arguments"].(string)
		id, _ := tc["id"].(string)
		if name != "subagent" {
			kept = append(kept, keptCall{i, id, name, args})
			continue
		}
		sawSubagent = true
		d := apply(ToolCallInfo{Index: i, ID: id, Name: name, Arguments: args})
		if d.Keep {
			kept = append(kept, keptCall{i, id, name, d.Arguments})
		} else if d.Fix != "" {
			fixes = append(fixes, d.Fix)
		}
	}
	if !sawSubagent {
		return raw, nil
	}
	if len(kept) == 0 {
		delete(msg, "tool_calls")
		c0["finish_reason"] = "stop"
	} else {
		out := make([]any, 0, len(kept))
		for _, k := range kept {
			out = append(out, map[string]any{
				"index":    k.index,
				"id":       k.id,
				"type":     "function",
				"function": map[string]any{"name": k.name, "arguments": k.args},
			})
		}
		msg["tool_calls"] = out
	}
	if len(fixes) > 0 {
		if s, ok := msg["content"].(string); ok && s != "" {
			msg["content"] = s + "\n\n" + joinFixes(fixes)
		} else {
			msg["content"] = joinFixes(fixes)
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		return raw, fixes
	}
	return data, fixes
}

func joinFixes(fixes []string) string {
	out := ""
	for i, f := range fixes {
		if i > 0 {
			out += "\n\n"
		}
		out += f
	}
	return out
}
