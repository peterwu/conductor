package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/peterwu/conductor/internal/config"
)

func testClient(srvURL string) *Client {
	c := NewClient(config.Profile{
		BaseURL: srvURL + "/v1",
		Model:   "real-model",
		Params:  map[string]any{"temperature": 0.7, "top_p": 0.95},
	}, "")
	c.retryInterval = 10 * time.Millisecond
	c.maxWait = 200 * time.Millisecond
	return c
}

func TestModelRewriteAndParamMerge(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/chat/completions" {
				t.Errorf("path = %q", r.URL.Path)
			}
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Errorf("decode: %v", err)
			}
			w.Write([]byte(`{"ok":true}`))
		}))
	defer srv.Close()

	body := `{"model":"local","messages":[{"role":"user","content":"hi"}],` +
		`"temperature":0.1}`
	resp, err := testClient(srv.URL).ChatCompletions(context.Background(),
		[]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got["model"] != "real-model" {
		t.Errorf("model = %v, want real-model", got["model"])
	}
	if got["temperature"] != 0.1 {
		t.Errorf("temperature = %v, want request value 0.1 kept",
			got["temperature"])
	}
	if got["top_p"] != 0.95 {
		t.Errorf("top_p = %v, want default 0.95 merged in", got["top_p"])
	}
}

func TestStreamingPassthrough(t *testing.T) {
	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"he\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"llo\"}}]}\n\n" +
		"data: [DONE]\n\n"
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, sse)
		}))
	defer srv.Close()

	resp, err := testClient(srv.URL).ChatCompletions(context.Background(),
		[]byte(`{"model":"local","stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if !strings.Contains(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q", ct)
	}
	got, _ := io.ReadAll(resp.Body)
	if string(got) != sse {
		t.Errorf("body = %q, want SSE relayed intact", got)
	}
}

func TestLoadingRetryThenSuccess(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			attempts++
			if attempts < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				io.WriteString(w, `{"error":{"message":"model is loading"}}`)
				return
			}
			io.WriteString(w, `{"ok":true}`)
		}))
	defer srv.Close()

	resp, err := testClient(srv.URL).ChatCompletions(context.Background(),
		[]byte(`{"model":"local"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if attempts != 3 {
		t.Errorf("attempts = %d, want 3", attempts)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != `{"ok":true}` {
		t.Errorf("body = %q", body)
	}
}

func TestLoadingDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error":{"message":"loading model"}}`)
		}))
	defer srv.Close()

	_, err := testClient(srv.URL).ChatCompletions(context.Background(),
		[]byte(`{"model":"local"}`))
	if err == nil || !strings.Contains(err.Error(), "still loading") {
		t.Errorf("err = %v, want still-loading deadline error", err)
	}
}

func TestNonLoading503PassedThrough(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			attempts++
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error":{"message":"quota exceeded"}}`)
		}))
	defer srv.Close()

	resp, err := testClient(srv.URL).ChatCompletions(context.Background(),
		[]byte(`{"model":"local"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1 (no retry for non-loading 503)",
			attempts)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503 relayed", resp.StatusCode)
	}
}

func TestConnectionRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // free the port so connections are refused

	_, err := testClient(url).ChatCompletions(context.Background(),
		[]byte(`{"model":"local"}`))
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if !strings.Contains(err.Error(), "llamactl service start") {
		t.Errorf("err = %v, want llamactl hint", err)
	}
}

func TestCancellation(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	_, err := testClient(srv.URL).ChatCompletions(ctx,
		[]byte(`{"model":"local"}`))
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}
