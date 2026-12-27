// Package orchestrate applies the rules from section 4 of the design:
// the tool allowlist (read, glob, grep, subagent), subagent call
// checking and retry, task format validation, parallel worker limits,
// outstanding-report waiting, the review round limit, and pass-through
// for requests without tools.
package orchestrate