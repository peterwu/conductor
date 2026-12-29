package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/peterwu/conductor/internal/config"
	"github.com/peterwu/conductor/internal/orchestrate"
	"github.com/peterwu/conductor/internal/state"
)

// newEnforceTestServer builds a server whose upstream answers with the
// given SSE frames.
func newEnforceTestServer(t *testing.T, sseBody string) *Server {
	t.Helper()
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	return srv
}

func subagentToolEntry(name string) map[string]any {
	return map[string]any{
		"type":     "function",
		"function": map[string]any{"name": name},
	}
}

// enforcePost posts a chat request carrying the subagent tool, with
// the given conversation, and returns the response recorder.
func enforcePost(t *testing.T, srv *Server, sessionID string,
	messages []any,
) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"model":    "local",
		"stream":   true,
		"messages": messages,
		"tools": []any{subagentToolEntry("read"),
			subagentToolEntry("subagent"), subagentToolEntry("write")},
	})
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(string(body)))
	if sessionID != "" {
		req.Header.Set("x-opencode-session-id", sessionID)
	}
	return do(t, srv.Handler(), req)
}

func assistantSubagentCall(id, args string) map[string]any {
	return map[string]any{
		"role":    "assistant",
		"content": "Dispatching.",
		"tool_calls": []any{map[string]any{
			"id": id, "type": "function",
			"function": map[string]any{"name": "subagent", "arguments": args},
		}},
	}
}

func bgToolResult(callID string) map[string]any {
	return map[string]any{
		"role":         "tool",
		"tool_call_id": callID,
		"content": "The subagent is working in the background " +
			"(sessionID: ses_run1). You will be notified.",
	}
}

func TestEnforceBlocksDuplicateDispatch(t *testing.T) {
	resp := []byte(sseContent("Dispatching.") +
		sseToolCall(0, "new1", "subagent",
			`{"agent":"worker","description":"fix",`+
				`"prompt":"fix parser bug"}`) +
		sseFinish("tool_calls") + "\n\n")
	srv := newEnforceTestServer(t, string(resp))
	messages := []any{
		map[string]any{"role": "user", "content": "go"},
		assistantSubagentCall("old1",
			`{"agent":"worker","description":"fix",`+
				`"prompt":"fix parser bug"}`),
		bgToolResult("old1"),
	}
	rec := enforcePost(t, srv, "", messages)
	content, calls, _ := collectStream(t, rec.Body.Bytes())
	if len(calls) != 0 {
		t.Errorf("duplicate call relayed: %v", calls)
	}
	if !strings.Contains(content, "already working on this exact task") {
		t.Errorf("no corrective message in content %q", content)
	}
}

func TestEnforceParallelWorkerLimit(t *testing.T) {
	srv := newEnforceTestServer(t, string(
		sseToolCall(0, "n1", "subagent",
			`{"agent":"worker","prompt":"fourth task"}`)+
			sseFinish("tool_calls")+"\n\n"))
	srv.cfg.Limits.ParallelWorkers = 2
	var messages []any
	messages = append(messages, map[string]any{"role": "user", "content": "go"})
	for i, task := range []string{"task one", "task two"} {
		id := string(rune('a'+i)) + "1"
		messages = append(messages,
			assistantSubagentCall(id,
				`{"agent":"worker","prompt":"`+task+`"}`))
		messages = append(messages, map[string]any{
			"role": "tool", "tool_call_id": id,
			"content": "The subagent is working in the background " +
				"(sessionID: ses_run" + id + "). You will be notified.",
		})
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

func TestEnforceParallelWorkerLimitBatchedCalls(t *testing.T) {
	srv := newEnforceTestServer(t, string(
		sseToolCall(0, "n1", "subagent",
			`{"agent":"worker","prompt":"fourth task"}`)+
			sseFinish("tool_calls")+"\n\n"))
	srv.cfg.Limits.ParallelWorkers = 3
	// Three worker calls batched in one assistant message, with
	// their dispatch results and no background-result yet: this
	// exercises ScanCalls parsing calls from a single message.
	batched := assistantSubagentCall("w1",
		`{"agent":"worker","prompt":"task one"}`)
	tcs, _ := batched["tool_calls"].([]any)
	for i, task := range []string{"task two", "task three"} {
		tcs = append(tcs, map[string]any{
			"id": "w" + string(rune('2'+i)), "type": "function",
			"function": map[string]any{"name": "subagent",
				"arguments": `{"agent":"worker","prompt":"` +
					task + `}"}`},
		})
	}
	batched["tool_calls"] = tcs
	msgs := []any{map[string]any{"role": "user", "content": "go"},
		batched}
	for _, id := range []string{"w1", "w2", "w3"} {
		msgs = append(msgs, map[string]any{
			"role": "tool", "tool_call_id": id,
			"content": "The subagent is working in the background " +
				"(sessionID: ses_" + id + "). You will be notified.",
		})
	}
	rec := enforcePost(t, srv, "", msgs)
	_, calls, _ := collectStream(t, rec.Body.Bytes())
	if len(calls) != 0 {
		t.Errorf("worker dispatched over the limit: %v", calls)
	}
	if !strings.Contains(rec.Body.String(), "parallel-worker limit") {
		t.Errorf("no corrective message: %s", rec.Body)
	}
}

func TestEnforceMalformedCorrectedOnce(t *testing.T) {
	dir := t.TempDir()
	store, err := state.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	bad := `{"agent":"planner","prompt":"x"}`
	srv := newEnforceTestServer(t, string(
		sseToolCall(0, "c1", "subagent", bad)+
			sseFinish("tool_calls")+"\n\n"))
	srv.SetStateStore(store)
	messages := []any{map[string]any{"role": "user", "content": "go"}}

	rec := enforcePost(t, srv, "ses_fix1", messages)
	if !strings.Contains(rec.Body.String(), "unknown agent") {
		t.Errorf("first response lacks the correction: %s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "already corrected once") {
		t.Error("first response should allow the correction")
	}
	sess, err := store.Load("ses_fix1")
	if err != nil {
		t.Fatal(err)
	}
	if len(sess.Corrections) != 1 {
		t.Fatalf("corrections = %v, want one call site", sess.Corrections)
	}

	// Same bad call again: the correction budget is spent.
	rec = enforcePost(t, srv, "ses_fix1", messages)
	if !strings.Contains(rec.Body.String(), "already corrected once") {
		t.Errorf("repeat not blocked: %s", rec.Body)
	}
}

func TestEnforceKeepsCleanCallAndRecordsTask(t *testing.T) {
	dir := t.TempDir()
	store, err := state.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	args := `{"agent":"worker","description":"fix",` +
		`"prompt":"add doc comments\nsecond line","model":"deepseek/coder"}`
	srv := newEnforceTestServer(t, string(
		sseContent("Dispatching.")+sseToolCall(0, "c1", "subagent", args)+
			sseFinish("tool_calls")+"\n\n"))
	srv.SetStateStore(store)
	rec := enforcePost(t, srv, "ses_keep1",
		[]any{map[string]any{"role": "user", "content": "go"}})
	_, calls, _ := collectStream(t, rec.Body.Bytes())
	if len(calls) != 1 {
		t.Fatalf("calls = %v, want the worker call kept", calls)
	}
	var gotArgs map[string]any
	fn, _ := calls[0]["function"].(map[string]any)
	if err := json.Unmarshal([]byte(fn["arguments"].(string)),
		&gotArgs); err != nil {
		t.Fatal(err)
	}
	if _, has := gotArgs["model"]; has {
		t.Errorf("model override survived: %v", gotArgs)
	}
	if gotArgs["agent"] != "worker" {
		t.Errorf("args = %v", gotArgs)
	}
	sess, err := store.Load("ses_keep1")
	if err != nil {
		t.Fatal(err)
	}
	if len(sess.Tasks) != 1 || sess.Tasks[0].Title != "add doc comments" ||
		sess.Tasks[0].Agent != "worker" {
		t.Errorf("tasks = %+v, want one titled worker task", sess.Tasks)
	}
}

func TestEnforceReviewRoundLimit(t *testing.T) {
	srv := newEnforceTestServer(t, string(
		sseToolCall(0, "c1", "subagent",
			`{"agent":"worker","prompt":"apply the fix"}`)+
			sseFinish("tool_calls")+"\n\n"))
	srv.cfg.Limits.ReviewRounds = 1
	// One completed checker report has already arrived.
	messages := []any{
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
	rec := enforcePost(t, srv, "", messages)
	_, calls, _ := collectStream(t, rec.Body.Bytes())
	if len(calls) != 0 {
		t.Errorf("fix dispatched over the review limit: %v", calls)
	}
	if !strings.Contains(rec.Body.String(), "review limit") {
		t.Errorf("no corrective message: %s", rec.Body)
	}
}

func TestEnforceNonSubagentRequestsUnchanged(t *testing.T) {
	raw := sseContent("Title text.") + sseFinish("stop") + "\n\n"
	srv := newEnforceTestServer(t, string(raw))
	body := `{"model":"local","stream":true,` +
		`"messages":[{"role":"user","content":"hi"}],"tools":[]}`
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(body))
	rec := do(t, srv.Handler(), req)
	if rec.Body.String() != raw {
		t.Errorf("pass-through response changed:\n%s\nwant\n%s", rec.Body, raw)
	}
}

func TestEnforceFallbackModelAllowed(t *testing.T) {
	srv := newEnforceTestServer(t, string(
		sseContent("Dispatching.")+sseToolCall(0, "c1", "subagent",
			`{"agent":"worker","prompt":"fix the parser",`+
				`"model":"local/qwen4-35b-a3b"}`)+
			sseFinish("tool_calls")+"\n\n"))
	srv.cfg.FallbackModels = []string{"local/qwen4-35b-a3b"}
	rec := enforcePost(t, srv, "ses_fb1",
		[]any{map[string]any{"role": "user", "content": "go"}})
	_, calls, _ := collectStream(t, rec.Body.Bytes())
	if len(calls) != 1 {
		t.Fatalf("calls = %v, want one kept call", calls)
	}
	var gotArgs map[string]any
	fn, _ := calls[0]["function"].(map[string]any)
	if err := json.Unmarshal([]byte(fn["arguments"].(string)),
		&gotArgs); err != nil {
		t.Fatal(err)
	}
	if gotArgs["model"] != "local/qwen4-35b-a3b" {
		t.Errorf("model = %v, want the fallback override kept",
			gotArgs["model"])
	}
}

func TestEnforceFallbackModelRejected(t *testing.T) {
	srv := newEnforceTestServer(t, string(
		sseToolCall(0, "c1", "subagent",
			`{"agent":"worker","prompt":"fix the parser",`+
				`"model":"deepseek/coder"}`)+
			sseFinish("tool_calls")+"\n\n"))
	srv.cfg.FallbackModels = []string{"local/qwen4-35b-a3b"}
	rec := enforcePost(t, srv, "ses_fb2",
		[]any{map[string]any{"role": "user", "content": "go"}})
	if !strings.Contains(rec.Body.String(),
		"not an allowed fallback model") {
		t.Errorf("no corrective message: %s", rec.Body)
	}
	_, calls, _ := collectStream(t, rec.Body.Bytes())
	if len(calls) != 0 {
		t.Errorf("disallowed call dispatched: %v", calls)
	}
}

func TestEnforceForcedFallback(t *testing.T) {
	srv := newEnforceTestServer(t, "")
	srv.cfg.FallbackModels = []string{"local/a"}
	sess := &state.Session{}
	msgs := []orchestrate.Message{{Role: "user", Content: "#fallback"}}
	for i, m := range [][]orchestrate.Message{msgs, nil} {
		d := srv.enforce(sess, m)(ToolCallInfo{Arguments: fmt.Sprintf(
			`{"agent":"worker","prompt":"task %d"}`, i)})
		if !strings.Contains(d.Arguments, `"model":"local/a"`) {
			t.Errorf("request %d: arguments = %s", i, d.Arguments)
		}
	}
}
