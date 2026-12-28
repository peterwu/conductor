package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peterwu/conductor/internal/config"
	"github.com/peterwu/conductor/internal/state"
	"github.com/peterwu/conductor/internal/upstream"
)

func newTestServer(t *testing.T, upstream http.Handler, token string) *Server {
	t.Helper()
	fake := httptest.NewServer(upstream)
	t.Cleanup(fake.Close)
	cfg := &config.Config{
		Listen: "127.0.0.1:18686",
		Token:  token,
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

func do(t *testing.T, h http.Handler,
	req *http.Request,
) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestModelsListing(t *testing.T) {
	srv := newTestServer(t, http.NotFoundHandler(), "")
	rec := do(t, srv.Handler(), httptest.NewRequest("GET", "/v1/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var got struct {
		Object string `json:"object"`
		Data   []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Object != "list" || len(got.Data) != 1 || got.Data[0].ID != "local" {
		t.Errorf("body = %s", rec.Body)
	}
}

func TestOriginRejected(t *testing.T) {
	srv := newTestServer(t, http.NotFoundHandler(), "")
	req := httptest.NewRequest("GET", "/v1/models", nil)
	req.Header.Set("Origin", "http://evil.example")
	rec := do(t, srv.Handler(), req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}

func TestChatNonStream(t *testing.T) {
	var gotModel string
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		gotModel, _ = req["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"hi"}}]}`)
	})
	srv := newTestServer(t, upstream, "")
	body := strings.NewReader(`{"model":"conductor/local","messages":[]}`)
	req := httptest.NewRequest("POST", "/v1/chat/completions", body)
	rec := do(t, srv.Handler(), req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body)
	}
	if gotModel != "real-model" {
		t.Errorf("upstream model = %q, want real-model", gotModel)
	}
	if !strings.Contains(rec.Body.String(), "hi") {
		t.Errorf("body = %s", rec.Body)
	}
}

func TestChatStreamRelay(t *testing.T) {
	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n" +
		"data: [DONE]\n\n"
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sse)
	})
	srv := newTestServer(t, upstream, "")
	body := strings.NewReader(`{"model":"local","stream":true}`)
	req := httptest.NewRequest("POST", "/v1/chat/completions", body)
	rec := do(t, srv.Handler(), req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Body.String() != sse {
		t.Errorf("body = %q, want SSE relayed intact", rec.Body)
	}
}

func TestTokenEnforced(t *testing.T) {
	srv := newTestServer(t, http.NotFoundHandler(), "secret")
	rec := do(t, srv.Handler(), httptest.NewRequest("GET", "/v1/models", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no token: status = %d, want 401", rec.Code)
	}
	req := httptest.NewRequest("GET", "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = do(t, srv.Handler(), req)
	if rec.Code != http.StatusOK {
		t.Errorf("with token: status = %d, want 200", rec.Code)
	}
}

func TestUnknownModel(t *testing.T) {
	srv := newTestServer(t, http.NotFoundHandler(), "")
	body := strings.NewReader(`{"model":"gpt-9","messages":[]}`)
	req := httptest.NewRequest("POST", "/v1/chat/completions", body)
	rec := do(t, srv.Handler(), req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestUpstreamDownIs502(t *testing.T) {
	fake := httptest.NewServer(http.NotFoundHandler())
	url := fake.URL
	fake.Close() // free the port so connections are refused
	srv := newTestServer(t, nil, "")
	srv.clients["local"] = mustClient(t, url)
	body := strings.NewReader(`{"model":"local","messages":[]}`)
	req := httptest.NewRequest("POST", "/v1/chat/completions", body)
	rec := do(t, srv.Handler(), req)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
}

func mustClient(t *testing.T, baseURL string) *upstream.Client {
	t.Helper()
	return upstream.NewClient(config.Profile{BaseURL: baseURL, Model: "m"}, "")
}

func TestRecordWritesBodies(t *testing.T) {
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[]}`)
	})
	srv := newTestServer(t, upstream, "")
	dir := t.TempDir()
	if err := srv.SetRecordDir(dir); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		body := strings.NewReader(`{"model":"local","messages":[]}`)
		req := httptest.NewRequest("POST", "/v1/chat/completions", body)
		rec := do(t, srv.Handler(), req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("recorded %d files, want 2", len(entries))
	}
	data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"model":"local","messages":[]}` {
		t.Errorf("recorded body = %s", data)
	}
}

func TestRecordDisabledByDefault(t *testing.T) {
	srv := newTestServer(t,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"choices":[]}`)
		}), "")
	if srv.recordDir != "" {
		t.Error("record dir should default to off")
	}
}

func toolEntry(name string) string {
	return `{"type":"function","function":{"name":"` + name +
		`","parameters":{"type":"object"}}}`
}

func TestChatToolsFilteredToAllowlist(t *testing.T) {
	var got map[string]any
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"choices":[]}`)
	})
	srv := newTestServer(t, upstream, "")
	body := `{"model":"local","stream":true,"temperature":0.5,"tools":[` +
		toolEntry("browser_click") + "," + toolEntry("read") + "," +
		toolEntry("glob") + "," + toolEntry("grep") + "," +
		toolEntry("subagent") + "," + toolEntry("skill") + `]}`
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(body))
	rec := do(t, srv.Handler(), req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body)
	}
	tools, ok := got["tools"].([]any)
	if !ok {
		t.Fatalf("upstream tools = %v", got["tools"])
	}
	var names []string
	for _, tl := range tools {
		fn := tl.(map[string]any)["function"].(map[string]any)
		names = append(names, fn["name"].(string))
	}
	if strings.Join(names, ",") != "read,glob,grep,subagent" {
		t.Errorf("upstream tools = %v", names)
	}
	if got["temperature"] != 0.5 || got["stream"] != true {
		t.Errorf("other fields not preserved: %v", got)
	}
}

func TestChatWithoutSubagentPassesThrough(t *testing.T) {
	var raw []byte
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ = io.ReadAll(r.Body)
		io.WriteString(w, `{"choices":[]}`)
	})
	srv := newTestServer(t, upstream, "")
	// Title-style request: tools present but no subagent tool. The
	// tools must reach upstream untouched (the model field is
	// rewritten to the profile's real model, as always).
	body := `{"model":"local","tools":[` + toolEntry("read") + `]}`
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(body))
	rec := do(t, srv.Handler(), req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body)
	}
	var got struct {
		Tools []struct {
			Function struct{ Name string } `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Tools) != 1 || got.Tools[0].Function.Name != "read" {
		t.Errorf("upstream tools = %+v, want them unchanged", got.Tools)
	}
}

func TestChatStateStoreLoaded(t *testing.T) {
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[]}`)
	})
	srv := newTestServer(t, upstream, "")
	dir := t.TempDir()
	store, err := state.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetStateStore(store)
	if err := store.Save("ses_abc", &state.Session{
		Tasks: []state.Task{{ID: "t1", Title: "do a thing", Agent: "worker"}},
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"local","messages":[]}`))
	req.Header.Set("x-opencode-session-id", "ses_abc")
	rec := do(t, srv.Handler(), req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body)
	}
	sess := srv.sessionFor(req)
	if sess == nil || len(sess.Tasks) != 1 ||
		sess.Tasks[0].Title != "do a thing" {
		t.Errorf("session state = %+v, want the saved task", sess)
	}
	if srv.sessionFor(httptest.NewRequest("GET", "/v1/models", nil)) != nil {
		t.Error("request without session header should load no state")
	}
}
