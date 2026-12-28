// Package config loads and validates conductor.json: listen address,
// upstream profiles (local llama.cpp router, optional cloud model) and
// orchestration limits.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Config is the on-disk shape of conductor.json.
type Config struct {
	// Listen is the "host:port" Conductor binds to.
	Listen string `json:"listen"`
	// Token is required when Listen is not a loopback address.
	Token string `json:"token,omitempty"`
	// Profiles maps a model name (as opencode sees it) to an upstream.
	Profiles map[string]Profile `json:"profiles"`
	// Limits caps orchestration behaviour (used from Phase 2 on).
	Limits Limits `json:"limits"`
	// FallbackModels lists providerID/modelID values the
	// orchestrator may assign to subagents via the subagent tool's
	// model parameter. Empty means no overrides are allowed.
	FallbackModels []string `json:"fallback_models,omitempty"`
}

// Profile describes one upstream model.
type Profile struct {
	// BaseURL is the OpenAI-compatible root, e.g. http://127.0.0.1:9931/v1.
	BaseURL string `json:"base_url"`
	// Model is the model ID sent to the upstream.
	Model string `json:"model"`
	// Params holds sampling parameters merged into forwarded requests.
	Params map[string]any `json:"params,omitempty"`
	// APIKeyEnv names the environment variable holding the API key, if any.
	APIKeyEnv string `json:"api_key_env,omitempty"`
}

// Limits caps parallel workers and review rounds.
type Limits struct {
	ParallelWorkers int `json:"parallel_workers"`
	ReviewRounds    int `json:"review_rounds"`
}

const (
	defaultListen          = "127.0.0.1:18686"
	defaultParallelWorkers = 3
	defaultReviewRounds    = 3
)

// Load reads and validates the config file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) validate() error {
	if c.Listen == "" {
		c.Listen = defaultListen
	}
	host, port, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("listen %q: %w", c.Listen, err)
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return fmt.Errorf("listen %q: invalid port %q", c.Listen, port)
	}
	if !IsLoopback(host) && c.Token == "" {
		return fmt.Errorf("listen %q: non-loopback bind requires a token",
			c.Listen)
	}
	if len(c.Profiles) == 0 {
		return errors.New("config: at least one profile is required")
	}
	for name, p := range c.Profiles {
		u, err := url.Parse(p.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
			u.Host == "" {
			return fmt.Errorf("profile %q: invalid base_url %q",
				name, p.BaseURL)
		}
		if p.Model == "" {
			return fmt.Errorf("profile %q: model is required", name)
		}
	}
	if c.Limits.ParallelWorkers < 0 {
		return errors.New("limits: parallel_workers must not be negative")
	}
	if c.Limits.ReviewRounds < 0 {
		return errors.New("limits: review_rounds must not be negative")
	}
	if c.Limits.ParallelWorkers == 0 {
		c.Limits.ParallelWorkers = defaultParallelWorkers
	}
	if c.Limits.ReviewRounds == 0 {
		c.Limits.ReviewRounds = defaultReviewRounds
	}
	for i, m := range c.FallbackModels {
		provider, modelID, ok := strings.Cut(m, "/")
		if !ok || provider == "" || modelID == "" {
			return fmt.Errorf("fallback_models[%d]: %q must be "+
				"providerID/modelID", i, m)
		}
	}
	return nil
}

// IsLoopback reports whether host is a loopback address or "localhost".
func IsLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
