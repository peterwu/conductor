// Replay tests: recorded opencode request bodies (testdata/recorded/,
// gitignored because they contain prompts) are POSTed through the
// full server against a fake upstream, to verify conductor handles
// real traffic shapes and never leaks prompts into its logs. The
// tests skip cleanly when the fixtures are absent.
package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/peterwu/conductor/internal/config"
	"github.com/peterwu/conductor/internal/orchestrate"
	"github.com/peterwu/conductor/internal/state"
)

// recordedDir locates the recorded fixtures, skipping the test when
// they are absent (they are gitignored and contain prompts).
func recordedDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "..", "testdata", "recorded")
	if _, err := os.Stat(dir); err != nil {
		t.Skip("no recorded fixtures in testdata/recorded " +
			"(run conductor -record to capture some)")
	}
	return dir
}

// loadFixtures reads every recorded request body, sorted by name.
func loadFixtures(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(recordedDir(t))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Skip("recorded fixture directory is empty")
	}
	var bodies []string
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(recordedDir(t), name))
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, string(data))
	}
	return bodies
}

// syncBuffer is a bytes.Buffer safe for the log handler.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// newReplayServer builds a server whose upstream answers every
// request with a clean worker subagent call unique to the fixture
// index, logging at debug level into buf.
func newReplayServer(t *testing.T, idx int, buf *syncBuffer) *Server {
	t.Helper()
	args := fmt.Sprintf(`{"agent":"worker","prompt":` +
		`"replay probe task %d"}`, idx)
	body := sseContent("Dispatching.") +
		sseToolCall(0, fmt.Sprintf("rp%d", idx), "subagent", args) +
		sseFinish("tool_calls") + "\n\n"
	upstream := http.HandlerFunc(func(w http.ResponseWriter,
		r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, body)
	})
	fake := httptest.NewServer(upstream)
	t.Cleanup(fake.Close)
	cfg := &config.Config{
		Listen: "127.0.0.1:18686",
		Profiles: map[string]config.Profile{
			"local": {BaseURL: fake.URL + "/v1", Model: "real-model"},
		},
	}
	srv, err := New(cfg, slog.New(
		slog.NewTextHandler(buf, &slog.HandlerOptions{
			Level: slog.LevelDebug,
		})))
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv.SetStateStore(store)
	return srv
}

// fixtureHasSubagent reports whether a recorded body carries the
// subagent tool, i.e. whether conductor will orchestrate it.
func fixtureHasSubagent(body string) bool {
	var fields struct {
		Tools []orchestrate.Tool `json:"tools"`
	}
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		return false
	}
	return orchestrate.HasSubagent(fields.Tools)
}

// TestReplayRecordedTraffic POSTs every recorded request through the
// server and checks the response stays well-formed: the probe worker
// call is relayed, and orchestrated fixtures record their task in
// the session state store.
func TestReplayRecordedTraffic(t *testing.T) {
	bodies := loadFixtures(t)
	for i, body := range bodies {
		name := fmt.Sprintf("fixture_%02d", i+1)
		t.Run(name, func(t *testing.T) {
			buf := &syncBuffer{}
			srv := newReplayServer(t, i, buf)
			req := httptest.NewRequest("POST",
				"/v1/chat/completions", strings.NewReader(body))
			req.Header.Set("x-opencode-session-id",
				fmt.Sprintf("ses_replay_%02d", i+1))
			rec := do(t, srv.Handler(), req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d body = %s", rec.Code, rec.Body)
			}
			ct := rec.Header().Get("Content-Type")
			if !strings.HasPrefix(ct, "text/event-stream") {
				t.Errorf("content type = %q", ct)
			}
			_, calls, finish := collectStream(t, rec.Body.Bytes())
			if len(calls) != 1 {
				t.Fatalf("calls = %v, want the probe call relayed",
					calls)
			}
			if finish != "tool_calls" {
				t.Errorf("finish = %q, want tool_calls", finish)
			}
			if !fixtureHasSubagent(body) {
				// Pass-through: no orchestration, no state.
				return
			}
			sess, err := srv.store.Load(
				fmt.Sprintf("ses_replay_%02d", i+1))
			if err != nil {
				t.Fatalf("session state not written: %v", err)
			}
			if len(sess.Tasks) != 1 ||
				sess.Tasks[0].Title != "replay probe task "+
					fmt.Sprint(i) {
				t.Errorf("tasks = %+v", sess.Tasks)
			}
		})
	}
}

// fixturePrompt returns a distinctive slice of the first user or
// system message text, for the no-prompt-in-logs check.
func fixturePrompt(body string) string {
	var fields struct {
		Messages []orchestrate.Message `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		return ""
	}
	for _, m := range fields.Messages {
		if m.Role != "user" && m.Role != "system" {
			continue
		}
		text := m.Text()
		if len(text) < 24 {
			continue
		}
		if len(text) > 64 {
			text = text[:64]
		}
		return text
	}
	return ""
}

// TestReplayRecordedTrafficNoPromptInLogs verifies that replaying
// real traffic never writes prompt text to the logs, even at debug
// level: logs carry timings and byte counts only.
func TestReplayRecordedTrafficNoPromptInLogs(t *testing.T) {
	bodies := loadFixtures(t)
	for i, body := range bodies {
		probe := fixturePrompt(body)
		if probe == "" {
			continue
		}
		buf := &syncBuffer{}
		srv := newReplayServer(t, i, buf)
		req := httptest.NewRequest("POST",
			"/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("x-opencode-session-id",
			fmt.Sprintf("ses_log_%02d", i+1))
		do(t, srv.Handler(), req)
		if strings.Contains(buf.String(), probe) {
			t.Errorf("fixture %02d: prompt text leaked into logs:\n%s",
				i+1, buf.String())
		}
	}
}