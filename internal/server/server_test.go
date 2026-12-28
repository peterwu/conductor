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

func do(t *testing.T, h http.Handler, req *http.Request) *httptest.ResponseRecorder {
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
	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"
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
	srv := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[]}`)
	}), "")
	if srv.recordDir != "" {
		t.Error("record dir should default to off")
	}
}
