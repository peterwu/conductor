// Package upstream calls the orchestrator model, either the local
// llama.cpp router or a cloud profile, forwarding requests and
// streaming responses back to opencode.
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/peterwu/conductor/internal/config"
)

const (
	// loadRetryInterval is how long to wait between attempts while the
	// upstream reports the model is still loading.
	loadRetryInterval = 5 * time.Second
	// maxLoadWait caps the total time spent waiting for a loading model.
	maxLoadWait = 10 * time.Minute
)

// Client forwards chat completion requests to one profile's upstream.
type Client struct {
	profile  config.Profile
	endpoint string
	apiKey   string
	http     *http.Client
	// retryInterval and maxWait are tunable for tests.
	retryInterval time.Duration
	maxWait       time.Duration
}

// NewClient builds a client for the given profile. apiKey may be empty
// for local profiles.
func NewClient(p config.Profile, apiKey string) *Client {
	return &Client{
		profile:  p,
		endpoint: strings.TrimSuffix(p.BaseURL, "/") + "/chat/completions",
		apiKey:   apiKey,
		http:     &http.Client{
			// No client timeout: a cold model load can take minutes.
			// Cancellation rides on the request context instead.
		},
		retryInterval: loadRetryInterval,
		maxWait:       maxLoadWait,
	}
}

// ChatCompletions forwards an OpenAI-format request body to the
// upstream. The model field is rewritten to the profile's model and
// the profile's params fill in sampling parameters the request omits.
// The returned response is the upstream's own, SSE streaming included;
// the caller must close its body.
//
// While the upstream answers 503 with a loading message the call waits
// and retries, bounded by maxWait and by ctx. A refused connection
// fails fast with a hint about llamactl.
func (c *Client) ChatCompletions(ctx context.Context,
	body []byte) (*http.Response, error) {
	payload, err := c.prepare(body)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(c.maxWait)
	for {
		resp, err := c.do(ctx, payload)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf(
				"upstream %s unreachable: %w "+
					"(is the router running? try: llamactl service start)",
				c.endpoint, err)
		}
		if isLoading(resp) {
			io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if !time.Now().Before(deadline) {
				return nil, fmt.Errorf("upstream %s still loading after %s",
					c.endpoint, c.maxWait)
			}
			if !sleepCtx(ctx, c.retryInterval) {
				return nil, ctx.Err()
			}
			continue
		}
		return resp, nil
	}
}

// prepare rewrites the model and merges default params into a request.
func (c *Client) prepare(body []byte) ([]byte, error) {
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("parse request: %w", err)
	}
	req["model"] = c.profile.Model
	for k, v := range c.profile.Params {
		if _, ok := req[k]; !ok {
			req[k] = v
		}
	}
	return json.Marshal(req)
}

func (c *Client) do(ctx context.Context,
	payload []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	return c.http.Do(req)
}

// isLoading reports whether a response is a 503 saying the model is
// still loading. It consumes up to 4 KiB of the body to decide.
func isLoading(resp *http.Response) bool {
	if resp.StatusCode != http.StatusServiceUnavailable {
		return false
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return strings.Contains(strings.ToLower(string(snippet)), "load")
}

// sleepCtx waits for d or until ctx is done, reporting which happened.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
