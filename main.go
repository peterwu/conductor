// Conductor is a local provider for opencode that lets a read-only
// orchestrator model direct DeepSeek workers.
//
// See docs/DESIGN.md for the full design.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/peterwu/conductor/internal/config"
	"github.com/peterwu/conductor/internal/server"
	"github.com/peterwu/conductor/internal/state"
)

func main() {
	configPath := flag.String("config", "",
		"path to conductor.json (default "+
			"$XDG_CONFIG_HOME/conductor/conductor.json "+
			"or ~/.config/conductor/conductor.json)")
	recordDir := flag.String("record", "",
		"record every chat request body to this directory "+
			"(test fixtures; contains prompts, keep out of git)")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(*configPath, *recordDir, log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(configPath, recordDir string, log *slog.Logger) error {
	if configPath == "" {
		p, err := defaultConfigPath()
		if err != nil {
			return err
		}
		configPath = p
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	srv, err := server.New(cfg, log)
	if err != nil {
		return err
	}
	if err := srv.SetRecordDir(recordDir); err != nil {
		return err
	}
	// Per-session state lives under the XDG state dir; a failure here
	// is not fatal, orchestration just runs without enforcement.
	if dir, err := state.DefaultDir(); err != nil {
		log.Warn("state dir unavailable", "err", err)
	} else if store, err := state.New(dir); err != nil {
		log.Warn("state store unavailable", "err", err)
	} else {
		srv.SetStateStore(store)
	}

	ctx, stop := signal.NotifyContext(context.Background(),
		syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		if strings.Contains(err.Error(), "address already in use") {
			return fmt.Errorf(
				"port %s already in use; "+
					"is another conductor running? (%w)",
				cfg.Listen, err)
		}
		return fmt.Errorf("listen on %s: %w", cfg.Listen, err)
	}
	log.Info("conductor listening", "addr", cfg.Listen, "config", configPath)

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(
			context.Background(), 5*time.Second)
		defer cancel()
		httpSrv.Shutdown(shutdownCtx)
	}()

	err = httpSrv.Serve(ln)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	log.Info("conductor stopped")
	return nil
}

// defaultConfigPath returns the config location:
// $XDG_CONFIG_HOME/conductor/conductor.json when that variable
// is set to an absolute path, otherwise
// ~/.config/conductor/conductor.json.
func defaultConfigPath() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "conductor", "conductor.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home dir: %w", err)
	}
	return filepath.Join(home, ".config", "conductor",
		"conductor.json"), nil
}
