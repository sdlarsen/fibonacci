// Command fibonacci runs the Fibonacci HTTP API and internal metrics/health server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/sdlarsen/fibonacci/internal/config"
	"github.com/sdlarsen/fibonacci/internal/metrics"
	"github.com/sdlarsen/fibonacci/internal/server"
)

var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "version" {
		_, _ = fmt.Fprintln(stdout, version)
		return 0
	}

	cfg, err := config.Load(args, getenv)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintf(stderr, "configuration error: %v\n", err)
		return 2
	}

	logger := newLogger(stdout, cfg.LogLevel, cfg.LogFormat)
	if cfg.AuthDisabled {
		logger.Warn("trusted-proxy authentication is DISABLED; intended for local development only")
	}

	m := metrics.New(metrics.DefaultMaxTrackedUsers)
	srv := server.New(cfg, logger, m)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := srv.Run(ctx); err != nil {
		logger.Error("server exited with error", "error", err)
		return 1
	}

	logger.Info("shutdown complete")
	return 0
}

func newLogger(out io.Writer, level slog.Level, format string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: level}
	if format == "text" {
		return slog.New(slog.NewTextHandler(out, opts))
	}
	return slog.New(slog.NewJSONHandler(out, opts))
}
