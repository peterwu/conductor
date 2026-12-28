package orchestrate

import (
	"encoding/json"
	"testing"
)

func tools(names ...string) []Tool {
	out := make([]Tool, 0, len(names))
	for _, n := range names {
		out = append(out, Tool{
			Type:     "function",
			Function: ToolFunction{Name: n},
		})
	}
	return out
}

func TestFilterTools(t *testing.T) {
	got, removed := FilterTools(tools("read", "bash", "subagent",
		"edit", "glob"))
	if !removed {
		t.Error("bash/edit should be removed")
	}
	var names []string
	for _, tool := range got {
		names = append(names, tool.Function.Name)
	}
	want := []string{"read", "subagent", "glob"}
	if len(names) != len(want) {
		t.Fatalf("kept = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("kept = %v, want %v", names, want)
		}
	}
}

func TestFilterToolsNothingRemoved(t *testing.T) {
	_, removed := FilterTools(tools("read", "grep"))
	if removed {
		t.Error("allowlisted tools should not count as removed")
	}
}

func TestHasSubagent(t *testing.T) {
	if HasSubagent(tools("read", "bash")) {
		t.Error("no subagent in list")
	}
	if !HasSubagent(tools("read", "subagent")) {
		t.Error("subagent missing from list")
	}
}

func check(t *testing.T, raw string) map[string]any {
	t.Helper()
	clean, fix := CheckSubagentArgs(raw)
	if fix != "" {
		t.Fatalf("CheckSubagentArgs(%s) fix = %q", raw, fix)
	}
	return clean
}

func TestCheckSubagentArgsOK(t *testing.T) {
	clean := check(t, `{"agent":"worker","prompt":`+
		`"fix the parser in parser.go","model":"deepseek/free"}`)
	if clean["agent"] != "worker" {
		t.Errorf("agent = %v", clean["agent"])
	}
	if _, ok := clean["model"]; ok {
		t.Error("model override should be stripped")
	}
	if _, ok := clean["prompt"]; !ok {
		t.Error("prompt missing")
	}
}

func TestCheckSubagentArgsAliases(t *testing.T) {
	clean := check(t, `{"agentType":"checker","task":"review parser.go"}`)
	if clean["agent"] != "checker" {
		t.Errorf("agent = %v, want checker", clean["agent"])
	}
	if _, ok := clean["task"]; !ok {
		t.Error("original keys should be preserved")
	}
	if _, ok := clean["prompt"]; ok {
		t.Error("prompt should not be duplicated when task exists")
	}
}

func TestCheckSubagentArgsInvalid(t *testing.T) {
	cases := map[string]string{
		`not json`:                         "invalid json",
		`{"agent":"","prompt":"x"}`:        "missing agent",
		`{"agent":"hacker","prompt":"x"}`:  "unknown agent",
		`{"agent":"worker"}`:               "missing prompt",
		`{"agent":"worker","prompt":"  "}`: "blank prompt",
	}
	for raw, want := range cases {
		clean, fix := CheckSubagentArgs(raw)
		if clean != nil || fix == "" {
			t.Errorf("CheckSubagentArgs(%s) = (%v, %q), want failure",
				raw, clean, fix)
			continue
		}
		if fix == "" {
			t.Errorf("no message for %s (%s)", raw, want)
		}
	}
}

func TestLimits(t *testing.T) {
	if !CanStartWorker(2, 3) || CanStartWorker(3, 3) {
		t.Error("worker limit wrong")
	}
	if !CanStartWorker(0, 0) {
		t.Error("limit 0 means unlimited")
	}
	if !CanFixRound(2, 3) || CanFixRound(3, 3) {
		t.Error("fix round limit wrong")
	}
	if !CorrectionAllowed(0) || CorrectionAllowed(1) {
		t.Error("correction should be allowed once")
	}
}

func TestCheckSubagentArgsRoundTrip(t *testing.T) {
	raw := `{"agent":"worker","description":"do the thing","files":["a.go"]}`
	clean := check(t, raw)
	data, err := json.Marshal(clean)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back["agent"] != "worker" {
		t.Errorf("round trip lost agent: %v", back)
	}
	if _, ok := back["files"]; !ok {
		t.Error("unrecognised keys should survive")
	}
}
