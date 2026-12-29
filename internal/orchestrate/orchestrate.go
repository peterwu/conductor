// Package orchestrate applies the rules from section 4 of the design:
// the tool allowlist (read, glob, grep, subagent), subagent call
// checking and retry, task format validation, parallel worker limits,
// outstanding-report waiting, the review round limit, and pass-through
// for requests without tools.
//
// Everything here is a pure function over decoded JSON so the rules can
// be tested without a server. Wire-format assumptions follow the
// OpenAI chat-completions shape; recorded opencode traffic in
// testdata/ is the source of truth if opencode differs.
package orchestrate

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// AllowedTools is the tool allowlist: only these reach the model.
var AllowedTools = []string{"read", "glob", "grep", "subagent"}

// SubagentTool is the name opencode gives its subagent tool.
const SubagentTool = "subagent"

// AllowedAgents lists the subagent targets conductor permits.
var AllowedAgents = []string{"worker", "checker"}

// Tool is one entry of the request's tools array (OpenAI shape).
type Tool struct {
	Type     string         `json:"type"`
	Function ToolFunction   `json:"function"`
	Extra    map[string]any `json:"-"`
}

// ToolFunction names a tool.
type ToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// HasSubagent reports whether the tool list includes the subagent
// tool. Requests without it (titles, compaction) pass through
// untouched.
func HasSubagent(tools []Tool) bool {
	for _, t := range tools {
		if t.Function.Name == SubagentTool {
			return true
		}
	}
	return false
}

// FilterTools returns tools limited to the allowlist, preserving
// order. It reports whether anything was removed.
func FilterTools(tools []Tool) ([]Tool, bool) {
	kept := make([]Tool, 0, len(tools))
	removed := false
	for _, t := range tools {
		if slices.Contains(AllowedTools, t.Function.Name) {
			kept = append(kept, t)
		} else {
			removed = true
		}
	}
	return kept, removed
}

// ToolCall is one tool call in an assistant message (OpenAI shape).
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function CallFunction `json:"function"`
}

// CallFunction carries a call's name and JSON-encoded arguments.
type CallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// SubagentArgs is conductor's view of a subagent call's arguments.
// Field names are a best guess until recorded traffic confirms them;
// the fallbacks below accept the common alternatives.
type SubagentArgs struct {
	Agent  string
	Prompt string
	// Model is kept only when it is in the configured fallback
	// allowlist; otherwise it is stripped before forwarding.
	Model string
}

// CheckSubagentArgs validates one subagent tool call and normalises
// its arguments: the agent key is canonicalised, model overrides are
// kept only when listed in the fallback allowlist, and every other
// key is preserved as-is. It returns the cleaned arguments and, on
// failure, a corrective message for the model. The message never
// quotes the model's full arguments, only the problem.
func CheckSubagentArgs(raw string, fallback []string) (
	clean map[string]any, fix string) {
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, "subagent arguments are not valid JSON; " +
			"resend the call with a JSON object"
	}
	sa := SubagentArgs{}
	sa.Agent = firstString(args, "agent", "agentType", "subagent")
	sa.Prompt = firstString(args, "prompt", "description", "task", "message")
	sa.Model, _ = args["model"].(string)

	if sa.Agent == "" {
		return nil, "subagent call is missing the agent; " +
			"set it to \"worker\" or \"checker\""
	}
	if !slices.Contains(AllowedAgents, sa.Agent) {
		return nil, fmt.Sprintf("unknown agent %q; only %s are allowed",
			sa.Agent, strings.Join(AllowedAgents, " and "))
	}
	if strings.TrimSpace(sa.Prompt) == "" {
		return nil, "subagent call is missing the task description; " +
			"state the goal, files, constraints and how to verify the result"
	}
	// Model overrides: agents pin their own models, but the
	// orchestrator may assign a configured fallback model. With
	// no fallback configured, overrides are stripped as before.
	// "fallback" (or "<anything>/fallback") is an alias for the
	// first configured model, so nobody has to know its ID.
	if len(fallback) > 0 && isFallbackAlias(sa.Model) {
		sa.Model = fallback[0]
		args["model"] = sa.Model
	}
	allowedModel := sa.Model != "" && slices.Contains(fallback, sa.Model)
	if sa.Model != "" && !allowedModel && len(fallback) > 0 {
		return nil, fmt.Sprintf("model %q is not an allowed "+
			"fallback model; allowed: %s; resend the call "+
			"without the model field", sa.Model,
			strings.Join(fallback, ", "))
	}
	if !allowedModel {
		delete(args, "model")
	}
	for _, k := range []string{"modelID", "provider"} {
		delete(args, k)
	}
	args["agent"] = sa.Agent
	data, err := json.Marshal(args)
	if err != nil {
		return nil, "subagent arguments could not be re-encoded"
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, "subagent arguments could not be re-encoded"
	}
	return out, ""
}

func isFallbackAlias(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	return m == "fallback" || strings.HasSuffix(m, "/fallback")
}

// CanStartWorker applies the parallel-worker limit.
func CanStartWorker(outstanding, limit int) bool {
	return limit <= 0 || outstanding < limit
}

// CanFixRound applies the review-round limit.
func CanFixRound(rounds, limit int) bool {
	return limit <= 0 || rounds < limit
}

// CorrectionAllowed reports whether a malformed call at this call site
// may be corrected once more.
func CorrectionAllowed(count int) bool {
	return count < 1
}

func firstString(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := args[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
