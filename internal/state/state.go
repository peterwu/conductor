// Package state holds the per-session plan file, keyed by the
// x-opencode-session-id header. It stores task titles and round counts
// so restarts and compaction don't lose progress; worker status itself
// is rebuilt from the conversation opencode sends each time.
package state