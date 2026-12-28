package config

import (
	"os"
	"path/filepath"
	"testing"
)

const validConfig = `{
  "listen": "127.0.0.1:18686",
  "profiles": {
    "local": {
      "base_url": "http://127.0.0.1:9931/v1",
      "model": "ggml-org/Qwen4-35B-A3B-GGUF:Q4_K_M",
      "params": { "temperature": 1.0, "top_p": 0.95, "top_k": 20 }
    }
  },
  "limits": { "parallel_workers": 3, "review_rounds": 3 }
}`

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "conductor.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadValid(t *testing.T) {
	c, err := Load(writeConfig(t, validConfig))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Listen != "127.0.0.1:18686" {
		t.Errorf("Listen = %q", c.Listen)
	}
	p, ok := c.Profiles["local"]
	if !ok {
		t.Fatal("missing local profile")
	}
	if p.BaseURL != "http://127.0.0.1:9931/v1" ||
		p.Model != "ggml-org/Qwen4-35B-A3B-GGUF:Q4_K_M" {
		t.Errorf("profile = %+v", p)
	}
	if p.Params["temperature"] != 1.0 {
		t.Errorf("params = %v", p.Params)
	}
	if c.Limits.ParallelWorkers != 3 || c.Limits.ReviewRounds != 3 {
		t.Errorf("limits = %+v", c.Limits)
	}
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(writeConfig(t, `{"profiles":{"local":{"base_url":`+
		`"http://127.0.0.1:9931/v1","model":"m"}}}`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Listen != defaultListen {
		t.Errorf("Listen = %q, want %q", c.Listen, defaultListen)
	}
	if c.Limits.ParallelWorkers != defaultParallelWorkers ||
		c.Limits.ReviewRounds != defaultReviewRounds {
		t.Errorf("limits = %+v, want defaults", c.Limits)
	}
}

func TestLoadNonLoopbackRequiresToken(t *testing.T) {
	base := `{"listen":"0.0.0.0:18686","profiles":{"local":` +
		`{"base_url":"http://127.0.0.1:9931/v1","model":"m"}}}`
	if _, err := Load(writeConfig(t, base)); err == nil {
		t.Error("non-loopback without token: want error, got nil")
	}
	withToken := `{"listen":"0.0.0.0:18686","token":"secret",` +
		`"profiles":{"local":{"base_url":"http://127.0.0.1:9931/v1",` +
		`"model":"m"}}}`
	if _, err := Load(writeConfig(t, withToken)); err != nil {
		t.Errorf("non-loopback with token: %v", err)
	}
}

func TestLoadInvalid(t *testing.T) {
	tests := []struct{ name, content string }{
		{"bad JSON", `{`},
		{"unknown field", `{"listen":"127.0.0.1:1","bogus":true,` +
			`"profiles":{"local":{"base_url":"http://x/v1","model":"m"}}}`},
		{"no profiles", `{"listen":"127.0.0.1:18686","profiles":{}}`},
		{"bad base_url", `{"listen":"127.0.0.1:18686","profiles":{"local":` +
			`{"base_url":"not a url","model":"m"}}}`},
		{"missing model", `{"listen":"127.0.0.1:18686","profiles":{"local":` +
			`{"base_url":"http://x/v1"}}}`},
		{"bad port", `{"listen":"127.0.0.1:99999","profiles":{"local":` +
			`{"base_url":"http://x/v1","model":"m"}}}`},
		{"negative limits", `{"listen":"127.0.0.1:18686","profiles":` +
			`{"local":{"base_url":"http://x/v1","model":"m"}},` +
			`"limits":{"review_rounds":-1}}`},
		{"bad fallback entry", `{"listen":"127.0.0.1:18686",` +
			`"profiles":{"local":{"base_url":"http://x/v1",` +
			`"model":"m"}},"fallback_models":["no-slash"]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, tt.content)); err == nil {
				t.Error("want error, got nil")
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.json")); err == nil {
		t.Error("want error for missing file, got nil")
	}
}

func TestLoadFallbackModels(t *testing.T) {
	c, err := Load(writeConfig(t, `{"listen":"127.0.0.1:18686",`+
		`"profiles":{"local":{"base_url":"http://x/v1","model":"m"}},`+
		`"fallback_models":["local/qwen4-35b-a3b","local/other"]}`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []string{"local/qwen4-35b-a3b", "local/other"}
	if len(c.FallbackModels) != len(want) {
		t.Fatalf("FallbackModels = %v, want %v", c.FallbackModels, want)
	}
	for i := range want {
		if c.FallbackModels[i] != want[i] {
			t.Errorf("FallbackModels[%d] = %q, want %q", i,
				c.FallbackModels[i], want[i])
		}
	}
}

func TestIsLoopback(t *testing.T) {
	for _, host := range []string{
		"127.0.0.1", "127.5.5.5", "::1", "localhost",
	} {
		if !IsLoopback(host) {
			t.Errorf("IsLoopback(%q) = false", host)
		}
	}
	for _, host := range []string{
		"", "0.0.0.0", "192.168.1.5", "example.com", "::",
	} {
		if IsLoopback(host) {
			t.Errorf("IsLoopback(%q) = true", host)
		}
	}
}
