package orchestrate

// Compaction checkpoints: OpenCode v2.7.0 injects a checkpoint into
// a user message listing this session's direct subagent sessions,
// one line per session: "- <sessionID> (<agent>, <status>): <title>".
// Agent and title are optional; status is running or idle. The
// native form is preceded by a note line starting "<subagents>
// lists this session's direct subagent sessions"; the bare form
// without the note is also accepted.

import (
	"regexp"
	"strings"
)

// maxCheckpointEntries caps the entries taken from one checkpoint
// block; extras beyond the cap are ignored.
const maxCheckpointEntries = 20

// CheckpointEntry is one subagent session listed by a compaction
// checkpoint. Title is deliberately not stored (prompt privacy).
type CheckpointEntry struct {
	Session string
	Agent   string
	Status  string // "running" or "idle"
}

// checkpointLinePattern matches one checkpoint entry line: "- "
// prefix, ses_ ID, optional parenthetical, optional ": title". The
// title is not captured and may itself contain colons and parens.
var checkpointLinePattern = regexp.MustCompile(
	`^- (ses_[A-Za-z0-9]+)(?: \(([^)]*)\))?(?::.*)?$`)

// ParseCheckpoints returns the checkpoint entries found in messages.
// Only user-role messages are scanned and only the last message
// containing entries counts; malformed lines are ignored.
func ParseCheckpoints(messages []Message) []CheckpointEntry {
	var entries []CheckpointEntry
	for i := range messages {
		if messages[i].Role != "user" {
			continue
		}
		parsed := parseCheckpointBlock(messages[i].Text())
		if len(parsed) > 0 {
			entries = parsed
		}
	}
	return entries
}

// parseCheckpointBlock extracts entries from one message's text,
// stopping at the entry cap.
func parseCheckpointBlock(text string) []CheckpointEntry {
	var entries []CheckpointEntry
	for _, line := range strings.Split(text, "\n") {
		if len(entries) == maxCheckpointEntries {
			break
		}
		loc := checkpointLinePattern.FindStringSubmatch(line)
		if loc == nil {
			continue
		}
		e := CheckpointEntry{Session: loc[1], Status: "running"}
		if loc[2] != "" {
			e.Agent, e.Status = splitCheckpointMeta(loc[2])
		}
		entries = append(entries, e)
	}
	return entries
}

// splitCheckpointMeta splits the parenthetical "(agent, status)"
// into agent and status. Either part may be missing and they may
// appear in either order; a missing status means "running".
func splitCheckpointMeta(meta string) (agent, status string) {
	status = "running"
	for _, part := range strings.Split(meta, ",") {
		part = strings.ToLower(strings.TrimSpace(part))
		if part == "running" || part == "idle" {
			if part == "idle" && status == "running" {
				status = part
			}
			continue
		}
		if part != "" && agent == "" {
			agent = part
		}
	}
	return agent, status
}

// ReconcileOutstanding appends checkpoint entries still running to
// calls, deduping by session and skipping sessions already reported
// done. Checkpoint-only calls carry the entry's agent and no prompt.
func ReconcileOutstanding(calls []SubagentCall,
	entries []CheckpointEntry, done map[string]bool) []SubagentCall {
	seen := make(map[string]bool, len(calls))
	for _, c := range calls {
		if c.Session != "" {
			seen[c.Session] = true
		}
	}
	for _, e := range entries {
		if e.Status != "running" || done[e.Session] || seen[e.Session] {
			continue
		}
		seen[e.Session] = true
		calls = append(calls, SubagentCall{
			Session: e.Session, Agent: e.Agent})
	}
	return calls
}
