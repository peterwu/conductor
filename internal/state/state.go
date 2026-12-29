// Package state holds the per-session plan file, keyed by the
// x-opencode-session-id header. It stores task titles and round counts
// so restarts and compaction don't lose progress; worker status itself
// is rebuilt from the conversation opencode sends each time.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Task is one delegated unit of work, keyed by the subagent tool-call
// ID opencode assigned it.
type Task struct {
	ID    string   `json:"id"`
	Title string   `json:"title"`
	Agent string   `json:"agent"`
	Files []string `json:"files,omitempty"`
}

// Session is the on-disk plan file for one opencode session.
type Session struct {
	// Tasks records every subagent call Conductor let through, so
	// titles survive compaction.
	Tasks []Task `json:"tasks,omitempty"`
	// FixRounds counts checker-to-worker fix rounds for the review
	// limit.
	FixRounds int `json:"fix_rounds,omitempty"`
	// Fallback is set by the user's "#fallback" directive; while
	// true every subagent call is sent to the fallback model.
	Fallback bool `json:"fallback,omitempty"`
	// Corrections counts how many times a malformed subagent call at
	// each call site was corrected, enforcing the retry-once rule.
	Corrections map[string]int `json:"corrections,omitempty"`
}

// Store reads and writes session files under a directory.
type Store struct {
	dir string
}

// New returns a store rooted at dir, creating it if needed.
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("state dir %s: %w", dir, err)
	}
	return &Store{dir: dir}, nil
}

// DefaultDir returns the session directory: $XDG_STATE_HOME when set
// to an absolute path, otherwise ~/.local/state.
func DefaultDir() (string, error) {
	if dir := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "conductor", "sessions"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home dir: %w", err)
	}
	return filepath.Join(home, ".local", "state", "conductor", "sessions"), nil
}

// Load returns the session file for id. A missing or corrupt file is
// treated as a fresh session; real I/O errors are returned.
func (s *Store) Load(id string) (*Session, error) {
	path, err := s.path(id)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &Session{}, nil
		}
		return nil, fmt.Errorf("read session %s: %w", id, err)
	}
	var sess Session
	if err := json.Unmarshal(data, &sess); err != nil {
		// Corrupt file: start fresh rather than losing the session.
		return &Session{}, nil
	}
	return &sess, nil
}

// Save writes the session atomically: a temp file in the same
// directory, then a rename.
func (s *Store) Save(id string, sess *Session) error {
	path, err := s.path(id)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write session %s: %w", id, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rename session %s: %w", id, err)
	}
	return nil
}

// path maps a session ID to its file, rejecting anything that could
// escape the directory.
func (s *Store) path(id string) (string, error) {
	if id == "" {
		return "", errors.New("session id is required")
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return "", fmt.Errorf("invalid session id %q", id)
	}
	if id == "." || id == ".." || strings.Contains(id, "..") {
		return "", fmt.Errorf("invalid session id %q", id)
	}
	return filepath.Join(s.dir, id+".json"), nil
}
