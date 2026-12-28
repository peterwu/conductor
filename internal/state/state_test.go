package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess := &Session{
		Tasks: []Task{{
			ID:    "call_1",
			Title: "fix parser",
			Agent: "worker",
			Files: []string{"a.go"},
		}},
		FixRounds:   2,
		Corrections: map[string]int{"call_1": 1},
	}
	if err := store.Save("sess-1", sess); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load("sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tasks) != 1 || got.Tasks[0].Title != "fix parser" ||
		got.FixRounds != 2 || got.Corrections["call_1"] != 1 {
		t.Errorf("round trip = %+v", got)
	}
}

func TestLoadMissingIsFresh(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Load("nope")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got.Tasks) != 0 {
		t.Errorf("missing file should give a fresh session, got %+v", got)
	}
}

func TestLoadCorruptIsFresh(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bad.json"),
		[]byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Load("bad")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got.Tasks) != 0 {
		t.Errorf("corrupt file should give a fresh session, got %+v", got)
	}
}

func TestPathTraversalRejected(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "../escape", "a/b", "..", ".", "se ss"} {
		if _, err := store.Load(id); err == nil {
			t.Errorf("Load(%q) should fail", id)
		}
	}
}

func TestSaveIsAtomic(t *testing.T) {
	dir := t.TempDir()
	store, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save("s", &Session{FixRounds: 1}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "s.json" {
		t.Errorf("dir = %v, want only s.json (no leftover temp)", entries)
	}
}

func TestDefaultDirUsesXDG(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/tmp/xdg-state")
	got, err := DefaultDir()
	if err != nil {
		t.Fatal(err)
	}
	if got != "/tmp/xdg-state/conductor/sessions" {
		t.Errorf("DefaultDir = %q", got)
	}
	t.Setenv("XDG_STATE_HOME", "relative/path")
	got, err = DefaultDir()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(filepath.Dir(got)) != "conductor" ||
		!filepath.IsAbs(got) {
		t.Errorf("relative XDG_STATE_HOME should be ignored, got %q", got)
	}
}
