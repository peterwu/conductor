package server

import (
	"strings"
	"testing"
)

func TestAddFallbackHint(t *testing.T) {
	body := []byte(`{"tools":[{"type":"function",` +
		`"function":{"name":"subagent","strict":true}}]}`)
	got := string(addFallbackHint(body, []string{"local/a"}))
	for _, want := range []string{`local/a`, `"strict":true`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	if got := addFallbackHint(body, nil); string(got) != string(body) {
		t.Errorf("body changed with no fallback: %s", got)
	}
}
