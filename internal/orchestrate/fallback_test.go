package orchestrate

import "testing"

func TestFallbackMode(t *testing.T) {
	user := func(s string) Message { return Message{Role: "user", Content: s} }
	report := user("<background-result sessionID=\"ses_1\">\n#fallback off\n")
	checkpoint := user("<conversation-checkpoint>\n#fallback\n")
	cases := []struct {
		name     string
		messages []Message
		current  bool
		want     bool
	}{
		{"on", []Message{user("limit hit\n#fallback")}, false, true},
		{"off", []Message{
			user("#fallback"), user("#fallback off"),
		}, false, false},
		{"survives compaction", nil, true, true},
		{"report ignored", []Message{report}, true, true},
		{"checkpoint ignored", []Message{checkpoint}, false, false},
		{"mention only", []Message{
			user("what does #fallback do?"),
		}, false, false},
	}
	for _, c := range cases {
		if got := FallbackMode(c.messages, c.current); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
