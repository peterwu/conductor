package orchestrate

import "strings"

// FallbackMode reports whether the user has switched forced fallback
// on. A user message line reading "#fallback" turns it on and
// "#fallback off" turns it off; the latest one wins. current is kept
// when no directive is present, so the setting survives compaction.
// Worker reports and compaction checkpoints also arrive as user
// messages and are ignored: both can repeat old text.
func FallbackMode(messages []Message, current bool) bool {
	for _, m := range messages {
		if m.Role != "user" {
			continue
		}
		text := m.Text()
		if strings.Contains(text, "<background-result") ||
			strings.Contains(text, "<conversation-checkpoint>") {
			continue
		}
		for _, line := range strings.Split(text, "\n") {
			switch strings.TrimSpace(line) {
			case "#fallback":
				current = true
			case "#fallback off":
				current = false
			}
		}
	}
	return current
}
