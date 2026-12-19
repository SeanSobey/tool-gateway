package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/client"
	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/core"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/version"
)

// runServe runs the core in the foreground until it is stopped, goes idle or
// receives an interrupt. The client normally starts it detached.
func runServe(args []string, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintln(stderr, "tg: serve takes no arguments")
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, stderr); err != nil {
		fmt.Fprintf(stderr, "tg: serve: %v\n", err)
		return exitFailed
	}
	return exitOK
}

func serve(ctx context.Context, logw io.Writer) error {
	logger := log.New(logw, "", log.LstdFlags|log.LUTC)
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	if err := state.Ensure(dir); err != nil {
		return err
	}
	cfgPath := filepath.Join(dir, state.ConfigFile)
	opts := core.Options{StateDir: dir, Logger: logger}
	cfg, err := config.Load(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("there is no %s; copy examples/config.yaml there and edit it", cfgPath)
	}
	if err != nil {
		// An older file may still list connections, which the core imports
		// into the database once.
		legacyCfg, conns, lerr := config.LoadLegacy(cfgPath)
		if lerr != nil || len(conns) == 0 {
			return err
		}
		cfg, opts.LegacyConnections, opts.LegacyError = legacyCfg, conns, err
	}
	opts.Config = cfg
	if cfg.IsDocker() {
		return serveDocker(ctx, opts, logger)
	}
	if s, err := state.ReadState(dir); err == nil {
		if _, err := client.Health(s, time.Second); err == nil {
			return fmt.Errorf("a core is already running (pid %d)", s.PID)
		}
	}

	c, err := core.New(opts)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Listen(); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	st := &state.CoreState{
		PID:       os.Getpid(),
		Port:      c.Port(),
		Token:     c.Token(),
		StartedAt: time.Now().UTC(),
		Exe:       exe,
		StartID:   state.SelfStartID(),
		Version:   version.Version,
	}
	if err := state.WriteState(dir, st); err != nil {
		return fmt.Errorf("writing the state file: %w", err)
	}
	defer func() {
		if err := state.RemoveStateIf(dir, st.PID, st.Token); err != nil {
			logger.Printf("removing the state file: %v", err)
		}
	}()
	logger.Printf("core started: pid %d, port %d, idle timeout %s, %d packs", st.PID, st.Port, cfg.Idle, len(c.Packs()))
	reason := c.Serve(ctx)
	logger.Printf("core stopped: pid %d, %s", st.PID, reason)
	return nil
}

// serveDocker runs a docker-mode core in the foreground, as the
// container's main process: it listens on docker.listen with TLS only,
// writes the client's token and certificate into the client folder, never
// stops idle, and stops on an interrupt, SIGTERM (docker stop) or tg core
// stop. It writes no core.json: no client in the container starts or finds
// it; the host's client is pointed at it with TG_CORE_URL and TG_CORE_DIR.
func serveDocker(ctx context.Context, opts core.Options, logger *log.Logger) error {
	c, err := core.New(opts)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Listen(); err != nil {
		return err
	}
	d := opts.Config.Docker
	logger.Printf("core started in docker mode: pid %d, listening on %s with TLS (port %d), for %s on port %d; client folder %s; %d packs",
		os.Getpid(), d.Listen, c.Port(), strings.Join(d.Names, ", "), c.PublicPort(), core.ClientDir(opts.Config, opts.StateDir), len(c.Packs()))
	reason := c.Serve(ctx)
	logger.Printf("core stopped: pid %d, %s", os.Getpid(), reason)
	return nil
}
