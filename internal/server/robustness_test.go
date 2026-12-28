// Robustness tests (Phase 3): behaviour under failed workers,
// conductor restarts, context compaction, and a loading upstream.
// These drive the full server the way opencode does.
package server

import (
	"encoding/json"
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
// Known gap (documented in docs/DESIGN.md): the duplicate-dispatch
// rule does NOT survive compaction. ScanOutstanding reads only the
// conversation, so after compaction strips the background tool
// results, a dispatch of an identical still-running task is allowed
// again. Only the round limit and the correction budget persist.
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