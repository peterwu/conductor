package orchestrate

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// cpMsg builds a user message from the given lines.
func cpMsg(lines ...string) Message {
	return Message{Role: "user", Content: strings.Join(lines, "\n")}
}

func TestParseCheckpointsForms(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []CheckpointEntry
	}{
		{"native note form",
			"<subagents> lists this session's direct subagent " +
				"sessions\n- ses_a1 (worker, running): fix bug\n" +
				"- ses_b2 (checker, idle): verify",
			[]CheckpointEntry{
				{Session: "ses_a1", Agent: "worker",
					Status: "running"},
				{Session: "ses_b2", Agent: "checker", Status: "idle"},
			}},
		{"bare form without note",
			"- ses_c3 (worker, idle): task",
			[]CheckpointEntry{
				{Session: "ses_c3", Agent: "worker", Status: "idle"},
			}},
		{"agent only, status defaults to running",
			"- ses_d4 (worker): check the thing",
			[]CheckpointEntry{
				{Session: "ses_d4", Agent: "worker",
					Status: "running"},
			}},
		{"status only, agent empty",
			"- ses_e5 (idle)",
			[]CheckpointEntry{
				{Session: "ses_e5", Status: "idle"},
			}},
		{"no parenthetical",
			"- ses_f6",
			[]CheckpointEntry{
				{Session: "ses_f6", Status: "running"},
			}},
		{"title with colons and parens",
			"- ses_g7 (worker, running): fix: the (parser) bug",
			[]CheckpointEntry{
				{Session: "ses_g7", Agent: "worker",
					Status: "running"},
			}},
		{"malformed lines skipped",
			"no dash here\n- nope (worker)\n\n" +
				"- ses_h8 (worker, running): ok",
			[]CheckpointEntry{
				{Session: "ses_h8", Agent: "worker",
					Status: "running"},
			}},
		{"no entries",
			"just prose\n- a plain list item", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseCheckpoints([]Message{cpMsg(tt.text)})
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseCheckpointsCap(t *testing.T) {
	var lines []string
	for i := range 25 {
		lines = append(lines,
			"- ses_cap"+fmt.Sprintf("%02d", i)+" (worker)")
	}
	got := ParseCheckpoints([]Message{cpMsg(lines...)})
	if len(got) != 20 {
		t.Fatalf("entries = %d, want 20", len(got))
	}
	if got[19].Session != "ses_cap19" {
		t.Errorf("last kept = %q, want ses_cap19", got[19].Session)
	}
}

func TestParseCheckpointsLastBlockWins(t *testing.T) {
	msgs := []Message{
		cpMsg("- ses_a1 (worker, running): one"),
		cpMsg("- unrelated prose"),
	}
	got := ParseCheckpoints(msgs)
	if len(got) != 1 || got[0].Session != "ses_a1" {
		t.Errorf("got %+v, want the first block", got)
	}
	msgs = append(msgs, cpMsg("- ses_b2 (checker, idle): two"))
	got = ParseCheckpoints(msgs)
	if len(got) != 1 || got[0].Session != "ses_b2" {
		t.Errorf("got %+v, want the last block", got)
	}
}

func TestParseCheckpointsIgnoresNonUser(t *testing.T) {
	msgs := []Message{
		{Role: "assistant", Content: "- ses_a1 (worker, running): x"},
		{Role: "tool", Content: "- ses_b2 (worker, running): y"},
	}
	if got := ParseCheckpoints(msgs); len(got) != 0 {
		t.Errorf("got %+v, want none", got)
	}
}

func TestReconcileOutstanding(t *testing.T) {
	calls := []SubagentCall{{ID: "c1", Agent: "worker",
		Session: "ses_a1"}}
	entries := []CheckpointEntry{
		{Session: "ses_a1", Agent: "worker", Status: "running"},
		{Session: "ses_b2", Agent: "worker", Status: "running"},
		{Session: "ses_c3", Agent: "checker", Status: "idle"},
		{Session: "ses_d4", Agent: "worker", Status: "running"},
	}
	done := map[string]bool{"ses_d4": true}
	got := ReconcileOutstanding(calls, entries, done)
	if len(got) != 2 {
		t.Fatalf("calls = %+v, want two", got)
	}
	if got[0].Session != "ses_a1" || got[1].Session != "ses_b2" ||
		got[1].Agent != "worker" || got[1].Prompt != "" {
		t.Errorf("calls = %+v", got)
	}
}
