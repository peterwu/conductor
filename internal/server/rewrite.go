// Response rewriting for orchestration: subagent requests buffer the
// whole upstream response (streamed or not), conductor's rules decide
// which tool calls survive, and the result is re-encoded. Content,
// reasoning, role and finish_reason events are preserved.
package server

import (
	"encoding/json"
	"strings"
)

// ToolCallInfo is one tool call finalised from a response's deltas.
type ToolCallInfo struct {
	Index     int
	ID        string
	Name      string
	Arguments string
}

// CallDecision is what conductor does with one finalised subagent
// call: keep it (optionally with cleaned arguments) or drop it and
// give the model a corrective message instead.
type CallDecision struct {
	Keep      bool
	Arguments string
	Fix       string
}

// callAcc accumulates one tool call across SSE delta chunks.
type callAcc struct {
	index int
	id    string
	name  string
	args  strings.Builder
}

// rewriteStream rewrites a text/event-stream chat-completion body.
// apply is consulted for every subagent call; other tools are kept
// untouched. Returns the relayed body and the corrective messages for
// dropped calls, in call order.
func rewriteStream(raw []byte, apply func(ToolCallInfo) CallDecision) ([]byte,
	[]string) {
	frames := splitFrames(raw)
	calls := collectCalls(frames)
	decisions := map[int]CallDecision{}
	for i, c := range calls {
		if c.name == "subagent" {
			decisions[i] = apply(ToolCallInfo{
				Index:     c.index,
				ID:        c.id,
				Name:      c.name,
				Arguments: c.args.String(),
			})
		}
	}
	meta := firstMeta(frames)
	kept, fixes := 0, []string{}
	for i := range calls {
		d, isSub := decisions[i]
		if !isSub || d.Keep {
			kept++
		} else if d.Fix != "" {
			fixes = append(fixes, d.Fix)
		}
	}
	var out strings.Builder
	finishIdx := findFinish(frames)
	for i, f := range frames {
		if i == finishIdx {
			break
		}
		writeFrameNoToolCalls(&out, f)
	}
	for i, c := range calls {
		d, isSub := decisions[i]
		if isSub && !d.Keep {
			if d.Fix != "" {
				out.Write(contentFrame(meta, d.Fix))
			}
			continue
		}
		args := c.args.String()
		if isSub {
			args = d.Arguments
		}
		out.Write(toolFrame(meta, c, args))
	}
	for i := finishIdx; i < len(frames); i++ {
		f := frames[i]
		if i == finishIdx && kept == 0 {
			f = forceStop(f)
		}
		out.Write(f)
	}
	return []byte(out.String()), fixes
}

// splitFrames splits an SSE body on blank lines, keeping every frame
// with its terminator.
func splitFrames(raw []byte) [][]byte {
	text := string(raw)
	var frames [][]byte
	for _, part := range strings.Split(text, "\n\n") {
		if part == "" {
			continue
		}
		frames = append(frames, []byte(part+"\n\n"))
	}
	return frames
}

// payload returns the decoded data: payload of a frame, or nil.
func payload(f []byte) map[string]any {
	for _, line := range strings.Split(string(f), "\n") {
		line = strings.TrimPrefix(line, "data:")
		line = strings.TrimSpace(line)
		if line == "" || line == "[DONE]" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err == nil {
			return m
		}
	}
	return nil
}

// deltaToolCalls returns the delta.tool_calls of a payload's first
// choice, if any.
func deltaToolCalls(m map[string]any) []any {
	choices, _ := m["choices"].([]any)
	if len(choices) == 0 {
		return nil
	}
	c0, _ := choices[0].(map[string]any)
	if c0 == nil {
		return nil
	}
	delta, _ := c0["delta"].(map[string]any)
	if delta == nil {
		return nil
	}
	tcs, _ := delta["tool_calls"].([]any)
	return tcs
}

// collectCalls reassembles tool calls from the delta chunks.
func collectCalls(frames [][]byte) []*callAcc {
	var calls []*callAcc
	byIndex := map[int]*callAcc{}
	for _, f := range frames {
		m := payload(f)
		if m == nil {
			continue
		}
		for _, t := range deltaToolCalls(m) {
			tc, _ := t.(map[string]any)
			if tc == nil {
				continue
			}
			idx, _ := tc["index"].(float64)
			i := int(idx)
			c, ok := byIndex[i]
			if !ok {
				c = &callAcc{index: i}
				byIndex[i] = c
				calls = append(calls, c)
			}
			if id, _ := tc["id"].(string); id != "" {
				c.id = id
			}
			if fn, ok := tc["function"].(map[string]any); ok {
				if name, _ := fn["name"].(string); name != "" {
					c.name = name
				}
				if a, _ := fn["arguments"].(string); a != "" {
					c.args.WriteString(a)
				}
			}
		}
	}
	return calls
}

// writeFrameNoToolCalls emits a frame with delta.tool_calls removed.
// Frames whose delta becomes empty are skipped.
func writeFrameNoToolCalls(out *strings.Builder, f []byte) {
	m := payload(f)
	if m == nil {
		out.Write(f) // non-JSON or [DONE]: keep verbatim
		return
	}
	if deltaToolCalls(m) == nil {
		out.Write(f)
		return
	}
	choices, _ := m["choices"].([]any)
	c0, _ := choices[0].(map[string]any)
	delta, _ := c0["delta"].(map[string]any)
	delete(delta, "tool_calls")
	if len(delta) == 0 {
		return // nothing left to relay
	}
	data, err := json.Marshal(m)
	if err != nil {
		out.Write(f)
		return
	}
	out.WriteString("data: ")
	out.Write(data)
	out.WriteString("\n\n")
}

// findFinish returns the index of the first frame carrying a
// finish_reason, or len(frames).
func findFinish(frames [][]byte) int {
	for i, f := range frames {
		m := payload(f)
		if m == nil {
			continue
		}
		choices, _ := m["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		c0, _ := choices[0].(map[string]any)
		if c0 == nil {
			continue
		}
		if fr, ok := c0["finish_reason"].(string); ok && fr != "" {
			return i
		}
	}
	return len(frames)
}

// forceStop rewrites a finish_reason of "tool_calls" to "stop", for
// the case where every tool call was dropped.
func forceStop(f []byte) []byte {
	m := payload(f)
	if m == nil {
		return f
	}
	choices, _ := m["choices"].([]any)
	if len(choices) == 0 {
		return f
	}
	c0, _ := choices[0].(map[string]any)
	if c0 == nil {
		return f
	}
	if fr, _ := c0["finish_reason"].(string); fr != "tool_calls" {
		return f
	}
	c0["finish_reason"] = "stop"
	data, err := json.Marshal(m)
	if err != nil {
		return f
	}
	return []byte("data: " + string(data) + "\n\n")
}

// firstMeta copies the id/object/created/model fields from the first
// decodable frame, for synthesising new frames.
func firstMeta(frames [][]byte) map[string]any {
	meta := map[string]any{"object": "chat.completion.chunk"}
	for _, f := range frames {
		m := payload(f)
		if m == nil {
			continue
		}
		for _, k := range []string{"id", "model", "created"} {
			if v, ok := m[k]; ok {
				meta[k] = v
			}
		}
		break
	}
	return meta
}

func chunkEnvelope(meta map[string]any, delta map[string]any) []byte {
	m := map[string]any{
		"id":      meta["id"],
		"object":  "chat.completion.chunk",
		"model":   meta["model"],
		"created": meta["created"],
		"choices": []any{map[string]any{"index": 0, "delta": delta}},
	}
	data, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	return []byte("data: " + string(data) + "\n\n")
}

func contentFrame(meta map[string]any, text string) []byte {
	return chunkEnvelope(meta, map[string]any{"content": text})
}

func toolFrame(meta map[string]any, c *callAcc, args string) []byte {
	tc := map[string]any{
		"index":    c.index,
		"id":       c.id,
		"type":     "function",
		"function": map[string]any{"name": c.name, "arguments": args},
	}
	return chunkEnvelope(meta, map[string]any{"tool_calls": []any{tc}})
}
