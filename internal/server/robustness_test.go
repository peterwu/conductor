// Robustness tests (Phase 3): behaviour under failed workers,
// conductor restarts, context compaction, and a loading upstream.
// These drive the full server the way opencode does.
package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/peterwu/conductor/internal/config"
	"github.com/peterwu/conductor/internal/state"
)

// newRobustServer builds a server for the given SSE body with a state
// store rooted at stateDir ("" disables state).
func newRobustServer(t *testing.T, sseBody, stateDir string) *Server {
	t.Helper()
	upstream := http.HandlerFunc(func(w http.ResponseWriter,
		r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, sseBody)
	})
	fake := httptest.NewServer(upstream)
	t.Cleanup(fake.Close)
	cfg := &config.Config{
		Listen: "127.0.0.1:18686",
		Profiles: map[string]config.Profile{
			"local": {BaseURL: fake.URL + "/v1", Model: "real-model"},
		},
	}
	srv, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if stateDir != "" {
		store, err := state.New(stateDir)
		if err != nil {
			t.Fatal(err)
		}
		srv.SetStateStore(store)
	}
	return srv
}

// failedWorkerResult is the tool result opencode returns when a
// subagent dispatch fails (here: a permission rejection). It carries
// no background sessionID, so the call is not outstanding.
func failedWorkerResult(callID string) map[string]any {
	return map[string]any{
		"role":         "tool",
		"tool_call_id": callID,
		"content": `{"error":{"type":"permission.rejected",` +
			`"message":"Permission denied: external_directory"}}`,
	}
}

// TestEnforceFailedWorkerAllowsRedispatch checks that a subagent
// dispatch which failed (error tool result, no session) does not
// count as outstanding: the same task may be dispatched again, and
// the retry is relayed with a cleaned-up argument set.
func TestEnforceFailedWorkerAllowsRedispatch(t *testing.T) {
	args := `{"agent":"worker","description":"fix",` +
		`"prompt":"fix parser bug","model":"deepseek/coder"}`
	srv := newRobustServer(t, string(
		sseContent("Retrying.")+sseToolCall(0, "r1", "subagent", args)+
			sseFinish("tool_calls")+"\n\n"), "")
	messages := []any{
		map[string]any{"role": "user", "content": "go"},
		assistantSubagentCall("f1",
			`{"agent":"worker","description":"fix",`+
				`"prompt":"fix parser bug"}`),
		failedWorkerResult("f1"),
	}
	rec := enforcePost(t, srv, "", messages)
	_, calls, _ := collectStream(t, rec.Body.Bytes())
	if len(calls) != 1 {
		t.Fatalf("calls = %v, want the retry relayed", calls)
	}
	var gotArgs map[string]any
	fn, _ := calls[0]["function"].(map[string]any)
	if err := json.Unmarshal([]byte(fn["arguments"].(string)),
		&gotArgs); err != nil {
		t.Fatal(err)
	}
	if gotArgs["prompt"] != "fix parser bug" {
		t.Errorf("args = %v", gotArgs)
	}
	if _, has := gotArgs["model"]; has {
		t.Errorf("model override survived: %v", gotArgs)
	}
}

// TestEnforceRestartKeepsCorrections checks that the retry-once
// correction budget survives a conductor restart: a second server
// generation sharing the state directory still blocks a malformed
// call that was already corrected once.
func TestEnforceRestartKeepsCorrections(t *testing.T) {
	dir := t.TempDir()
	bad := `{"agent":"planner","prompt":"x"}`
	body := string(sseToolCall(0, "c1", "subagent", bad) +
		sseFinish("tool_calls") + "\n\n")
	messages := []any{map[string]any{"role": "user", "content": "go"}}

	// First generation: the bad call is corrected and the correction
	// is recorded in the session state.
	srv1 := newRobustServer(t, body, dir)
	rec := enforcePost(t, srv1, "ses_restart", messages)
	if !strings.Contains(rec.Body.String(), "unknown agent") {
		t.Fatalf("first response lacks the correction: %s", rec.Body)
	}

	// Second generation (a restart): same state dir, fresh server.
	srv2 := newRobustServer(t, body, dir)
	rec = enforcePost(t, srv2, "ses_restart", messages)
	if !strings.Contains(rec.Body.String(), "already corrected once") {
		t.Errorf("restart lost the correction budget: %s", rec.Body)
	}
}

// checkerReportMessages builds a conversation in which one checker
// dispatch has completed: its report opens one fix round.
func checkerReportMessages() []any {
	return []any{
		map[string]any{"role": "user", "content": "go"},
		assistantSubagentCall("ck1", `{"agent":"checker","prompt":"verify"}`),
		map[string]any{
			"role": "tool", "tool_call_id": "ck1",
			"content": "The subagent is working in the background " +
				"(sessionID: ses_ck1). You will be notified.",
		},
		map[string]any{
			"role": "user",
			"content": `<background-result kind="subagent" ` +
				`sessionID="ses_ck1" state="completed">` +
				`fails</background-result>`,
		},
	}
}

// TestEnforceCompactionKeepsRoundLimit checks that the review-round
// limit survives context compaction: the round count is a high-water
// mark in the session state, so a compacted conversation that no
// longer contains the checker report cannot reset it.
//
// Since OpenCode v2.7.0 compaction also injects a checkpoint into a
// user message listing this session's direct subagent sessions, and
// ScanOutstanding merges the running entries back in, so
// running-session tracking (the parallel-worker limit) survives
// compaction too. Checkpoint entries carry no prompt, so the
// prompt-based duplicate-dispatch rule still cannot match them.
func TestEnforceCompactionKeepsRoundLimit(t *testing.T) {
	dir := t.TempDir()
	worker := sseToolCall(0, "w1", "subagent",
		`{"agent":"worker","prompt":"apply the fix"}`) +
		sseFinish("tool_calls") + "\n\n"
	srv := newRobustServer(t, string(worker), dir)
	srv.cfg.Limits.ReviewRounds = 1
	sessID := "ses_compact"

	// One checker report has arrived: the fix dispatch is blocked and
	// the round count is stored as a high-water mark.
	rec := enforcePost(t, srv, sessID, checkerReportMessages())
	if !strings.Contains(rec.Body.String(), "review limit") {
		t.Fatalf("first response lacks the limit: %s", rec.Body)
	}

	// Compaction strips the checker report from the conversation.
	compacted := []any{map[string]any{"role": "user", "content": "go"}}
	rec = enforcePost(t, srv, sessID, compacted)
	if !strings.Contains(rec.Body.String(), "review limit") {
		t.Errorf("compaction reset the round limit: %s", rec.Body)
	}
}

// checkpointMsg builds the user message opencode v2.7.0 injects at
// compaction time: a note line followed by checkpoint entries.
func checkpointMsg(entries ...string) map[string]any {
	lines := append([]string{
		"<subagents> lists this session's direct subagent sessions"},
		entries...)
	return map[string]any{"role": "user",
		"content": strings.Join(lines, "\n")}
}

// TestEnforceCheckpointRestoresWorkerLimit checks that a compaction
// checkpoint listing running workers still counts toward the
// parallel-worker limit after the original dispatch messages were
// compacted away: a fourth worker dispatch is blocked.
func TestEnforceCheckpointRestoresWorkerLimit(t *testing.T) {
	srv := newEnforceTestServer(t, string(
		sseToolCall(0, "n1", "subagent",
			`{"agent":"worker","prompt":"fourth task"}`)+
			sseFinish("tool_calls")+"\n\n"))
	srv.cfg.Limits.ParallelWorkers = 3
	messages := []any{
		map[string]any{"role": "user", "content": "go"},
		checkpointMsg(
			"- ses_a1 (worker, running): task one",
			"- ses_a2 (worker, running): task two",
			"- ses_a3 (worker, running): task three"),
	}
	rec := enforcePost(t, srv, "", messages)
	_, calls, _ := collectStream(t, rec.Body.Bytes())
	if len(calls) != 0 {
		t.Errorf("worker dispatched over the limit: %v", calls)
	}
	if !strings.Contains(rec.Body.String(), "parallel-worker limit") {
		t.Errorf("no corrective message: %s", rec.Body)
	}
}

// TestEnforceCheckpointCompletedSessionIgnored checks that a
// checkpoint entry whose session has since reported via
// <background-result> does not count as outstanding: with the limit
// at one, the new worker dispatch is allowed.
func TestEnforceCheckpointCompletedSessionIgnored(t *testing.T) {
	srv := newEnforceTestServer(t, string(
		sseToolCall(0, "n1", "subagent",
			`{"agent":"worker","prompt":"next task"}`)+
			sseFinish("tool_calls")+"\n\n"))
	srv.cfg.Limits.ParallelWorkers = 1
	messages := []any{
		map[string]any{"role": "user", "content": "go"},
		checkpointMsg("- ses_x (worker, running): old task"),
		map[string]any{
			"role": "user",
			"content": `<background-result kind="subagent" ` +
				`sessionID="ses_x" state="completed">` +
				`done</background-result>`,
		},
	}
	rec := enforcePost(t, srv, "", messages)
	_, calls, _ := collectStream(t, rec.Body.Bytes())
	if len(calls) != 1 {
		t.Errorf("calls = %v, want the worker dispatched", calls)
	}
}

// TestEnforceCheckpointIdleIgnored checks that a checkpoint entry
// with idle status does not count as outstanding, so the new worker
// dispatch is allowed even at the limit.
func TestEnforceCheckpointIdleIgnored(t *testing.T) {
	srv := newEnforceTestServer(t, string(
		sseToolCall(0, "n1", "subagent",
			`{"agent":"worker","prompt":"next task"}`)+
			sseFinish("tool_calls")+"\n\n"))
	srv.cfg.Limits.ParallelWorkers = 1
	messages := []any{
		map[string]any{"role": "user", "content": "go"},
		checkpointMsg("- ses_y (worker, idle): old task"),
	}
	rec := enforcePost(t, srv, "", messages)
	_, calls, _ := collectStream(t, rec.Body.Bytes())
	if len(calls) != 1 {
		t.Errorf("calls = %v, want the worker dispatched", calls)
	}
}

// TestEnforceCheckpointMalformedTolerated checks that a checkpoint
// mixing valid entries with malformed lines and more than 20 entries
// is tolerated without error or panic: the valid running workers
// still count toward the limit and the request is served normally.
func TestEnforceCheckpointMalformedTolerated(t *testing.T) {
	srv := newEnforceTestServer(t, string(
		sseToolCall(0, "n1", "subagent",
			`{"agent":"worker","prompt":"fourth task"}`)+
			sseFinish("tool_calls")+"\n\n"))
	srv.cfg.Limits.ParallelWorkers = 2
	lines := []string{
		"- ses_a1 (worker, running): task one",
		"garbage line without a dash",
		"- ses-! (worker, running): bad id",
		"",
		"- ses_a2 (worker, running): task two",
	}
	// Well over the 20-entry cap, mostly idle fillers.
	for i := range 25 {
		lines = append(lines,
			fmt.Sprintf("- ses_f%02d (worker, idle): filler", i))
	}
	messages := []any{
		map[string]any{"role": "user", "content": "go"},
		checkpointMsg(lines...),
	}
	rec := enforcePost(t, srv, "", messages)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body)
	}
	_, calls, _ := collectStream(t, rec.Body.Bytes())
	if len(calls) != 0 {
		t.Errorf("worker dispatched over the limit: %v", calls)
	}
	if !strings.Contains(rec.Body.String(), "parallel-worker limit") {
		t.Errorf("no corrective message: %s", rec.Body)
	}
}

// TestEnforceCheckpointNoChangeWithoutCheckpoint checks that the
// same conversation shape without any checkpoint message behaves
// exactly as before: with one conversation-derived outstanding
// worker and the limit at two, a new dispatch is below the limit
// and is relayed.
func TestEnforceCheckpointNoChangeWithoutCheckpoint(t *testing.T) {
	srv := newEnforceTestServer(t, string(
		sseToolCall(0, "n1", "subagent",
			`{"agent":"worker","prompt":"fresh task"}`)+
			sseFinish("tool_calls")+"\n\n"))
	srv.cfg.Limits.ParallelWorkers = 2
	messages := []any{
		map[string]any{"role": "user", "content": "go"},
		assistantSubagentCall("old1",
			`{"agent":"worker","prompt":"task one"}`),
		map[string]any{
			"role": "tool", "tool_call_id": "old1",
			"content": "The subagent is working in the background " +
				"(sessionID: ses_a1). You will be notified.",
		},
	}
	rec := enforcePost(t, srv, "", messages)
	_, calls, _ := collectStream(t, rec.Body.Bytes())
	if len(calls) != 1 {
		t.Errorf("calls = %v, want the worker relayed", calls)
	}
}

// TestCheckpointPassThroughUntouched checks that a request without
// the subagent tool is never enforced: a checkpoint message in the
// conversation passes through to the unchanged upstream response.
func TestCheckpointPassThroughUntouched(t *testing.T) {
	raw := sseContent("Title text.") + sseFinish("stop") + "\n\n"
	srv := newEnforceTestServer(t, string(raw))
	body, _ := json.Marshal(map[string]any{
		"model":  "local",
		"stream": true,
		"messages": []any{
			map[string]any{"role": "user", "content": "hi"},
			checkpointMsg("- ses_a1 (worker, running): task one"),
		},
		"tools": []any{},
	})
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(string(body)))
	rec := do(t, srv.Handler(), req)
	if rec.Body.String() != string(raw) {
		t.Errorf("pass-through response changed:\n%s\nwant\n%s",
			rec.Body, raw)
	}
}

// TestServerLoadingThenSuccess checks the full server path when the
// upstream reports the model is still loading: the request waits for
// one retry interval and is then served normally, enforcement
// included. The retry interval is the production one (5s), so this
// test takes about that long.
func TestServerLoadingThenSuccess(t *testing.T) {
	var calls atomic.Int64
	args := `{"agent":"worker","prompt":"after loading"}`
	sseBody := sseContent("Ready.") +
		sseToolCall(0, "L1", "subagent", args) +
		sseFinish("tool_calls") + "\n\n"
	upstream := http.HandlerFunc(func(w http.ResponseWriter,
		r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error":"model is still loading"}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, sseBody)
	})
	fake := httptest.NewServer(upstream)
	t.Cleanup(fake.Close)
	cfg := &config.Config{
		Listen: "127.0.0.1:18686",
		Profiles: map[string]config.Profile{
			"local": {BaseURL: fake.URL + "/v1", Model: "real-model"},
		},
	}
	srv, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	rec := enforcePost(t, srv, "",
		[]any{map[string]any{"role": "user", "content": "go"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body)
	}
	_, outCalls, _ := collectStream(t, rec.Body.Bytes())
	if len(outCalls) != 1 {
		t.Errorf("calls = %v, want the worker call relayed", outCalls)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("upstream calls = %d, want 2 (one 503, one success)",
			got)
	}
}
