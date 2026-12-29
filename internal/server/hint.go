package server

import (
	"encoding/json"

	"github.com/peterwu/conductor/internal/orchestrate"
)

// addFallbackHint tells the orchestrator how to ask for the fallback
// model, by extending the subagent tool's description. Every other
// field is preserved; unexpected shapes pass through unchanged.
func addFallbackHint(body []byte, fallback []string) []byte {
	if len(fallback) == 0 {
		return body
	}
	var fields map[string]json.RawMessage
	var tools []map[string]any
	if json.Unmarshal(body, &fields) != nil ||
		json.Unmarshal(fields["tools"], &tools) != nil {
		return body
	}
	found := false
	for _, t := range tools {
		fn, _ := t["function"].(map[string]any)
		if fn == nil || fn["name"] != orchestrate.SubagentTool {
			continue
		}
		desc, _ := fn["description"].(string)
		fn["description"] = desc + "\n\nWhen the user asks for the " +
			"fallback model, or to switch model after a rate limit, " +
			"set model to \"" + fallback[0] + "\". Do not ask the " +
			"user for its name."
		found = true
	}
	if !found {
		return body
	}
	data, err := json.Marshal(tools)
	if err != nil {
		return body
	}
	fields["tools"] = data
	out, err := json.Marshal(fields)
	if err != nil {
		return body
	}
	return out
}
