// Enforcement: turn the conversation scan and the session state into
// the per-call decision applied while rewriting a response. The rules
// are section 4 of the design: malformed calls are corrected once, a
// duplicate dispatch is blocked while an identical task is
// outstanding, parallel workers are capped, and fix rounds are capped.
package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/peterwu/conductor/internal/orchestrate"
	"github.com/peterwu/conductor/internal/state"
)

// requestMessages decodes a chat request into the flags and messages
// orchestration needs. The bool reports whether the request carries
// the subagent tool; everything else about the body is irrelevant.
func requestMessages(body []byte) (messages []orchestrate.Message,
	orchestrated bool) {
	var fields struct {
		Tools    []orchestrate.Tool    `json:"tools"`
		Messages []orchestrate.Message `json:"messages"`
	}
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, false
	}
	return fields.Messages, orchestrate.HasSubagent(fields.Tools)
}

// enforce builds the decision function for one response. outstanding
// and fixRounds come from the conversation; sess (when set) carries
// the correction counters and records the tasks conductor lets
// through. The returned closure must be applied once per subagent
// call, in call order.
func (s *Server) enforce(sess *state.Session,
	messages []orchestrate.Message) func(ToolCallInfo) CallDecision {
	outstanding, _ := orchestrate.ScanOutstanding(messages)
	workerOutstanding := 0
	for _, c := range outstanding {
		if c.Agent == "worker" {
			workerOutstanding++
		}
	}
	// Fix rounds are counted from the conversation; the state store
	// keeps the high-water mark so compaction can't lower it.
	rounds := orchestrate.CountCheckerReports(messages)
	if sess != nil && sess.FixRounds > rounds {
		rounds = sess.FixRounds
	}
	corrections := map[string]int{}
	if sess != nil {
		if sess.Corrections == nil {
			sess.Corrections = map[string]int{}
		}
		corrections = sess.Corrections
	}
	workerLimit := s.cfg.Limits.ParallelWorkers
	roundLimit := s.cfg.Limits.ReviewRounds
	var kept []orchestrate.SubagentCall
	// The user's directive overrides whatever model the orchestrator
	// chose, or forgot to choose.
	forced := orchestrate.FallbackMode(messages,
		sess != nil && sess.Fallback)
	if sess != nil {
		sess.Fallback = forced
	}
	if forced && len(s.cfg.FallbackModels) == 0 {
		s.log.Warn("#fallback ignored: fallback_models is empty")
	}
	return func(info ToolCallInfo) CallDecision {
		clean, fix := orchestrate.CheckSubagentArgs(info.Arguments,
			s.cfg.FallbackModels)
		if fix != "" {
			// Malformed call: correct it once per call site. The call
			// ID changes on every retry, so sites are keyed by the
			// arguments themselves: an identical bad call repeated is
			// the same site, a different one gets its own correction.
			key := correctionKey(info.Arguments)
			if orchestrate.CorrectionAllowed(corrections[key]) {
				corrections[key]++
				return CallDecision{Fix: fix}
			}
			return CallDecision{Fix: fix +
				" (this call was already corrected once;" +
				" proceed without the subagent)"}
		}
		agent, _ := clean["agent"].(string)
		prompt, _ := clean["prompt"].(string)
		call := orchestrate.SubagentCall{Agent: agent, Prompt: prompt}
		// Block a duplicate dispatch while an identical task runs or
		// was already dispatched in this same response.
		for _, o := range outstanding {
			if orchestrate.SameTask(o, call) {
				return CallDecision{Fix: fmt.Sprintf(
					"a %s is already working on this exact task; "+
						"wait for its report instead of dispatching it again",
					agent)}
			}
		}
		for _, k := range kept {
			if orchestrate.SameTask(k, call) {
				return CallDecision{Fix: fmt.Sprintf(
					"this exact %s task was already dispatched "+
						"in this turn; wait for its report",
					agent)}
			}
		}
		if agent == "worker" {
			if !orchestrate.CanStartWorker(workerOutstanding+len(kept),
				workerLimit) {
				return CallDecision{Fix: fmt.Sprintf(
					"the parallel-worker limit (%d) is reached; "+
						"wait for the running workers to report "+
						"before dispatching more",
					workerLimit)}
			}
			if !orchestrate.CanFixRound(rounds, roundLimit) {
				return CallDecision{Fix: fmt.Sprintf(
					"the review limit (%d fix rounds) is reached; "+
						"report what is unresolved instead of "+
						"dispatching another fix",
					roundLimit)}
			}
			kept = append(kept, call)
		}
		if sess != nil {
			sess.Tasks = append(sess.Tasks, state.Task{
				ID:    info.ID,
				Title: firstLine(prompt),
				Agent: agent,
			})
		}
		if forced && len(s.cfg.FallbackModels) > 0 {
			clean["model"] = s.cfg.FallbackModels[0]
		}
		args, err := json.Marshal(clean)
		if err != nil {
			return CallDecision{
				Fix: "subagent arguments could not be " +
					"re-encoded; resend the call",
			}
		}
		return CallDecision{Keep: true, Arguments: string(args)}
	}
}

// correctionKey hashes a call's raw arguments so the retry-once rule
// survives request boundaries, where call IDs are regenerated.
func correctionKey(args string) string {
	sum := sha256.Sum256([]byte(args))
	return hex.EncodeToString(sum[:8])
}

// firstLine returns the first non-empty line of s, for task titles.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			if len(t) > 100 {
				return t[:100]
			}
			return t
		}
	}
	return ""
}
