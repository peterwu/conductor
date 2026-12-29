package orchestrate

import "testing"

func TestCheckSubagentArgsFallbackAlias(t *testing.T) {
	for _, name := range []string{"fallback", "Fallback/fallback"} {
		args, fix := CheckSubagentArgs(`{"agent":"worker",`+
			`"prompt":"x","model":"`+name+`"}`, []string{"local/a"})
		if fix != "" || args["model"] != "local/a" {
			t.Errorf("%s: args = %v, fix = %q", name, args, fix)
		}
	}
}
