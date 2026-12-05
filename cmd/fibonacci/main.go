// Command fibonacci runs the Fibonacci HTTP API and internal metrics/health server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sdlarsen/fibonacci/internal/config"
	"github.com/sdlarsen/fibonacci/internal/metrics"
	"github.com/sdlarsen/fibonacci/internal/server"
)

var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "version":
			_, _ = fmt.Fprintln(stdout, version)
			return 0
		case "healthcheck":
			return runHealthcheck(args[1:], stderr)
		}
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

func runHealthcheck(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)

	target := fs.String("url", "http://127.0.0.1:9090/healthz", "Healthcheck endpoint URL")
	timeout := fs.Duration("timeout", 2*time.Second, "Healthcheck request timeout")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	parsed, err := url.Parse(*target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		_, _ = fmt.Fprintf(stderr, "invalid healthcheck url %q\n", *target)
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "build healthcheck request: %v\n", err)
		return 1
	}

	client := &http.Client{Timeout: *timeout}
	resp, err := client.Do(req) //nolint:gosec // G704: URL is explicitly validated above for CLI healthcheck probe.
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "healthcheck failed: %v\n", err)
		return 1
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintf(stderr, "healthcheck returned status %d\n", resp.StatusCode)
		return 1
	}
	return 0
}

func newLogger(out io.Writer, level slog.Level, format string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: level}
	if format == "text" {
		return slog.New(slog.NewTextHandler(out, opts))
	}
	return slog.New(slog.NewJSONHandler(out, opts))
}
