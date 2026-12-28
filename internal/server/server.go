// Package server implements the OpenAI-compatible HTTP API that opencode
// talks to: /v1/models, /v1/chat/completions and streaming, plus the
// loopback-only security checks from the design (Origin rejection,
// token required on non-loopback).
package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/peterwu/conductor/internal/config"
	"github.com/peterwu/conductor/internal/upstream"
)

// Server exposes the OpenAI-compatible API backed by the configured
// profiles.
type Server struct {
	cfg       *config.Config
	clients   map[string]*upstream.Client
	log       *slog.Logger
	recordDir string
	recordSeq atomic.Int64
}

// New builds a server for the config, creating one upstream client per
// profile. Keys named by api_key_env are resolved now; a missing
// environment variable is an error.
func New(cfg *config.Config, log *slog.Logger) (*Server, error) {
	clients := make(map[string]*upstream.Client, len(cfg.Profiles))
	for name, p := range cfg.Profiles {
		key := ""
		if p.APIKeyEnv != "" {
			key = os.Getenv(p.APIKeyEnv)
			if key == "" {
				return nil, fmt.Errorf("profile %q: environment variable %s is not set", name, p.APIKeyEnv)
			}
		}
		clients[name] = upstream.NewClient(p, key)
	}
	return &Server{cfg: cfg, clients: clients, log: log}, nil
}

// SetRecordDir turns on request recording: every chat request body is
// written to dir as JSON, one file per request. Recording is opt-in
// and for building test fixtures from real opencode traffic; the
// files contain prompts, so the record directory must stay out of
// version control.
func (s *Server) SetRecordDir(dir string) error {
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("record dir %s: %w", dir, err)
	}
	s.recordDir = dir
	return nil
}

// record writes one request body to the record directory, if set.
func (s *Server) record(body []byte) {
	if s.recordDir == "" {
		return
	}
	name := fmt.Sprintf("%d-%04d.json", time.Now().UnixNano(), s.recordSeq.Add(1))
	if err := os.WriteFile(filepath.Join(s.recordDir, name), body, 0o600); err != nil {
		s.log.Warn("record failed", "err", err)
	}
}

// Handler returns the HTTP handler with the security checks applied.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", s.handleModels)
	mux.HandleFunc("POST /v1/chat/completions", s.handleChat)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return s.guard(mux)
}

// guard rejects browser-origin requests and enforces the token when
// one is configured. opencode never sends an Origin header; browsers
// always do.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" {
			writeError(w, http.StatusForbidden, "browser origins are not allowed")
			return
		}
		if s.cfg.Token != "" && r.Header.Get("Authorization") != "Bearer "+s.cfg.Token {
			writeError(w, http.StatusUnauthorized, "missing or bad token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// handleModels lists one model entry per configured profile.
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	names := s.profileNames()
	type model struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Created int64  `json:"created"`
		OwnedBy string `json:"owned_by"`
	}
	data := make([]model, 0, len(names))
	now := time.Now().Unix()
	for _, name := range names {
		data = append(data, model{ID: name, Object: "model", Created: now, OwnedBy: "conductor"})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

// handleChat forwards a chat completion to the profile's upstream and
// relays the response, streaming included. Logs carry timings and byte
// counts only, never prompts.
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	var req struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	s.record(body)
	// Accept both "local" and "conductor/local" for robustness.
	name := strings.TrimPrefix(req.Model, "conductor/")
	client, ok := s.clients[name]
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown model %q; available: %s",
			req.Model, strings.Join(s.profileNames(), ", ")))
		return
	}
	resp, err := client.ChatCompletions(r.Context(), body)
	if err != nil {
		s.log.Warn("upstream failed", "profile", name, "err", err, "duration", time.Since(start))
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	w.WriteHeader(resp.StatusCode)
	rc := http.NewResponseController(w)
	var n int64
	buf := make([]byte, 8<<10)
	for {
		read, rerr := resp.Body.Read(buf)
		if read > 0 {
			w.Write(buf[:read])
			rc.Flush() // relay SSE chunks as they arrive
			n += int64(read)
		}
		if rerr != nil {
			break
		}
	}
	s.log.Info("chat", "profile", name, "status", resp.StatusCode,
		"bytes", n, "duration", time.Since(start))
}

func (s *Server) profileNames() []string {
	names := make([]string, 0, len(s.cfg.Profiles))
	for name := range s.cfg.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{"message": msg, "type": "conductor_error"},
	})
}
