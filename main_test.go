package main

import (
	"path/filepath"
	"testing"
)

func TestDefaultConfigPathXDG(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	got, err := defaultConfigPath()
	if err != nil {
		t.Fatalf("defaultConfigPath: %v", err)
	}
	want := filepath.Join(xdg, "conductor", "conductor.json")
	if got != want {
		t.Errorf("defaultConfigPath = %q, want %q", got, want)
	}
}

func TestDefaultConfigPathHomeFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	got, err := defaultConfigPath()
	if err != nil {
		t.Fatalf("defaultConfigPath: %v", err)
	}
	want := filepath.Join(home, ".config", "conductor",
		"conductor.json")
	if got != want {
		t.Errorf("defaultConfigPath = %q, want %q", got, want)
	}
}

func TestDefaultConfigPathRelativeXDGIgnored(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "relative/path")
	t.Setenv("HOME", home)
	got, err := defaultConfigPath()
	if err != nil {
		t.Fatalf("defaultConfigPath: %v", err)
	}
	want := filepath.Join(home, ".config", "conductor",
		"conductor.json")
	if got != want {
		t.Errorf("defaultConfigPath = %q, want %q", got, want)
	}
}
